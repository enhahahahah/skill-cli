package capability

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"
)

type uploadMIMEPart struct {
	Headers textproto.MIMEHeader
	Reader  io.Reader
	Size    int64
}

func buildUploadMultipart(contentType string, parts []uploadMIMEPart, limit int64) (uploadPreparedBody, error) {
	var frames bytes.Buffer
	writer := multipart.NewWriter(&frames)
	var readers []io.Reader
	var length, metadata int64
	appendFrame := func() error {
		n := int64(frames.Len())
		if n > limit-length || n > (1<<20)-metadata {
			return uploadLimitError()
		}
		length += n
		metadata += n
		readers = append(readers, bytes.NewReader(bytes.Clone(frames.Bytes())))
		frames.Reset()
		return nil
	}
	for _, part := range parts {
		if part.Size < 0 || part.Size > limit-length {
			return uploadPreparedBody{}, uploadLimitError()
		}
		if _, err := writer.CreatePart(part.Headers); err != nil {
			return uploadPreparedBody{}, err
		}
		if err := appendFrame(); err != nil {
			return uploadPreparedBody{}, err
		}
		if part.Size > limit-length {
			return uploadPreparedBody{}, uploadLimitError()
		}
		length += part.Size
		readers = append(readers, part.Reader)
	}
	if err := writer.Close(); err != nil {
		return uploadPreparedBody{}, err
	}
	if err := appendFrame(); err != nil {
		return uploadPreparedBody{}, err
	}
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(kind, "multipart/") || params["boundary"] != "" {
		return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "invalid multipart media type")
	}
	params["boundary"] = writer.Boundary()
	return uploadPreparedBody{Reader: io.MultiReader(readers...), Size: length, ContentType: mime.FormatMediaType(kind, params)}, nil
}

func (p *openAPIProvider) encodeUploadBody(c uploadCandidate, value any, limit int64) (uploadPreparedBody, error) {
	ref, validation := c.media.Schema, value
	if containsUploadBinary(value) {
		if err := p.validateUploadNonFileValues(ref, value); err != nil {
			return uploadPreparedBody{}, err
		}
	}
	projected, schema, err := projectUploadValidation(ref, value)
	if err != nil {
		return uploadPreparedBody{}, err
	}
	validation = projected
	if schema != nil {
		if err := p.validateSchema(schema, validation); err != nil {
			return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "request body does not satisfy the selected OpenAPI schema")
		}
	}
	if f, ok := value.(*uploadBinary); ok {
		if f.Size > limit {
			return uploadPreparedBody{}, uploadLimitError()
		}
		return uploadPreparedBody{Reader: f.Reader, Size: f.Size, ContentType: c.mime}, nil
	}
	switch {
	case isJSONUpload(c.kind):
		if err := clearUploadMediaOnlyOptions(c.media); err != nil {
			return uploadPreparedBody{}, err
		}
		payload, err := json.Marshal(value)
		if err != nil {
			return uploadPreparedBody{}, err
		}
		return memoryUploadBody(c.mime, payload, min(limit, uploadBufferBudget))
	case isOrderedUpload(c.media, c.kind):
		return encodeOrderedUpload(c.media, c.mime, value, limit)
	case c.kind == "multipart/form-data":
		return encodeNamedUpload(c.media, c.mime, value, limit)
	case c.kind == "application/x-www-form-urlencoded":
		return encodeFormUpload(c.media, c.mime, value, min(limit, uploadBufferBudget))
	case isXMLUpload(c.kind):
		payload, err := encodeXMLUpload(c.media.Schema, value, min(limit, uploadBufferBudget))
		if err != nil {
			return uploadPreparedBody{}, err
		}
		return memoryUploadBody(c.mime, payload, limit)
	case isTextUpload(c.kind):
		s, ok := value.(string)
		if !ok {
			return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "selected text body requires a string")
		}
		return memoryUploadBody(c.mime, []byte(s), limit)
	default:
		return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "selected body uses an unsupported serializer")
	}
}

// A positional placeholder may relax a shared item schema for validation of
// the parent. Validate ordinary siblings against their original constraints.
func (p *openAPIProvider) validateUploadNonFileValues(ref *openapi3.SchemaRef, value any) error {
	s := schemaValue(ref)
	if s == nil {
		return nil
	}
	if !containsUploadBinary(value) {
		if err := p.validateSchema(s, value); err != nil {
			return uploadInputError("FILE_BINDING_INVALID", "request body does not satisfy the selected OpenAPI schema")
		}
		return nil
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if err := p.validateUploadNonFileValues(s.Properties[key], item); err != nil {
				return err
			}
		}
	case []any:
		for i, item := range v {
			ref, _ := uploadItem(ref, i)
			if err := p.validateUploadNonFileValues(ref, item); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearUploadMediaOnlyOptions(media *openapi3.MediaType) error {
	if media.ItemSchema != nil || len(media.Encoding) > 0 {
		return uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "unsupported encoding settings for a JSON body")
	}
	return nil
}

// Standard JSON schema validation sees the same shape as the outgoing payload.
// Only raw file string length is handled separately, against the actual bytes.
func projectUploadValidation(ref *openapi3.SchemaRef, value any) (any, *openapi3.Schema, error) {
	s := schemaValue(ref)
	if s != nil && (len(s.AnyOf) > 0 || len(s.OneOf) > 0 || len(s.AllOf) > 0 || s.Not != nil || s.If != nil ||
		len(s.DependentSchemas) > 0 || len(s.PatternProperties) > 0 || s.Contains != nil || s.UniqueItems ||
		len(s.Enum) > 0 || s.Const != nil) && containsUploadBinary(value) {
		return nil, nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "schema uses constraints which cannot be evaluated against streamed binary data")
	}
	switch v := value.(type) {
	case *uploadBinary:
		if s == nil {
			return "", nil, nil
		}
		if uint64(v.Size) < s.MinLength || s.MaxLength != nil && uint64(v.Size) > *s.MaxLength {
			return nil, nil, uploadInputError("FILE_BINDING_INVALID", "file size does not satisfy the OpenAPI field limits")
		}
		if s.Pattern != "" || s.Format != "" && s.Format != "binary" {
			return nil, nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "binary schema contains constraints which cannot be validated on a file stream")
		}
		sc := *s
		sc.MinLength, sc.MaxLength, sc.Format = 0, nil, ""
		return "", &sc, nil
	case map[string]any:
		if s == nil {
			return v, nil, nil
		}
		projected := make(map[string]any, len(v))
		sc := *s
		sc.Properties = make(openapi3.Schemas, len(s.Properties))
		for key, child := range s.Properties {
			sc.Properties[key] = child
		}
		for key, item := range v {
			child := sc.Properties[key]
			result, partial, err := projectUploadValidation(child, item)
			if err != nil {
				return nil, nil, err
			}
			projected[key] = result
			if partial != nil && partial != schemaValue(child) {
				sc.Properties[key] = &openapi3.SchemaRef{Value: partial}
			}
		}
		return projected, &sc, nil
	case []any:
		if s == nil {
			return v, nil, nil
		}
		projected := make([]any, len(v))
		sc := *s
		sc.PrefixItems = append(openapi3.SchemaRefs(nil), s.PrefixItems...)
		itemsChanged := false
		for i, item := range v {
			child := s.Items
			prefix := i < len(sc.PrefixItems)
			if prefix {
				child = sc.PrefixItems[i]
			}
			result, partial, err := projectUploadValidation(child, item)
			if err != nil {
				return nil, nil, err
			}
			projected[i] = result
			if partial != nil && partial != schemaValue(child) {
				if prefix {
					sc.PrefixItems[i] = &openapi3.SchemaRef{Value: partial}
				} else if !itemsChanged {
					sc.Items = &openapi3.SchemaRef{Value: partial}
					itemsChanged = true
				}
			}
		}
		return projected, &sc, nil
	default:
		return v, s, nil
	}
}

func containsUploadBinary(value any) bool {
	switch v := value.(type) {
	case *uploadBinary:
		return true
	case map[string]any:
		for _, item := range v {
			if containsUploadBinary(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if containsUploadBinary(item) {
				return true
			}
		}
	}
	return false
}

func uploadPartType(encoding *openapi3.Encoding, ref *openapi3.SchemaRef) string {
	if encoding != nil && encoding.ContentType != "" {
		return encoding.ContentType
	}
	s := schemaValue(ref)
	if s != nil && (s.Type.Includes("object") || len(s.Properties) > 0 || uploadArraySchema(s)) {
		return "application/json"
	}
	if s != nil && s.Type.IsEmpty() && s.ContentEncoding == "" && s.ContentMediaType != "" {
		return s.ContentMediaType
	}
	if s == nil || s.Type.IsEmpty() && s.ContentEncoding == "" || s.Format == "binary" || s.Format == "byte" || s.ContentEncoding != "" {
		return "application/octet-stream"
	}
	return "text/plain"
}

func encodeNamedUpload(media *openapi3.MediaType, contentType string, data any, limit int64) (uploadPreparedBody, error) {
	object, ok := data.(map[string]any)
	if !ok || len(object) > 96 {
		return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "multipart requires a bounded object")
	}
	parts := []uploadMIMEPart{}
	var buffered, size int64
	for _, key := range sortedUploadKeys(object) {
		if !validUploadMIMEValue(key) || key == "" {
			return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "invalid multipart field name")
		}
		ref, _ := uploadProperty(media.Schema, key)
		enc := media.Encoding[key]
		items, isArray := object[key].([]any)
		if !isArray {
			items = []any{object[key]}
		}
		if isArray && enc != nil {
			joined, err := joinUploadMultipartItems(items, enc)
			if err != nil {
				return uploadPreparedBody{}, err
			}
			if joined != nil {
				items = []any{*joined}
			}
		}
		if len(items) > 128-len(parts) {
			return uploadPreparedBody{}, uploadInputError("UPLOAD_TOO_LARGE", "multipart contains too many parts")
		}
		for i, item := range items {
			child := ref
			if isArray {
				child, _ = uploadItem(ref, i)
			}
			kind := uploadPartType(enc, child)
			base, params, err := mime.ParseMediaType(kind)
			if err != nil || strings.Contains(base, "*") {
				return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "multipart part requires a single concrete media type")
			}
			h := textproto.MIMEHeader{"Content-Type": {mime.FormatMediaType(base, params)}}
			cd := map[string]string{"name": key}
			if file, ok := item.(*uploadBinary); ok {
				if !validUploadMIMEValue(file.Filename) || file.Filename == "" || path.Base(strings.ReplaceAll(file.Filename, "\\", "/")) != file.Filename {
					return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "multipart file requires a safe base filename")
				}
				cd["filename"] = file.Filename
			}
			h.Set("Content-Disposition", mime.FormatMediaType("form-data", cd))
			if err := addUploadPartHeaders(h, enc); err != nil {
				return uploadPreparedBody{}, err
			}
			_, raw := item.(*uploadBinary)
			partLimit := limit - size
			if !raw {
				partLimit = min(partLimit, uploadBufferBudget-buffered)
			}
			part, err := createUploadMIMEPart(h, base, child, item, partLimit)
			if err != nil {
				return uploadPreparedBody{}, err
			}
			if part.Size > partLimit {
				return uploadPreparedBody{}, uploadLimitError()
			}
			size += part.Size
			if !raw {
				buffered += part.Size
			}
			parts = append(parts, part)
		}
	}
	return buildUploadMultipart(contentType, parts, limit)
}

func joinUploadMultipartItems(items []any, enc *openapi3.Encoding) (*string, error) {
	if enc.AllowReserved {
		return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "multipart field cannot use allowReserved")
	}
	separator := ","
	switch enc.Style {
	case "", "form":
		if enc.Explode == nil || *enc.Explode {
			return nil, nil
		}
	case "pipeDelimited", "spaceDelimited":
		if enc.Explode != nil && *enc.Explode {
			return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "delimited multipart arrays require explode=false")
		}
		separator = " "
		if enc.Style == "pipeDelimited" {
			separator = "|"
		}
	default:
		return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "multipart field uses unsupported collection serialization")
	}
	texts := make([]string, 0, len(items))
	for _, item := range items {
		text, err := scalar(item)
		if err != nil || strings.Contains(text, separator) {
			return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "delimited multipart array requires scalar values without the separator")
		}
		texts = append(texts, text)
	}
	joined := strings.Join(texts, separator)
	return &joined, nil
}

func validUploadMIMEValue(s string) bool {
	return len(s) <= 255 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func addUploadPartHeaders(dst textproto.MIMEHeader, enc *openapi3.Encoding) error {
	if enc == nil {
		return nil
	}
	for name, ref := range enc.Headers {
		// Content-Type/Content-Disposition are derived from the media, part
		// name and basename. Connection or credential headers stay protected.
		if dst.Get(name) != "" {
			continue
		}
		if strings.EqualFold(name, "Content-Transfer-Encoding") {
			return uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "explicit part Content-Transfer-Encoding is unsupported")
		}
		if ref == nil || ref.Value == nil {
			return uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "unresolved multipart part header")
		}
		s := schemaValue(ref.Value.Schema)
		var literal any
		if s != nil {
			literal = s.Const
			if literal == nil {
				literal = s.Default
			}
			if literal == nil && len(s.Enum) == 1 {
				literal = s.Enum[0]
			}
		}
		if literal == nil && !ref.Value.Required {
			continue
		}
		text, err := scalar(literal)
		if err != nil || !validUploadMIMEValue(text) || validateRequestHeaders(map[string]string{name: text}) != nil {
			return uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "multipart part header requires a supported static value")
		}
		dst.Set(name, text)
	}
	return nil
}

func createUploadMIMEPart(h textproto.MIMEHeader, kind string, ref *openapi3.SchemaRef, value any, limit int64) (uploadMIMEPart, error) {
	if raw, ok := value.(*uploadBinary); ok {
		return uploadMIMEPart{Headers: h, Reader: raw.Reader, Size: raw.Size}, nil
	}
	var payload []byte
	var err error
	switch {
	case isJSONUpload(kind):
		payload, err = json.Marshal(value)
	case isXMLUpload(kind):
		payload, err = encodeXMLUpload(ref, value, min(limit, uploadBufferBudget))
	default:
		var text string
		text, err = scalar(value)
		payload = []byte(text)
	}
	if err != nil {
		return uploadMIMEPart{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "cannot encode multipart part under its media type")
	}
	if int64(len(payload)) > min(limit, uploadBufferBudget) {
		return uploadMIMEPart{}, uploadLimitError()
	}
	return uploadMIMEPart{Headers: h, Reader: bytes.NewReader(payload), Size: int64(len(payload))}, nil
}

func sortedUploadKeys[V any](object map[string]V) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func encodeFormUpload(media *openapi3.MediaType, contentType string, data any, limit int64) (uploadPreparedBody, error) {
	object, ok := data.(map[string]any)
	if !ok {
		return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "URL-encoded form requires an object")
	}
	var body strings.Builder
	appendField := func(value string) error {
		separator := 0
		if body.Len() > 0 {
			separator = 1
		}
		if int64(len(value))+int64(separator) > limit-int64(body.Len()) {
			return uploadLimitError()
		}
		if separator != 0 {
			body.WriteByte('&')
		}
		body.WriteString(value)
		return nil
	}
	for _, name := range sortedUploadKeys(object) {
		value := object[name]
		enc := media.Encoding[name]
		if enc != nil && (enc.Style != "" || enc.Explode != nil || enc.AllowReserved) {
			param := &openapi3.Parameter{Name: name, In: "query", Style: enc.Style, Explode: enc.Explode, AllowReserved: enc.AllowReserved}
			text, err := serializeParameter(param, value)
			if err != nil {
				return uploadPreparedBody{}, err
			}
			if text != "" {
				if err := appendField(text); err != nil {
					return uploadPreparedBody{}, err
				}
			}
			continue
		}
		if enc != nil && len(enc.Headers) > 0 {
			return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "URL-encoded form field cannot carry individual headers")
		}
		items, array := value.([]any)
		if !array {
			items = []any{value}
		}
		for _, item := range items {
			var text string
			var err error
			if enc != nil && isJSONUpload(enc.ContentType) {
				var raw []byte
				raw, err = json.Marshal(item)
				text = string(raw)
			} else if _, structured := item.(map[string]any); structured {
				var raw []byte
				raw, err = json.Marshal(item)
				text = string(raw)
			} else {
				text, err = scalar(item)
			}
			if err != nil {
				return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "URL-encoded form field has an unsupported representation")
			}
			if err := appendField(url.QueryEscape(name) + "=" + url.QueryEscape(text)); err != nil {
				return uploadPreparedBody{}, err
			}
		}
	}
	return uploadPreparedBody{Reader: strings.NewReader(body.String()), Size: int64(body.Len()), ContentType: contentType}, nil
}

func checkConfiguredUploadHeaders(cfg ProviderConfig, req *http.Request, params map[string]bool, operation operation, hasBody bool) error {
	if !hasBody && len(params) == 0 {
		return nil
	}
	headerIsBound := func(name string) bool {
		for _, item := range operation.params {
			if item.Value != nil && item.Value.In == "header" && params[item.Value.Name] && strings.EqualFold(name, item.Value.Name) {
				return true
			}
		}
		return false
	}
	conflict := func(name string) error {
		return uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", fmt.Sprintf("configured header %s conflicts with the upload contract", name))
	}
	for name, value := range cfg.Headers {
		if (hasBody && strings.EqualFold(name, "Content-Type") && value != req.Header.Get("Content-Type")) || headerIsBound(name) {
			return conflict(name)
		}
	}
	for name := range cfg.HeaderCredentials {
		if hasBody && strings.EqualFold(name, "Content-Type") || headerIsBound(name) {
			return conflict(name)
		}
	}
	return nil
}
