package capability

import (
	"mime"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

const uploadDescriptionLimit = 128

func describeUpload(o operation, definitions openapi3.Schemas, includeSchema bool) []uploadMediaDescription {
	if o.op == nil {
		return nil
	}
	var parameters []uploadFileDescription
	for _, ref := range o.params {
		if len(parameters) == uploadDescriptionLimit {
			break
		}
		if v := ref.Value; v != nil {
			if position, _, ok := findUploadPosition(o, uploadCandidate{}, []string{v.Name}); ok {
				if entry, ok := describeUploadBinding(position, "/"+escapeUploadPointer(v.Name)); ok {
					entry.In = v.In
					parameters = append(parameters, entry)
				}
			}
		}
	}
	var options []uploadMediaDescription
	if ref := o.op.RequestBody; ref != nil && ref.Value != nil {
		content := ref.Value.Content
		for _, mediaType := range sortedUploadMedia(content) {
			kind, params, err := mime.ParseMediaType(mediaType)
			if err != nil || strings.Contains(kind, "*") || params["boundary"] != "" {
				continue
			}
			candidate := uploadCandidate{media: content[mediaType], mime: mediaType, kind: kind}
			entries := append([]uploadFileDescription(nil), parameters...)
			remaining := 4096
			walkUploadBindings(o, candidate, candidate.media.Schema, []string{"body"}, "/body", map[*openapi3.Schema]bool{}, &entries, &remaining)
			// Alternative body media types matter even with no inferred file
			// encoding because call can explicitly select their encoder.
			if len(entries) > 0 || len(content) > 1 || !isJSONUpload(kind) {
				option := uploadMediaDescription{ContentType: mediaType, FileBindings: entries, BodyRequired: ref.Value.Required}
				if includeSchema {
					option.BodySchema = bundleOpenAPISchema(schemaForUploadMedia(candidate.media, kind), definitions)
					if option.BodySchema == nil {
						option.BodySchema = map[string]any{}
					}
				}
				options = append(options, option)
			}
		}
	}
	if len(options) == 0 && len(parameters) > 0 {
		options = append(options, uploadMediaDescription{FileBindings: parameters})
	}
	return options
}

func schemaForUploadMedia(media *openapi3.MediaType, kind string) any {
	if media.Schema != nil {
		return media.Schema
	}
	if isOrderedUpload(media, kind) && media.ItemSchema != nil {
		return map[string]any{"type": "array", "items": media.ItemSchema}
	}
	return map[string]any{}
}

func describeUploadBinding(position uploadPosition, pointer string) (uploadFileDescription, bool) {
	encoding, err := uploadEncoding(position, "")
	if err != nil {
		return uploadFileDescription{}, false
	}
	entry := uploadFileDescription{Pointer: pointer, Encoding: encoding}
	if schema := schemaValue(position.ref); schema != nil {
		entry.ContentMediaType = schema.ContentMediaType
	}
	if entry.ContentMediaType == "" && position.rawByType {
		entry.ContentMediaType = position.media
	}
	return entry, true
}

func walkUploadBindings(o operation, c uploadCandidate, ref *openapi3.SchemaRef, path []string, pointer string, ancestors map[*openapi3.Schema]bool, entries *[]uploadFileDescription, remaining *int) {
	if len(path) > 16 || len(*entries) == uploadDescriptionLimit || *remaining == 0 {
		return
	}
	*remaining -= 1
	if position, _, ok := findUploadPosition(o, c, path); ok {
		if entry, ok := describeUploadBinding(position, pointer); ok {
			*entries = append(*entries, entry)
			if len(*entries) == uploadDescriptionLimit {
				return
			}
		}
	}
	s := schemaValue(ref)
	if len(path) == 1 && isOrderedUpload(c.media, c.kind) {
		var length int
		if s != nil {
			length = len(s.PrefixItems)
		}
		for i := 0; i <= min(length, 1024) && len(*entries) < uploadDescriptionLimit; i++ {
			item, _, exists := orderedUploadPart(c.media, i)
			if !exists {
				continue
			}
			key, display := strconv.Itoa(i), strconv.Itoa(i)
			if i == length {
				display = "*"
			}
			walkUploadBindings(o, c, item, append(path, key), pointer+"/"+display, ancestors, entries, remaining)
		}
		return
	}
	if s == nil || ancestors[s] {
		return
	}
	ancestors[s] = true
	defer delete(ancestors, s)
	for _, key := range sortedUploadKeys(s.Properties) {
		walkUploadBindings(o, c, s.Properties[key], append(path, key), pointer+"/"+escapeUploadPointer(key), ancestors, entries, remaining)
	}
	for index, item := range s.PrefixItems {
		key := strconv.Itoa(index)
		walkUploadBindings(o, c, item, append(path, key), pointer+"/"+key, ancestors, entries, remaining)
	}
	if s.Items != nil {
		walkUploadBindings(o, c, s.Items, append(path, strconv.Itoa(len(s.PrefixItems))), pointer+"/*", ancestors, entries, remaining)
	}
}

func escapeUploadPointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
