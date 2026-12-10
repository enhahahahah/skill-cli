package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/outputs"
)

type httpCallFlags struct {
	method                              string
	headers, json, data, binary, encode []string
	get                                 bool
}

func unifiedCallCommand(o *options) *cobra.Command {
	c := &cobra.Command{Use: "call <provider.operation> [key=value ...] | <provider> </path> | <URL>", Short: "Invoke an operation or HTTP endpoint once", Args: cobra.MinimumNArgs(1)}
	c.Example = "  skill-cli call demo.echo text=hello\n  skill-cli task start demo.echo text=hello\n  skill-cli task wait <task_id>"
	var argsText, expected string
	var stringsArgs []string
	var dry bool
	c.Flags().StringVar(&argsText, "args", "{}", "Operation JSON object, @file or stdin marker")
	c.Flags().StringArrayVar(&stringsArgs, "string", nil, "Operation string key=value without type inference")
	c.Flags().BoolVar(&dry, "dry-run", false, "Inspect a schema contract or validate an HTTP request without invoking")
	c.Flags().StringVar(&expected, "expect-contract", "", "Require the contractHash from call --dry-run")
	c.MarkFlagsMutuallyExclusive("dry-run", "expect-contract")
	c.Flags().StringVar(&o.invocationID, "invocation-id", "", "Remote catalog invocation correlation ID")
	c.Flags().StringVar(&o.approvalCredential, "approval-credential", "", "Secret store alias for an externally issued gateway approval token")
	paging := addPaginationFlags(c)
	addTransferFlags(c, o)
	upload := addOperationUploadFlags(c)
	streaming := addStreamFlags(c)
	h := &httpCallFlags{}
	c.Flags().StringVarP(&h.method, "request", "X", "", "Explicit HTTP method")
	c.Flags().StringArrayVarP(&h.headers, "header", "H", nil, "HTTP header Name:value; managed credentials/routing cannot be overridden")
	c.Flags().StringArrayVar(&h.json, "json", nil, "JSON value, @regular-file or @- for stdin")
	c.Flags().StringArrayVarP(&h.data, "data", "d", nil, "Form data literal or @file/@-; repeated values joined with &")
	c.Flags().StringArrayVar(&h.binary, "data-binary", nil, "Exact data bytes literal or @file/@- (one value)")
	c.Flags().StringArrayVar(&h.encode, "data-urlencode", nil, "URL-encode a literal name=value; repeat")
	c.Flags().BoolVarP(&h.get, "get", "G", false, "Send data in the URL query instead of a request body")
	c.RunE = func(c *cobra.Command, a []string) (result error) {
		if streaming.enabled {
			defer func() { result = printStreamError(c, nil, result) }()
		}
		stream, err := streaming.begin(c, o)
		if err != nil {
			return err
		}
		if stream != nil {
			defer stream.cancel()
			if o.trace {
				defer func() { writeTrace(c.ErrOrStderr(), stream.id, "call.stream", time.Since(stream.start), result) }()
			}
		}
		raw := strings.HasPrefix(a[0], "http://") || strings.HasPrefix(a[0], "https://") || len(a) > 1 && strings.HasPrefix(a[1], "/")
		if raw {
			if upload.active(c) {
				return capability.InvalidArgument("file bindings and media selection require call provider.operation")
			}
			if c.Flags().Changed("args") || len(stringsArgs) > 0 || expected != "" || o.invocationID != "" || o.approvalCredential != "" {
				return capability.InvalidArgument("raw HTTP uses curl flags, without operation args, contract or catalog invocation flags")
			}
			return runHTTPCall(c, o, a, h, paging, dry, stream)
		}
		if rawHTTPFlagsChanged(c) || !upload.active(c) && c.Flags().Changed("transfer-max-bytes") {
			return capability.InvalidArgument("HTTP flags require call provider /path or call URL; named operations never fall back to raw HTTP")
		}
		args, err := invocationArgs(c, a[1:], stringsArgs, argsText, o.maxBytes)
		if err != nil {
			return err
		}
		if stream != nil {
			return runOperationStream(c, o, stream, a[0], args, upload)
		}
		if upload.active(c) {
			return runOperationUpload(c, o, a[0], args, upload, dry, expected)
		}
		action := "call"
		if dry {
			action = "plan"
		}
		return executePagination(c, o, paging, capability.Request{Action: action, Target: a[0], Args: args, ExpectedContract: expected})
	}
	return c
}
func httpInput(c *cobra.Command, text string, limit int64, strip bool) ([]byte, error) {
	var reader io.Reader = strings.NewReader(text)
	var cleanup func()
	check := func() error { return nil }
	if text == "@-" {
		reader = c.InOrStdin()
	} else if strings.HasPrefix(text, "@") {
		src, err := openTransferSource(text[1:], limit)
		if err != nil {
			return nil, capability.InvalidArgument(err.Error())
		}
		cleanup = func() { src.file.Close() }
		check = src.check
		reader = src.reader
	}
	if cleanup != nil {
		defer cleanup()
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(body)) > limit || check() != nil {
		return nil, capability.InvalidArgument("HTTP input unavailable or exceeds byte limit")
	}
	if strip && strings.HasPrefix(text, "@") {
		for _, value := range []byte{'\r', '\n', 0} {
			body = bytes.ReplaceAll(body, []byte{value}, nil)
		}
	}
	return body, nil
}
func httpRoute(a []string) (capability.Request, *capability.Config, error) {
	req := capability.Request{Action: "request", Headers: map[string]string{}}
	if strings.HasPrefix(a[0], "http://") || strings.HasPrefix(a[0], "https://") {
		if len(a) != 1 {
			return req, nil, capability.InvalidArgument("call URL accepts no positional arguments")
		}
		u, err := url.Parse(a[0])
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
			return req, nil, capability.InvalidArgument("HTTP URL must have an origin without userinfo or fragment")
		}
		req.Target = "direct"
		req.Path = u.EscapedPath()
		if req.Path == "" {
			req.Path = "/"
		}
		if u.RawQuery != "" {
			req.Path += "?" + u.RawQuery
		}
		cfg := &capability.Config{Providers: map[string]capability.ProviderConfig{"direct": {Type: "http", URL: u.Scheme + "://" + u.Host}}}
		return req, cfg, nil
	}
	if len(a) != 2 {
		return req, nil, capability.InvalidArgument("raw HTTP requires call provider /path")
	}
	req.Target = a[0]
	req.Path = a[1]
	return req, nil, nil
}
func runHTTPCall(c *cobra.Command, o *options, a []string, h *httpCallFlags, p *paginationFlags, dry bool, stream *streamInvocation) error {
	req, direct, err := httpRoute(a)
	if err != nil {
		return err
	}
	if direct != nil && (o.gateway != "" || o.catalogURL != "") {
		return capability.InvalidArgument("direct URLs run locally and never inherit gateway or catalog credentials")
	}
	if c.Flags().Changed("request") && h.method == "" {
		return capability.InvalidArgument("HTTP method cannot be empty")
	}
	if len(h.json) > 1 || len(h.binary) > 1 {
		return capability.InvalidArgument("supply one --json or --data-binary value")
	}
	f := o.transfer
	if err = validateTransferMode(c, o); err != nil {
		return err
	}
	families := 0
	for _, used := range []bool{len(h.json) > 0, len(h.data) > 0 || len(h.encode) > 0, len(h.binary) > 0, f.upload != "", len(f.forms) > 0} {
		if used {
			families++
		}
	}
	if families > 1 {
		return capability.InvalidArgument("choose JSON, form data, binary data, multipart or upload-file")
	}
	if h.get && (len(h.json) > 0 || len(h.binary) > 0 || f.upload != "" || len(f.forms) > 0) {
		return capability.InvalidArgument("get accepts only data/data-urlencode query values")
	}
	req.Method = "GET"
	if families > 0 && !h.get {
		req.Method = "POST"
	}
	if f.upload != "" {
		req.Method = "PUT"
	}
	if h.method != "" {
		req.Method = strings.ToUpper(h.method)
	}
	for _, line := range h.headers {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return capability.InvalidArgument("header must use Name:value")
		}
		name = http.CanonicalHeaderKey(strings.TrimSpace(name))
		if _, exists := req.Headers[name]; exists {
			return capability.InvalidArgument("duplicate header; combine values explicitly")
		}
		req.Headers[name] = strings.TrimSpace(value)
	}
	var payload []byte
	if len(h.json) > 0 {
		payload, err = httpInput(c, h.json[0], o.maxBytes, false)
		if err != nil {
			return err
		}
		if !json.Valid(payload) {
			return capability.InvalidArgument("json must contain one valid JSON value")
		}
		req.Body = payload
		if _, explicit := req.Headers["Accept"]; !explicit && stream == nil {
			req.Headers["Accept"] = "application/json"
		}
		if req.Headers["Content-Type"] == "" {
			req.Headers["Content-Type"] = "application/json"
		}
	}
	parts := []string{}
	for _, text := range h.data {
		body, e := httpInput(c, text, o.maxBytes, true)
		if e != nil {
			return e
		}
		parts = append(parts, string(body))
	}
	for _, text := range h.encode {
		name, value, ok := strings.Cut(text, "=")
		if !ok || name == "" {
			return capability.InvalidArgument("data-urlencode requires literal name=value")
		}
		parts = append(parts, url.QueryEscape(name)+"="+url.QueryEscape(value))
	}
	if len(parts) > 0 {
		payload = []byte(strings.Join(parts, "&"))
		if int64(len(payload)) > o.maxBytes {
			return capability.InvalidArgument("HTTP data exceeds max-bytes")
		}
		if h.get {
			values, e := url.ParseQuery(string(payload))
			if e != nil {
				return capability.InvalidArgument("invalid query data; use data-urlencode for arbitrary text")
			}
			req.HTTPQuery = values
			payload = nil
		} else {
			f.contentType = "application/x-www-form-urlencoded"
		}
	}
	if len(h.binary) > 0 {
		payload, err = httpInput(c, h.binary[0], o.maxBytes, false)
		if err != nil {
			return err
		}
		f.contentType = "application/x-www-form-urlencoded"
	}
	if f.upload != "" {
		f.contentType = "application/octet-stream"
	}
	if f.contentType != "" && req.Headers["Content-Type"] != "" {
		f.contentType = req.Headers["Content-Type"]
		delete(req.Headers, "Content-Type")
	}
	forms := f.forms
	f.forms = nil
	for _, text := range forms {
		name, value, ok := strings.Cut(text, "=")
		if !ok || !validFormName(name) {
			return capability.InvalidArgument("form requires a valid field=value")
		}
		if strings.HasPrefix(value, "@") {
			if len(value) == 1 {
				return capability.InvalidArgument("form file path cannot be empty")
			}
			f.files = append(f.files, name+"="+value)
		} else {
			f.forms = append(f.forms, text)
		}
	}
	if err = validateTransferMode(c, o); err != nil {
		return err
	}
	hasUpload := f.upload != "" || len(f.files) > 0 || len(f.forms) > 0 || f.contentType != ""
	req, err = p.apply(c, req)
	if err != nil {
		return err
	}
	if req.Paginate {
		if direct != nil || hasUpload || req.Body != nil || f.download != "" || dry {
			return capability.InvalidArgument("pagination requires a configured GET mapping without body, output file or raw dry-run")
		}
		return execute(c, o, req)
	}
	if o.gateway != "" || o.catalogURL != "" {
		if hasUpload || f.download != "" || dry {
			return capability.InvalidArgument("raw transfers and HTTP dry-run require local execution")
		}
		return execute(c, o, req)
	}
	var ctx context.Context
	var cancel context.CancelFunc
	fail := func(err error) error { return printResult(c, o, nil, err) }
	if stream == nil {
		ctx, cancel = context.WithTimeout(c.Context(), o.timeout)
	} else {
		ctx, cancel = stream.startupContext()
		fail = func(err error) error { return stream.startupError(err) }
	}
	defer cancel()
	cfg := capability.Config{}
	if direct != nil {
		cfg = *direct
	} else {
		cfg, err = loadSelectedConfig(ctx, o)
		if err != nil {
			return fail(err)
		}
	}
	r := newRuntime(cfg, o)
	defer r.Close()
	if err = r.ValidateTransfer(ctx, req, hasUpload); err != nil {
		return fail(err)
	}
	var reader io.Reader
	var length int64
	var kind string
	check := func() error { return nil }
	cleanup := func() {}
	if f.upload != "" || len(f.forms) > 0 || len(f.files) > 0 {
		reader, length, kind, check, cleanup, err = transferPayload(f)
		if err != nil {
			return fail(err)
		}
	} else if hasUpload {
		reader = bytes.NewReader(payload)
		length = int64(len(payload))
		kind = f.contentType
	}
	defer cleanup()
	if length > f.maxBytes || int64(len(req.Body)) > f.maxBytes-length {
		return fail(capability.InvalidArgument("HTTP body exceeds transfer-max-bytes"))
	}
	if reader != nil {
		if _, _, err := mime.ParseMediaType(kind); err != nil || len(kind) > 512 {
			return fail(capability.InvalidArgument("invalid upload Content-Type"))
		}
	}
	if err := check(); err != nil {
		return fail(capability.InvalidArgument("upload source changed"))
	}
	if stream != nil {
		if err := stream.ready(); err != nil {
			return err
		}
		if reader != nil {
			stream.options.Upload = &capability.TransferOptions{Upload: reader, UploadLength: length, ContentType: kind, MaxBytes: f.maxBytes, CheckUpload: check}
		}
		data, err := r.StreamHTTP(stream.ctx, req, stream.options)
		return printStreamError(c, data, err)
	}
	if dry {
		return printResult(c, o, map[string]any{"valid": true, "invoked": false, "method": req.Method, "body_bytes": length + int64(len(req.Body)), "schema_validated": false}, nil)
	}
	return publishHTTPTransfer(ctx, c, o, r, req, reader, length, kind, check, f.download)
}
func publishHTTPTransfer(ctx context.Context, c *cobra.Command, o *options, r *capability.Runtime, req capability.Request, reader io.Reader, length int64, kind string, check func() error, path string) (result error) {
	started := time.Now()
	id := hostutil.NewRequestID()
	if o.trace {
		defer func() { writeTrace(c.ErrOrStderr(), id, "call.http", time.Since(started), result) }()
	}
	ctx = hostutil.WithRequestID(ctx, id)
	var stage *outputs.AtomicFile
	var err error
	if path != "" {
		stage, err = outputs.NewAtomicFile(path, o.overwriteOutput)
		if err != nil {
			return printResult(c, o, nil, capability.InvalidArgument("cannot stage raw output destination"))
		}
		defer stage.Abort()
	}
	var sink io.Writer
	if stage != nil {
		sink = stage
	}
	data, err := r.Transfer(ctx, req, capability.TransferOptions{Upload: reader, UploadLength: length, ContentType: kind, Download: sink, MaxBytes: o.transfer.maxBytes, CheckUpload: check})
	o.invocationAttempted = data.InvocationAttempted
	if err == nil && stage != nil {
		if e := stage.Commit(); e != nil {
			data.FailureStage, data.FailureReason = "publish", "local_publish"
			err = capability.NewFault("TRANSFER_PUBLISH_FAILED", "response received but local publication failed", "The request already ran; inspect destination and provider state before repeating.", nil)
		} else {
			data.Saved = true
		}
	}
	return printResult(c, o, data, err)
}
