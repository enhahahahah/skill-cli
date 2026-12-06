package cli

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

type transferFlags struct {
	upload, contentType, download string
	files, forms                  []string
	maxBytes                      int64
}

func addTransferFlags(c *cobra.Command, o *options) {
	f := &transferFlags{}
	o.transfer = f
	c.Flags().StringVarP(&f.upload, "upload-file", "T", "", "Upload explicit regular file bytes; defaults to PUT")
	c.Flags().StringArrayVarP(&f.forms, "form", "F", nil, "Multipart field=value or field=@local-file; repeat")
	c.Flags().StringVarP(&f.download, "output", "o", "", "Save raw response atomically to a private file and print a JSON receipt")
	c.Flags().Int64Var(&f.maxBytes, "transfer-max-bytes", 64<<20, "Upload/download wire byte limit, 1..1073741824")
}
func transferActive(c *cobra.Command, o *options) bool {
	if c.Name() != "call" || o.transfer == nil {
		return false
	}
	return rawHTTPFlagsChanged(c) || c.Flags().Changed("transfer-max-bytes")
}
func rawHTTPFlagsChanged(c *cobra.Command) bool {
	for _, name := range []string{"upload-file", "form", "output", "request", "header", "json", "data", "data-binary", "data-urlencode", "get"} {
		if c.Flags().Changed(name) {
			return true
		}
	}
	return false
}
func validateTransferMode(c *cobra.Command, o *options) error {
	f := o.transfer
	if f == nil {
		return nil
	}
	if f.maxBytes < 1 || f.maxBytes > 1<<30 {
		return capability.InvalidArgument("transfer-max-bytes must be1 to1073741824")
	}
	if f.download == "-" || c.Flags().Changed("output") && f.download == "" || c.Flags().Changed("upload-file") && f.upload == "" {
		return capability.InvalidArgument("choose an explicit local file path; raw stdout output is not supported")
	}
	if f.download != "" && (o.outputFile != "" || o.storeResult || len(o.selectPaths) > 0) {
		return capability.InvalidArgument("raw output cannot combine with JSON output-file, store-result or select")
	}
	if f.upload != "" && (len(f.files) > 0 || len(f.forms) > 0) {
		return capability.InvalidArgument("upload-file cannot combine with multipart form")
	}
	if len(f.files) > 32 || len(f.forms) > 64 {
		return capability.InvalidArgument("multipart accepts at most32 files and64 literal fields")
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
