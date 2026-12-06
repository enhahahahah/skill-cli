package capability

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/textproto"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"
)

func isOrderedUpload(media *openapi3.MediaType, contentType string) bool {
	base, _, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(base, "multipart/") || media == nil {
		return false
	}
	if _, ok := media.Extensions["prefixEncoding"]; ok {
		return true
	}
	if _, ok := media.Extensions["itemEncoding"]; ok {
		return true
	}
	if media.ItemSchema != nil {
		return true
	}
	schema := schemaValue(media.Schema)
	return schema != nil && (schema.Type.Includes("array") || len(schema.PrefixItems) > 0 || schema.Items != nil)
}

func orderedUploadPart(media *openapi3.MediaType, index int) (*openapi3.SchemaRef, string, bool) {
	ref, enc, err := resolveOrderedPart(media, index)
	if err != nil {
		return nil, "", false
	}
	return ref, orderedPartContentType(ref, enc), true
}

func resolveOrderedPart(media *openapi3.MediaType, index int) (*openapi3.SchemaRef, *openapi3.Encoding, error) {
	if media == nil || index < 0 || len(media.Encoding) != 0 {
		return nil, nil, errors.New("positional multipart cannot use named encoding")
	}
	var ref *openapi3.SchemaRef
	schema := schemaValue(media.Schema)
	switch {
	case schema == nil && media.ItemSchema != nil:
		ref = media.ItemSchema
	case schema != nil && (schema.Type.Includes("array") || len(schema.PrefixItems) > 0 || schema.Items != nil):
		if index < len(schema.PrefixItems) {
			ref = schema.PrefixItems[index]
		} else {
			ref = schema.Items
			if ref == nil {
				ref = media.ItemSchema
			}
		}
	default:
		return nil, nil, errors.New("positional multipart requires an array schema or itemSchema")
	}
	if def := schemaValue(ref); def != nil && def.Always != nil && !*def.Always {
		return nil, nil, errors.New("multipart position does not allow a value")
	}
	var encoding any
	if prefix, ok := media.Extensions["prefixEncoding"]; ok {
		list, ok := prefix.([]any)
		if !ok {
			return nil, nil, errors.New("invalid positional multipart prefixEncoding")
		}
		if index < len(list) {
			encoding = list[index]
			if encoding == nil {
				return nil, nil, errors.New("null positional multipart encoding")
			}
		} else {
			encoding = media.Extensions["itemEncoding"]
		}
	} else {
		encoding = media.Extensions["itemEncoding"]
	}
	if encoding == nil {
		return ref, nil, nil
	}
	data, err := json.Marshal(encoding)
	var enc openapi3.Encoding
	if err != nil || json.Unmarshal(data, &enc) != nil {
		return nil, nil, errors.New("invalid positional multipart encoding")
	}
	return ref, &enc, nil
}

func orderedPartContentType(ref *openapi3.SchemaRef, enc *openapi3.Encoding) string {
	return uploadPartType(enc, ref)
}

func encodeOrderedUpload(media *openapi3.MediaType, contentType string, value any, limit int64) (uploadPreparedBody, error) {
	items, ok := value.([]any)
	if !ok {
		return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "positional multipart body must be an array")
	}
	if len(items) > 64 {
		return uploadPreparedBody{}, uploadInputError("UPLOAD_TOO_LARGE", "positional multipart accepts at most 64 parts")
	}
	base, _, err := mime.ParseMediaType(contentType)
	if err != nil || !isOrderedUpload(media, contentType) {
		return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "invalid positional multipart media type")
	}
	var bytesUsed int64
	parts := make([]uploadMIMEPart, 0, len(items))
	for index, value := range items {
		ref, enc, err := resolveOrderedPart(media, index)
		if err != nil {
			return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", fmt.Sprintf("multipart part %d: %s", index, err))
		}
		if media.ItemSchema != nil && ref == media.ItemSchema {
			projected, def, err := projectUploadValidation(ref, value)
			if err != nil {
				return uploadPreparedBody{}, err
			}
			if def != nil && def.VisitJSON(projected, openapi3.EnableJSONSchema2020()) != nil {
				return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", fmt.Sprintf("multipart part %d does not satisfy itemSchema", index))
			}
		}
		kind := orderedPartContentType(ref, enc)
		headers, err := orderedPartHeaders(enc, kind)
		if err != nil {
			return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", fmt.Sprintf("multipart part %d: %s", index, err))
		}
		if base == "multipart/form-data" {
			disposition, params, err := mime.ParseMediaType(headers.Get("Content-Disposition"))
			if err != nil || disposition != "form-data" || params["name"] == "" {
				return uploadPreparedBody{}, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "positional multipart form-data requires a Content-Disposition name for each part")
			}
		}
		part := uploadMIMEPart{Headers: headers}
		if binary, ok := value.(*uploadBinary); ok {
			part.Reader, part.Size = binary.Reader, binary.Size
			if binary.Filename != "" {
				disposition, params, err := mime.ParseMediaType(headers.Get("Content-Disposition"))
				if headers.Get("Content-Disposition") == "" {
					disposition, params, err = "attachment", map[string]string{}, nil
				}
				if err != nil || !validUploadMIMEValue(binary.Filename) || strings.ContainsAny(binary.Filename, "/\\") {
					return uploadPreparedBody{}, uploadInputError("FILE_BINDING_INVALID", "invalid multipart upload filename or part disposition")
				}
				if params["filename"] == "" {
					params["filename"] = binary.Filename
				}
				headers.Set("Content-Disposition", mime.FormatMediaType(disposition, params))
			}
		} else {
			raw, err := encodeOrderedPart(ref, kind, value, min(limit-bytesUsed, uploadBufferBudget))
			if err != nil {
				return uploadPreparedBody{}, fmt.Errorf("multipart part %d: %w", index, err)
			}
			part.Reader, part.Size = bytes.NewReader(raw), int64(len(raw))
		}
		if part.Size < 0 || part.Size > limit-bytesUsed {
			return uploadPreparedBody{}, uploadLimitError()
		}
		bytesUsed += part.Size
		parts = append(parts, part)
	}
	return buildUploadMultipart(contentType, parts, limit)
}

func orderedPartHeaders(enc *openapi3.Encoding, kind string) (textproto.MIMEHeader, error) {
	base, params, err := mime.ParseMediaType(kind)
	if err != nil || strings.Contains(base, "*") || strings.HasPrefix(base, "multipart/") {
		return nil, errors.New("multipart part needs a concrete supported media type")
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Type", mime.FormatMediaType(base, params))
	if enc == nil {
		return h, nil
	}
	if enc.Style != "" || enc.Explode != nil || enc.AllowReserved || len(enc.Extensions) != 0 {
		return nil, errors.New("positional multipart encoding options are unsupported")
	}
	for name, ref := range enc.Headers {
		key := textproto.CanonicalMIMEHeaderKey(name)
		switch key {
		case "Content-Type":
			continue
		case "Content-Id", "Content-Disposition", "Content-Location", "Content-Description":
		default:
			return nil, errors.New("unsupported multipart part header")
		}
		if h.Get(key) != "" {
			return nil, errors.New("duplicate multipart part header")
		}
		if ref == nil || ref.Value == nil {
			return nil, errors.New("unresolved multipart part header")
		}
		field := ref.Value
		schema := schemaValue(field.Schema)
		var raw any
		if schema != nil {
			raw = schema.Const
			if raw == nil && len(schema.Enum) == 1 {
				raw = schema.Enum[0]
			}
			if raw == nil {
				raw = schema.Default
			}
		}
		if raw == nil && !field.Required {
			continue
		}
		value, ok := raw.(string)
		if !ok || len(value) > 4096 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, errors.New("multipart part header needs a fixed safe string")
		}
		if schema.VisitJSON(value, openapi3.EnableJSONSchema2020()) != nil {
			return nil, errors.New("multipart part header does not match its schema")
		}
		h.Set(key, value)
	}
	return h, nil
}

func encodeOrderedPart(ref *openapi3.SchemaRef, contentType string, value any, limit int64) ([]byte, error) {
	base, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, err
	}
	var raw []byte
	switch {
	case base == "application/json" || strings.HasSuffix(base, "+json"):
		if containsOrderedBinary(value) {
			return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "embedded binary requires an explicit representation in a JSON part")
		}
		raw, err = json.Marshal(value)
	case base == "application/xml" || base == "text/xml" || strings.HasSuffix(base, "+xml"):
		return encodeXMLUpload(ref, value, limit)
	case strings.HasPrefix(base, "text/"):
		var text string
		text, err = scalar(value)
		raw = []byte(text)
	default:
		encoded, ok := value.(string)
		def := schemaValue(ref)
		if !ok || def == nil || def.ContentEncoding == "" && def.Format != "byte" {
			return nil, uploadInputError("FILE_BINDING_INVALID", "multipart binary part requires a file binding")
		}
		raw = []byte(encoded)
	}
	if err != nil {
		return nil, uploadInputError("FILE_BINDING_INVALID", "multipart part does not match its media type")
	}
	if int64(len(raw)) > limit {
		return nil, uploadLimitError()
	}
	return raw, nil
}

func containsOrderedBinary(value any) bool {
	switch v := value.(type) {
	case *uploadBinary:
		return true
	case []any:
		for _, item := range v {
			if containsOrderedBinary(item) {
				return true
			}
		}
	case map[string]any:
		for _, item := range v {
			if containsOrderedBinary(item) {
				return true
			}
		}
	}
	return false
}
