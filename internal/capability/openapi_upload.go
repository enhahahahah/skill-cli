package capability

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/wolvever/skill-cli/internal/jsonpointer"
)

// UploadBinding refers only to a reader explicitly opened by the local caller.
// The request builder has no access to the source path.
type UploadBinding struct {
	Pointer  string
	Filename string
	Encoding string
	Reader   io.Reader
	Size     int64
}

type UploadOptions struct {
	Files       []UploadBinding
	ContentType string
	MaxBytes    int64
}

type uploadPreparedBody struct {
	Reader      io.Reader
	Size        int64
	ContentType string
}

type uploadBinary struct {
	Reader   io.Reader
	Size     int64
	Filename string
}

type uploadPosition struct {
	ref       *openapi3.SchemaRef
	media     string
	raw       bool
	rawByType bool
}

type uploadStep struct {
	key   string
	index int // -1 selects an object property.
}

type resolvedUpload struct {
	file     UploadBinding
	position uploadPosition
	encoding string
	steps    []uploadStep
}

type uploadCandidate struct {
	media *openapi3.MediaType
	mime  string
	kind  string
	files []resolvedUpload
}

type uploadFileDescription struct {
	Pointer          string `json:"pointer"`
	Encoding         string `json:"encoding,omitempty"`
	ContentMediaType string `json:"contentMediaType,omitempty"`
	In               string `json:"in,omitempty"`
}

type uploadMediaDescription struct {
	ContentType  string                  `json:"contentType,omitempty"`
	FileBindings []uploadFileDescription `json:"fileBindings,omitempty"`
	BodySchema   map[string]any          `json:"bodySchema,omitempty"`
	BodyRequired bool                    `json:"bodyRequired,omitempty"`
}

const uploadAddressBudget = 8 << 10
const uploadFileLimit = 32
const uploadBufferBudget = 64 << 20

func uploadInputError(code, message string) error {
	return NewFault(code, message, "Inspect describe and select a declared media type or file binding.", nil)
}

func uploadLimitError() error {
	return uploadInputError("UPLOAD_TOO_LARGE", "upload exceeds the applicable byte budget")
}

func (p *openAPIProvider) Upload(ctx context.Context, id string, args map[string]any, options UploadOptions, dryRun bool) (any, error) {
	if _, managed := p.cfg.Execution[id]; managed && !dryRun {
		return map[string]any{"invoked": false}, InvalidArgument("managed OpenAPI execution does not support file bindings; use call -N for streaming uploads")
	}
	req, c, err := p.planUpload(ctx, id, args, options)
	if err != nil {
		data := map[string]any{"invoked": false}
		if code, _ := ErrorDetails(err); code == "UPLOAD_MEDIA_AMBIGUOUS" {
			data["requestBodyOptions"] = describeUpload(p.ops[id], nil, false)
		}
		return data, err
	}
	defer req.Body.Close()
	if dryRun {
		files := make([]map[string]any, 0, len(c.files))
		for _, f := range c.files {
			files = append(files, map[string]any{"pointer": f.file.Pointer, "encoding": f.encoding, "bytes": f.file.Size})
		}
		return map[string]any{"target": id, "valid": true, "invoked": false, "contentType": c.mime, "wireBytes": req.ContentLength, "files": files}, nil
	}
	result, err := executeHTTPRequest(req, p.cfg, p.limit)
	if authErr := preflightAuthFailure(err); authErr != nil {
		return map[string]any{"invoked": false}, authErr
	}
	// A URL error may embed file-derived query or path values.
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		code, hint := ErrorDetails(urlErr.Err)
		return result, NewFault(code, "upload transport failed; request outcome may be unknown", hint, urlErr.Err)
	}
	return result, err
}

func (p *openAPIProvider) planUpload(ctx context.Context, id string, args map[string]any, options UploadOptions) (*http.Request, uploadCandidate, error) {
	o, ok := p.ops[id]
	if !ok {
		return nil, uploadCandidate{}, NewFault("NOT_FOUND", "unknown upload operation", "List the provider to discover exact operation IDs.", ErrOperationNotFound)
	}
	if options.MaxBytes < 1 || options.MaxBytes > 1<<30 {
		return nil, uploadCandidate{}, InvalidArgument("upload byte limit must be 1 to 1073741824")
	}
	var total int64
	if len(options.Files) > uploadFileLimit {
		return nil, uploadCandidate{}, InvalidArgument("at most 32 files may be bound per upload")
	}
	for _, f := range options.Files {
		if f.Size < 0 || f.Reader == nil {
			return nil, uploadCandidate{}, uploadInputError("FILE_BINDING_INVALID", "invalid upload source")
		}
		if f.Size > options.MaxBytes-total {
			return nil, uploadCandidate{}, uploadLimitError()
		}
		total += f.Size
	}
	selected, err := selectUpload(o, args, options)
	if err != nil {
		return nil, uploadCandidate{}, err
	}
	fieldArgs := make(map[string]any, len(args)+len(options.Files))
	for k, v := range args {
		fieldArgs[k] = v
	}
	fileParams := map[string]bool{}
	bufferedRemaining := min(options.MaxBytes, uploadBufferBudget)
	for _, file := range selected.files {
		if err := ctx.Err(); err != nil {
			return nil, uploadCandidate{}, err
		}
		key := file.steps[0].key
		if key != "body" || selected.media == nil {
			fileParams[key] = true
		}
		value, used, err := materializeUpload(file, bufferedRemaining, fileParams[key])
		if err != nil {
			return nil, uploadCandidate{}, err
		}
		bufferedRemaining -= used
		v, exists := fieldArgs[key]
		actual, err := placeUploadValue(v, exists, file.steps[1:], value)
		if err != nil {
			return nil, uploadCandidate{}, err
		}
		fieldArgs[key] = actual
	}
	var body *uploadPreparedBody
	if selected.media != nil {
		value, present := fieldArgs["body"]
		if present {
			prepared, err := p.encodeUploadBody(selected, value, options.MaxBytes)
			if err != nil {
				return nil, uploadCandidate{}, err
			}
			body = &prepared
		}
	}
	req, err := p.prepareRequestWithUpload(ctx, id, fieldArgs, body, fileParams)
	if err != nil {
		return nil, uploadCandidate{}, err
	}
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if err := checkConfiguredUploadHeaders(p.cfg, req, fileParams, o, body != nil); err != nil {
		_ = req.Body.Close()
		return nil, uploadCandidate{}, err
	}
	for key := range fileParams {
		for _, ref := range o.params {
			if ref.Value == nil || ref.Value.Name != key {
				continue
			}
			in := ref.Value.In
			if (in == "path" || in == "query") && len(req.URL.RequestURI()) > uploadAddressBudget ||
				in == "header" && len(req.Header.Get(key))+len(key) > uploadAddressBudget {
				_ = req.Body.Close()
				return nil, uploadCandidate{}, uploadLimitError()
			}
		}
	}
	// Uploads must not be replayable through GetBody, including encoded JSON.
	req.GetBody = nil
	return req, selected, nil
}

func selectUpload(o operation, args map[string]any, options UploadOptions) (uploadCandidate, error) {
	var content openapi3.Content
	if b := o.op.RequestBody; b != nil && b.Value != nil {
		content = b.Value.Content
	}
	hasBody := false
	if len(content) > 0 {
		_, hasBody = args["body"]
		for _, f := range options.Files {
			hasBody = hasBody || f.Pointer == "/body" || strings.HasPrefix(f.Pointer, "/body/")
		}
	}
	var candidates []uploadCandidate
	if !hasBody && options.ContentType == "" {
		candidates = append(candidates, uploadCandidate{})
	} else {
		for _, mimeType := range sortedUploadMedia(content) {
			kind, params, err := mime.ParseMediaType(mimeType)
			if err != nil || strings.Contains(kind, "*") || params["boundary"] != "" {
				continue
			}
			if options.ContentType != "" && options.ContentType != mimeType {
				continue
			}
			if !hasBody {
				return uploadCandidate{}, uploadInputError("FILE_BINDING_INVALID", "selected content type requires a request body")
			}
			candidates = append(candidates, uploadCandidate{media: content[mimeType], mime: mimeType, kind: kind})
		}
	}
	if len(candidates) == 0 {
		return uploadCandidate{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "requested content type is not supported by the operation")
	}
	valid := make([]uploadCandidate, 0, len(candidates))
	var firstError error
	for _, c := range candidates {
		resolved, err := resolveUploadBindings(o, c, options.Files)
		if err == nil {
			c.files = resolved
			valid = append(valid, c)
		} else if firstError == nil {
			firstError = err
		}
	}
	if len(valid) == 0 {
		return uploadCandidate{}, firstError
	}
	if len(valid) > 1 {
		return uploadCandidate{}, uploadInputError("UPLOAD_MEDIA_AMBIGUOUS", "more than one media type recognizes the supplied bindings; specify --content-type")
	}
	return valid[0], nil
}

func sortedUploadMedia(content openapi3.Content) []string {
	keys := make([]string, 0, len(content))
	for k, media := range content {
		if media != nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func resolveUploadBindings(o operation, c uploadCandidate, bindings []UploadBinding) ([]resolvedUpload, error) {
	files := make([]resolvedUpload, 0, len(bindings))
	seen := map[string]bool{}
	for _, binding := range bindings {
		if binding.Pointer == "" || jsonpointer.Validate(binding.Pointer) != nil || seen[binding.Pointer] {
			return nil, uploadInputError("FILE_BINDING_INVALID", "file binding needs a unique nonempty JSON pointer")
		}
		seen[binding.Pointer] = true
		parts := strings.Split(binding.Pointer[1:], "/")
		for i, part := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		}
		position, steps, ok := findUploadPosition(o, c, parts)
		if !ok {
			return nil, uploadInputError("FILE_BINDING_INVALID", "file binding does not identify a declared upload field")
		}
		encoding, err := uploadEncoding(position, binding.Encoding)
		if err != nil {
			return nil, err
		}
		files = append(files, resolvedUpload{binding, position, encoding, steps})
	}
	slices.SortFunc(files, func(a, b resolvedUpload) int {
		for i := range min(len(a.steps), len(b.steps)) {
			x, y := a.steps[i], b.steps[i]
			if x.index >= 0 && y.index >= 0 {
				if x.index != y.index {
					return x.index - y.index
				}
			} else if x.key != y.key {
				return strings.Compare(x.key, y.key)
			}
		}
		return len(a.steps) - len(b.steps)
	})
	return files, nil
}

func findUploadPosition(o operation, c uploadCandidate, parts []string) (uploadPosition, []uploadStep, bool) {
	steps := []uploadStep{{key: parts[0], index: -1}}
	var position uploadPosition
	tail := parts[1:]
	if c.media == nil || parts[0] != "body" {
		for _, param := range o.params {
			v := param.Value
			if v != nil && v.Name == parts[0] && len(tail) == 0 && (v.In == "query" || v.In == "path" || v.In == "header") {
				return uploadPosition{ref: v.Schema}, steps, v.Schema != nil
			}
		}
		return position, nil, false
	}
	position.ref = c.media.Schema
	position.media = c.kind
	if isOrderedUpload(c.media, c.kind) {
		if len(tail) == 0 {
			return position, nil, false
		}
		i, ok := uploadArrayIndex(tail[0])
		var exists bool
		position.ref, position.media, exists = orderedUploadPart(c.media, i)
		if !ok || !exists {
			return position, nil, false
		}
		position.raw = len(tail) == 1 && !isStructuredUpload(position.media)
		position.rawByType = position.raw && !isTextUpload(position.media)
		steps = append(steps, uploadStep{key: tail[0], index: i})
		tail = tail[1:]
	} else if c.kind == "multipart/form-data" && len(tail) > 0 {
		key := tail[0]
		part, ok := uploadProperty(position.ref, key)
		if !ok {
			return position, nil, false
		}
		steps = append(steps, uploadStep{key: key, index: -1})
		tail = tail[1:]
		if uploadArraySchema(schemaValue(part)) && len(tail) > 0 {
			i, ok := uploadArrayIndex(tail[0])
			part, exists := uploadItem(part, i)
			if !ok || !exists {
				return position, nil, false
			}
			position.ref = part
			steps = append(steps, uploadStep{key: tail[0], index: i})
			tail = tail[1:]
		} else {
			position.ref = part
		}
		position.media = uploadPartType(c.media.Encoding[key], position.ref)
		position.raw = len(tail) == 0 && !isStructuredUpload(position.media)
		position.rawByType = position.raw && !isTextUpload(position.media)
	} else if len(tail) == 0 && !strings.HasPrefix(c.kind, "multipart/") && c.kind != "application/x-www-form-urlencoded" {
		position.raw = !isJSONUpload(c.kind)
		position.rawByType = !isStructuredUpload(c.kind) && !isTextUpload(c.kind)
	}
	for _, key := range tail {
		s := schemaValue(position.ref)
		if s == nil {
			return position, nil, false
		}
		if uploadArraySchema(s) {
			i, valid := uploadArrayIndex(key)
			ref, ok := uploadItem(position.ref, i)
			if !valid || !ok {
				return position, nil, false
			}
			steps = append(steps, uploadStep{key: key, index: i})
			position.ref = ref
		} else {
			ref, ok := uploadProperty(position.ref, key)
			if !ok {
				return position, nil, false
			}
			steps = append(steps, uploadStep{key: key, index: -1})
			position.ref = ref
		}
	}
	return position, steps, true
}

func uploadArraySchema(s *openapi3.Schema) bool {
	return s != nil && (s.Type.Includes("array") || s.Items != nil || len(s.PrefixItems) > 0)
}

func schemaValue(ref *openapi3.SchemaRef) *openapi3.Schema {
	if ref == nil {
		return nil
	}
	return ref.Value
}

func uploadProperty(ref *openapi3.SchemaRef, key string) (*openapi3.SchemaRef, bool) {
	s := schemaValue(ref)
	if s == nil {
		return nil, false
	}
	property, ok := s.Properties[key]
	return property, ok && property != nil
}

func uploadArrayIndex(key string) (int, bool) {
	index, err := strconv.Atoi(key)
	return index, err == nil && index >= 0 && index <= 1024 && strconv.Itoa(index) == key
}

func uploadItem(ref *openapi3.SchemaRef, index int) (*openapi3.SchemaRef, bool) {
	s := schemaValue(ref)
	if s == nil || index < 0 {
		return nil, false
	}
	if index < len(s.PrefixItems) {
		return s.PrefixItems[index], s.PrefixItems[index] != nil
	}
	return s.Items, s.Items != nil
}

func isJSONUpload(kind string) bool {
	base, _, _ := mime.ParseMediaType(kind)
	return base == "application/json" || strings.HasSuffix(base, "+json")
}

func isXMLUpload(kind string) bool {
	base, _, _ := mime.ParseMediaType(kind)
	return base == "application/xml" || base == "text/xml" || strings.HasSuffix(base, "+xml")
}

func isTextUpload(kind string) bool {
	base, _, _ := mime.ParseMediaType(kind)
	return strings.HasPrefix(base, "text/")
}

func isStructuredUpload(kind string) bool {
	base, _, _ := mime.ParseMediaType(kind)
	return isJSONUpload(base) || isXMLUpload(base) || strings.HasPrefix(base, "multipart/") || base == "application/x-www-form-urlencoded"
}

func uploadEncoding(position uploadPosition, explicit string) (string, error) {
	s := schemaValue(position.ref)
	var declared string
	if s != nil {
		declared = strings.ToLower(s.ContentEncoding)
		if declared == "" {
			switch s.Format {
			case "byte":
				declared = "base64"
			case "binary":
				declared = "raw"
			}
		}
	}
	encoding := explicit
	if explicit == "" {
		encoding = declared
		if encoding == "" && position.rawByType && (s == nil || s.Type.IsEmpty() && len(s.Properties) == 0 && !uploadArraySchema(s)) {
			encoding = "raw"
		}
		if encoding == "" && position.raw && isTextUpload(position.media) && (s == nil || s.Type.IsEmpty() || s.Type.Includes("string")) {
			encoding = "text"
		}
	} else if declared != "" && explicit != declared && !(declared == "base64url" && explicit == "base64url-padded") {
		return "", uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "explicit file encoding conflicts with the declared schema")
	}
	switch encoding {
	case "raw":
		if !position.raw || s != nil && !s.Type.IsEmpty() && !s.Type.Includes("string") {
			return "", uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "raw file bytes are not supported at the declared position")
		}
	case "bytes":
		if s == nil || !s.Type.Includes("array") || schemaValue(s.Items) == nil || !s.Items.Value.Type.Includes("integer") {
			return "", uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "bytes encoding requires an integer array schema")
		}
	case "base64", "base64url", "base64url-padded", "data-url", "hex", "text":
		if s == nil && !position.raw || s != nil && !s.Type.IsEmpty() && !s.Type.Includes("string") {
			return "", uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "text encoding requires a string schema")
		}
	default:
		return "", uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "file encoding is unsupported or needs an explicit --file-encoding")
	}
	return encoding, nil
}

func materializeUpload(file resolvedUpload, limit int64, parameter bool) (any, int64, error) {
	reader := &exactUploadReader{source: file.file.Reader, left: file.file.Size}
	if file.encoding == "raw" {
		return &uploadBinary{Reader: reader, Size: file.file.Size, Filename: file.file.Filename}, 0, nil
	}
	if parameter {
		limit = min(limit, uploadAddressBudget)
	}
	size := file.file.Size
	// Size estimates include the temporary in-memory representation, including
	// the Go interface values needed for integer-array JSON encoding.
	switch file.encoding {
	case "base64", "base64url-padded":
		size = int64(base64.StdEncoding.EncodedLen(int(size)))
	case "base64url":
		size = int64(base64.RawURLEncoding.EncodedLen(int(size)))
	case "data-url":
		size = int64(base64.StdEncoding.EncodedLen(int(size))) + 256
	case "hex":
		size *= 2
	case "bytes":
		size *= 24
	}
	if size > limit || file.file.Size > limit {
		return nil, 0, uploadLimitError()
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, 0, uploadInputError("FILE_BINDING_INVALID", "upload source changed or could not be read")
	}
	switch file.encoding {
	case "base64":
		return base64.StdEncoding.EncodeToString(data), size, nil
	case "base64url":
		return base64.RawURLEncoding.EncodeToString(data), size, nil
	case "base64url-padded":
		return base64.URLEncoding.EncodeToString(data), size, nil
	case "hex":
		return hex.EncodeToString(data), size, nil
	case "text":
		if !utf8.Valid(data) {
			return nil, 0, uploadInputError("FILE_BINDING_INVALID", "text upload requires UTF-8")
		}
		return string(data), size, nil
	case "data-url":
		s := schemaValue(file.position.ref)
		if s == nil || s.ContentMediaType == "" {
			return nil, 0, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "data URL requires contentMediaType")
		}
		media, params, err := mime.ParseMediaType(s.ContentMediaType)
		if err != nil || len(params) > 0 || len(media) > 240 || strings.Contains(media, "*") {
			return nil, 0, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "data URL requires a concrete contentMediaType")
		}
		return "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(data), size, nil
	case "bytes":
		values := make([]any, len(data))
		for i, b := range data {
			values[i] = int(b)
		}
		return values, size, nil
	default:
		return nil, 0, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "unsupported file encoding")
	}
}

type exactUploadReader struct {
	source io.Reader
	left   int64
}

func (r *exactUploadReader) Read(p []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.left {
		p = p[:r.left]
	}
	n, err := r.source.Read(p)
	r.left -= int64(n)
	if errors.Is(err, io.EOF) && r.left != 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func placeUploadValue(current any, exists bool, steps []uploadStep, value any) (any, error) {
	invalid := func() (any, error) {
		return nil, uploadInputError("FILE_BINDING_INVALID", "file binding would replace a value, overlap a binding, or leave an array gap")
	}
	if len(steps) == 0 {
		if exists {
			return invalid()
		}
		return value, nil
	}
	step := steps[0]
	if step.index >= 0 {
		var list []any
		if exists {
			actual, ok := current.([]any)
			if !ok {
				return invalid()
			}
			list = slices.Clone(actual)
		}
		if step.index > len(list) {
			return invalid()
		}
		var child any
		childExists := step.index < len(list)
		if childExists {
			child = list[step.index]
		}
		next, err := placeUploadValue(child, childExists, steps[1:], value)
		if err != nil {
			return nil, err
		}
		if childExists {
			list[step.index] = next
		} else {
			list = append(list, next)
		}
		return list, nil
	}
	object := map[string]any{}
	if exists {
		actual, ok := current.(map[string]any)
		if !ok {
			return invalid()
		}
		for key, entry := range actual {
			object[key] = entry
		}
	}
	child, childExists := object[step.key]
	next, err := placeUploadValue(child, childExists, steps[1:], value)
	if err != nil {
		return nil, err
	}
	object[step.key] = next
	return object, nil
}

func serializeOpenAPIUploadParameter(p *openapi3.Parameter, value any, file bool) (string, error) {
	if file && p.In == "header" && p.Content == nil && !p.AllowReserved {
		if m, err := p.SerializationMethod(); err == nil && m.Style == "simple" {
			// A scalar string has no structural delimiters. Allow encoding
			// padding while retaining the HTTP builder's header validation.
			if s, ok := value.(string); ok {
				return s, nil
			}
		}
	}
	return serializeParameter(p, value)
}

func memoryUploadBody(contentType string, data []byte, limit int64) (uploadPreparedBody, error) {
	if int64(len(data)) > limit {
		return uploadPreparedBody{}, uploadLimitError()
	}
	return uploadPreparedBody{Reader: bytes.NewReader(data), Size: int64(len(data)), ContentType: contentType}, nil
}
