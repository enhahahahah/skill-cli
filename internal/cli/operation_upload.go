package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/jsonpointer"
)

type operationUploadFlags struct {
	files, encodings []string
	media            string
}

func addOperationUploadFlags(c *cobra.Command) *operationUploadFlags {
	f := &operationUploadFlags{}
	c.Flags().StringArrayVar(&f.files, "file", nil, "Bind a regular file to an OpenAPI argument: /json/pointer=path (repeatable)")
	c.Flags().StringArrayVar(&f.encodings, "file-encoding", nil, "Select a compatible encoding for one bound file: /json/pointer=encoding")
	c.Flags().StringVar(&f.media, "content-type", "", "Select a request media type declared by the OpenAPI operation")
	return f
}

func (f *operationUploadFlags) active(c *cobra.Command) bool {
	return c.Flags().Changed("file") || c.Flags().Changed("file-encoding") || c.Flags().Changed("content-type")
}

func (f *operationUploadFlags) open(limit int64) (capability.UploadOptions, []*transferSource, error) {
	options := capability.UploadOptions{ContentType: f.media, MaxBytes: limit}
	if len(f.files) > 32 || len(f.encodings) > len(f.files) {
		return options, nil, capability.InvalidArgument("supply at most 32 file bindings with at most one encoding per file")
	}
	encoding := map[string]string{}
	paths := map[string]bool{}
	for _, raw := range f.encodings {
		pointer, value, ok := strings.Cut(raw, "=")
		if !ok || !validUploadPointer(pointer) || value == "" || len(value) > 32 || encoding[pointer] != "" {
			return options, nil, capability.InvalidArgument("file encoding requires a distinct /pointer=encoding")
		}
		encoding[pointer] = value
	}
	for _, raw := range f.files {
		pointer, path, ok := strings.Cut(raw, "=")
		if !ok || !validUploadPointer(pointer) || path == "" || paths[pointer] {
			return options, nil, capability.InvalidArgument("file binding requires a distinct /pointer=local-file")
		}
		paths[pointer] = true
	}
	for pointer := range encoding {
		if !paths[pointer] {
			return options, nil, capability.InvalidArgument("file encoding requires a matching file binding")
		}
	}
	for pointer := range paths {
		for parent := pointer; strings.Contains(parent[1:], "/"); {
			parent = parent[:strings.LastIndexByte(parent, '/')]
			if paths[parent] {
				return options, nil, capability.InvalidArgument("file bindings cannot contain one another")
			}
		}
	}
	var sources []*transferSource
	remaining := limit
	for _, raw := range f.files {
		pointer, path, _ := strings.Cut(raw, "=")
		name := filepath.Base(path)
		if name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return options, sources, capability.InvalidArgument("upload filename contains unsupported characters")
		}
		src, err := openTransferSource(path, remaining)
		if err != nil {
			return options, sources, capability.NewFault("FILE_BINDING_INVALID", err.Error(), "Check the local file and the --transfer-max-bytes budget.", nil)
		}
		sources = append(sources, src)
		remaining -= src.info.Size()
		options.Files = append(options.Files, capability.UploadBinding{
			Pointer: pointer, Filename: name, Encoding: encoding[pointer], Reader: src.reader, Size: src.info.Size(),
		})
	}
	return options, sources, nil
}

func validUploadPointer(pointer string) bool {
	return pointer != "" && pointer != "/" && !strings.ContainsRune(pointer, 0) && jsonpointer.Validate(pointer) == nil
}

func runOperationUpload(c *cobra.Command, o *options, target string, args map[string]any, flags *operationUploadFlags, dry bool, expected string) (result error) {
	notInvoked := map[string]any{"target": target, "invoked": false}
	fail := func(err error) error { return printResult(c, o, notInvoked, err) }
	if o.gateway != "" || o.catalogURL != "" || c.Flags().Changed("paginate") || c.Flags().Changed("max-pages") || c.Flags().Changed("max-items") || c.Flags().Changed("invocation-id") || c.Flags().Changed("approval-credential") {
		return fail(capability.InvalidArgument("OpenAPI file bindings use native calls without remote execution or pagination"))
	}
	if c.Flags().Changed("content-type") && strings.TrimSpace(flags.media) == "" {
		return fail(capability.InvalidArgument("content-type must be a declared media type"))
	}
	if err := validateTransferMode(c, o); err != nil {
		return fail(err)
	}
	id := hostutil.NewRequestID()
	start := time.Now()
	ctx, cancel := context.WithTimeout(hostutil.WithRequestID(c.Context(), id), o.timeout)
	defer cancel()
	if o.trace {
		defer func() { writeTrace(c.ErrOrStderr(), id, "upload", time.Since(start), result) }()
	}
	cfg, err := loadSelectedConfig(ctx, o)
	if err != nil {
		if data := configurationSelectionCandidates(o, err); data != nil {
			return printResult(c, o, data, err)
		}
		return fail(err)
	}
	provider, op, qualified := strings.Cut(target, ".")
	if !qualified || provider == "" || op == "" {
		return fail(capability.InvalidArgument("file bindings and media selection require call provider.operation"))
	}
	if _, ok := cfg.Providers[provider]; !ok {
		data, err := missingTarget(configurationRecords(cfg), target, false, candidateScope(o)...)
		return printResult(c, o, data, err)
	}
	options, sources, err := flags.open(o.transfer.maxBytes)
	defer func() {
		for _, src := range sources {
			_ = src.file.Close()
		}
	}()
	if err != nil {
		return fail(err)
	}
	r := newRuntime(cfg, o)
	defer r.Close()
	data, err := r.ExecuteUpload(ctx, target, args, options, dry, expected)
	if errors.Is(err, capability.ErrOperationNotFound) {
		caps, _ := listOperationCandidates(ctx, r, provider)
		data, err := missingConfiguredOperation(o, cfg, provider, target, caps)
		return printResult(c, o, data, err)
	}
	o.invocationAttempted = !dry
	if meta, ok := data.(map[string]any); ok && meta["invoked"] == false {
		o.invocationAttempted = false
	}
	if err == nil {
		for _, src := range sources {
			if src.check() != nil {
				if dry {
					return fail(capability.InvalidArgument("upload source changed during validation"))
				}
				return printResult(c, o, nil, capability.NewFault("UPLOAD_SOURCE_CHANGED", "upload source changed during execution", "Check the server outcome before repeating the request.", nil))
			}
		}
	}
	return printResult(c, o, data, err)
}
