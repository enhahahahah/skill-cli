package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/outputs"
)

type transferFlags struct {
	upload, contentType, download string
	files, forms                  []string
	maxBytes                      int64
}

func addTransferFlags(c *cobra.Command, o *options) {
	f := &transferFlags{}
	o.transfer = f
	c.Flags().StringVar(&f.upload, "upload-file", "", "Upload explicit regular file bytes (native request only)")
	c.Flags().StringVar(&f.contentType, "content-type", "", "Explicit MIME type for upload-file")
	c.Flags().StringArrayVar(&f.files, "file", nil, "Multipart field=@local-file; repeat, native request only")
	c.Flags().StringArrayVar(&f.forms, "form", nil, "Multipart literal field=value; repeat")
	c.Flags().StringVar(&f.download, "download", "", "Stream raw response to private atomic local file")
	c.Flags().Int64Var(&f.maxBytes, "transfer-max-bytes", 64<<20, "Explicit upload/download wire byte limit, 1 to1073741824")
}
func transferActive(c *cobra.Command, o *options) bool {
	if c.Name() != "request" || o.transfer == nil {
		return false
	}
	for _, n := range []string{"upload-file", "content-type", "file", "form", "download", "transfer-max-bytes"} {
		if c.Flags().Changed(n) {
			return true
		}
	}
	return false
}
func validateTransferMode(c *cobra.Command, o *options) error {
	if !transferActive(c, o) {
		return nil
	}
	f := o.transfer
	if o.gateway != "" || o.catalogURL != "" {
		return capability.InvalidArgument("file transfers require native request mode; local paths are never sent to a gateway/catalog")
	}
	if p := c.Flags().Lookup("paginate"); p != nil && p.Changed && p.Value.String() != "false" {
		return capability.InvalidArgument("file transfers cannot combine with pagination")
	}
	for _, n := range []string{"max-pages", "max-items"} {
		if c.Flags().Changed(n) {
			return capability.InvalidArgument("file transfers cannot combine with pagination budgets")
		}
	}
	if f.upload == "" && len(f.files) == 0 && len(f.forms) == 0 && f.download == "" {
		return capability.InvalidArgument("choose upload-file, file/form, or download")
	}
	if c.Flags().Changed("upload-file") && f.upload == "" || c.Flags().Changed("download") && f.download == "" {
		return capability.InvalidArgument("file paths cannot be empty")
	}
	if f.maxBytes < 1 || f.maxBytes > 1<<30 {
		return capability.InvalidArgument("transfer-max-bytes must be1 to1073741824")
	}
	if f.download != "" && o.outputFile != "" {
		return capability.InvalidArgument("download and output-file are different destinations; choose one")
	}
	multipart := len(f.files) > 0 || len(f.forms) > 0
	if f.upload != "" && multipart {
		return capability.InvalidArgument("upload-file cannot combine with multipart file/form")
	}
	if len(f.files) > 32 || len(f.forms) > 64 {
		return capability.InvalidArgument("multipart accepts at most32 files and64 literal fields")
	}
	if f.upload != "" || multipart {
		if c.Flags().Changed("args") || c.Flags().Changed("body") {
			return capability.InvalidArgument("file uploads cannot combine with JSON args/body")
		}
	}
	if multipart && f.contentType != "" {
		return capability.InvalidArgument("multipart content type is generated; omit content-type")
	}
	if f.upload != "" {
		if _, _, e := mime.ParseMediaType(f.contentType); e != nil || len(f.contentType) > 512 {
			return capability.InvalidArgument("upload-file requires a valid explicit content-type")
		}
	} else if f.contentType != "" {
		return capability.InvalidArgument("content-type requires upload-file")
	}
	return nil
}

type transferSource struct {
	file   *os.File
	info   os.FileInfo
	reader io.Reader
}

func openTransferSource(path string, limit int64) (*transferSource, error) {
	before, e := os.Lstat(path)
	if e != nil || !before.Mode().IsRegular() {
		return nil, errors.New("upload source must be an accessible regular file, not a symlink")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errors.New("cannot open upload source")
	}
	after, e := f.Stat()
	if e != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() > limit {
		f.Close()
		return nil, errors.New("upload source changed or exceeds transfer byte budget")
	}
	return &transferSource{file: f, info: after, reader: io.LimitReader(f, after.Size())}, nil
}
func (s *transferSource) check() error {
	after, e := s.file.Stat()
	if e != nil || after.Size() != s.info.Size() || !after.ModTime().Equal(s.info.ModTime()) {
		return errors.New("upload source changed")
	}
	return nil
}
func validFormName(s string) bool {
	return s != "" && len(s) <= 128 && !strings.ContainsAny(s, "\r\n") && strings.IndexFunc(s, unicode.IsControl) < 0
}
func transferPayload(f *transferFlags) (reader io.Reader, length int64, kind string, check func() error, closeAll func(), err error) {
	sources := []*transferSource{}
	closeAll = func() {
		for _, s := range sources {
			_ = s.file.Close()
		}
	}
	check = func() error {
		for _, s := range sources {
			if e := s.check(); e != nil {
				return e
			}
		}
		return nil
	}
	fail := func(e error) (io.Reader, int64, string, func() error, func(), error) {
		closeAll()
		return nil, 0, "", nil, func() {}, capability.InvalidArgument(e.Error())
	}
	if f.upload != "" {
		s, e := openTransferSource(f.upload, f.maxBytes)
		if e != nil {
			return fail(e)
		}
		sources = append(sources, s)
		return s.reader, s.info.Size(), f.contentType, check, closeAll, nil
	}
	if len(f.files) == 0 && len(f.forms) == 0 {
		return nil, 0, "", check, closeAll, nil
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	parts := []io.Reader{}
	seen := map[string]bool{}
	metadata := 0
	flush := func() {
		if buf.Len() > 0 {
			b := append([]byte(nil), buf.Bytes()...)
			parts = append(parts, bytes.NewReader(b))
			length += int64(len(b))
			metadata += len(b)
			buf.Reset()
		}
	}
	for _, item := range f.forms {
		name, value, ok := strings.Cut(item, "=")
		if !ok || !validFormName(name) || seen[name] || len(value) > 1<<20 {
			return fail(errors.New("multipart form requires unique bounded field=value"))
		}
		seen[name] = true
		if e := writer.WriteField(name, value); e != nil {
			return fail(errors.New("cannot encode multipart field"))
		}
		flush()
		if metadata > 1<<20 {
			return fail(errors.New("multipart literal metadata exceeds one MiB"))
		}
	}
	for _, item := range f.files {
		name, path, ok := strings.Cut(item, "=@")
		if !ok || !validFormName(name) || path == "" || seen[name] {
			return fail(errors.New("multipart file requires unique field=@path"))
		}
		seen[name] = true
		s, e := openTransferSource(path, f.maxBytes)
		if e != nil {
			return fail(e)
		}
		sources = append(sources, s)
		filename := filepath.Base(strings.ReplaceAll(path, "\\", "/"))
		if len(filename) > 255 || strings.IndexFunc(filename, unicode.IsControl) >= 0 {
			return fail(errors.New("upload filename contains unsupported characters"))
		}
		if _, e = writer.CreateFormFile(name, filename); e != nil {
			return fail(errors.New("cannot encode multipart file"))
		}
		flush()
		parts = append(parts, s.reader)
		length += s.info.Size()
	}
	if e := writer.Close(); e != nil {
		return fail(errors.New("cannot finish multipart body"))
	}
	flush()
	if length > f.maxBytes || metadata > 1<<20 {
		return fail(errors.New("multipart body including overhead exceeds transfer byte budget"))
	}
	return io.MultiReader(parts...), length, writer.FormDataContentType(), check, closeAll, nil
}
func executeTransfer(c *cobra.Command, o *options, request capability.Request) (result error) {
	started := time.Now()
	id := hostutil.NewRequestID()
	if o.trace {
		defer func() { writeTrace(c.ErrOrStderr(), id, "request", time.Since(started), result) }()
	}
	ctx, cancel := context.WithTimeout(hostutil.WithRequestID(c.Context(), id), o.timeout)
	defer cancel()
	cfg, e := capability.LoadConfigContext(ctx, o.config)
	if e != nil {
		return printResult(c, o, nil, e)
	}
	runtime := newRuntime(cfg, o)
	defer runtime.Close()
	f := o.transfer
	hasUpload := f.upload != "" || len(f.files) > 0 || len(f.forms) > 0
	if e = runtime.ValidateTransfer(ctx, request, hasUpload); e != nil {
		return printResult(c, o, nil, e)
	}
	reader, length, kind, check, cleanup, e := transferPayload(f)
	if e != nil {
		return printResult(c, o, nil, e)
	}
	defer cleanup()
	var stage *outputs.AtomicFile
	if f.download != "" {
		stage, e = outputs.NewAtomicFile(f.download, o.overwriteOutput)
		if e != nil {
			return printResult(c, o, nil, capability.InvalidArgument("cannot stage private download destination; check parent and overwrite policy"))
		}
		defer stage.Abort()
	}
	var sink io.Writer
	if stage != nil {
		sink = stage
	}
	data, e := runtime.Transfer(ctx, request, capability.TransferOptions{Upload: reader, UploadLength: length, ContentType: kind, Download: sink, MaxBytes: f.maxBytes, CheckUpload: check})
	o.invocationAttempted = data.InvocationAttempted
	if e == nil && stage != nil {
		if publishErr := stage.Commit(); publishErr != nil {
			e = capability.NewFault("TRANSFER_PUBLISH_FAILED", "download completed but local publication failed", "The request already ran. Do not replay a mutation; inspect destination state before making a new request.", nil)
		} else {
			data.Saved = true
		}
	}
	return printResult(c, o, data, e)
}
