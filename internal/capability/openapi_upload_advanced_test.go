package capability

import (
	"context"
	"encoding/xml"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestSwaggerUploadNormalizationPreservesRequiredAndReferencedFormFields(t *testing.T) {
	doc, err := loadOpenAPIDocument(context.Background(), []byte(`swagger: '2.0'
info: {title: Upload, version: '1.0'}
host: example.test
schemes: [https]
consumes: [multipart/form-data]
parameters:
  document:
    name: file
    in: formData
    type: file
    required: true
paths:
  /upload:
    parameters:
      - $ref: '#/parameters/document'
    post:
      parameters:
        - in: formData
          name: tags
          type: array
          items: {type: string}
          collectionFormat: multi
      responses:
        '200': {description: ok}
`))
	if err != nil {
		t.Fatal(err)
	}
	body := doc.Paths.Value("/upload").Post.RequestBody.Value
	media := body.Content["multipart/form-data"]
	if !body.Required || media == nil || media.Schema.Value.Properties["file"].Value.Format != "binary" {
		t.Fatalf("formData was not normalized: %+v", body)
	}
	if got := media.Schema.Value.Required; len(got) != 1 || got[0] != "file" {
		t.Fatalf("file property requiredness lost: %v", got)
	}
	tags := media.Encoding["tags"]
	if tags == nil || tags.Style != "form" || tags.Explode == nil || !*tags.Explode {
		t.Fatalf("formData collectionFormat lost: %+v", tags)
	}
}

func TestOpenAPI32OrderedMultipartPreservesPositionEncodingAndHeaders(t *testing.T) {
	doc, err := loadOpenAPIDocument(context.Background(), []byte(`openapi: '3.2.0'
info: {title: Upload, version: '1.0'}
paths:
  /docs:
    post:
      requestBody:
        content:
          multipart/related; type="application/json":
            schema:
              type: array
              prefixItems:
                - type: object
                  properties: {filename: {type: string}}
                - {}
              items: {}
            prefixEncoding:
              - contentType: application/json
              - contentType: application/pdf
                headers:
                  Content-ID:
                    required: true
                    schema: {type: string, const: '<invoice>'}
            itemEncoding:
              contentType: application/octet-stream
      responses:
        '200': {description: ok}
`))
	if err != nil {
		t.Fatal(err)
	}
	const kind = `multipart/related; type="application/json"`
	media := doc.Paths.Value("/docs").Post.RequestBody.Value.Content[kind]
	if !isOrderedUpload(media, kind) {
		t.Fatal("ordered multipart was not recognized")
	}
	for index, expect := range []string{"application/json", "application/pdf", "application/octet-stream"} {
		if _, typ, ok := orderedUploadPart(media, index); !ok || typ != expect {
			t.Fatalf("part %d type = %q, want %q", index, typ, expect)
		}
	}
	payload := []any{map[string]any{"filename": "invoice.pdf"},
		&uploadBinary{Reader: strings.NewReader("pdf bytes"), Size: 9, Filename: "invoice.pdf"},
		&uploadBinary{Reader: strings.NewReader("extra"), Size: 5, Filename: "extra.bin"}}
	body, err := encodeOrderedUpload(media, kind, payload, 1024)
	if err != nil {
		t.Fatal(err)
	}
	base, params, err := mime.ParseMediaType(body.ContentType)
	if err != nil || base != "multipart/related" || params["type"] != "application/json" {
		t.Fatalf("multipart media params lost: %q %v", body.ContentType, err)
	}
	reader := multipart.NewReader(body.Reader, params["boundary"])
	expected := []struct{ kind, data, id string }{
		{"application/json", `{"filename":"invoice.pdf"}`, ""},
		{"application/pdf", "pdf bytes", "<invoice>"},
		{"application/octet-stream", "extra", ""},
	}
	for _, entry := range expected {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(part)
		if err != nil || part.Header.Get("Content-Type") != entry.kind || part.Header.Get("Content-ID") != entry.id || string(raw) != entry.data {
			t.Fatalf("unexpected multipart part: %+v %q %v", part.Header, raw, err)
		}
	}
	if _, err = reader.NextPart(); err != io.EOF {
		t.Fatalf("expected end of multipart body, got %v", err)
	}
}

func TestStructuredXMLUploadNamespacesAttributesEscapingAndBounds(t *testing.T) {
	doc, err := loadOpenAPIDocument(context.Background(), []byte(`openapi: '3.1.0'
info: {title: Upload, version: '1.0'}
paths:
  /docs:
    post:
      requestBody:
        content:
          application/xml:
            schema:
              type: object
              xml: {name: Upload, namespace: 'urn:example:docs', prefix: d}
              properties:
                title:
                  type: string
                  xml: {attribute: true}
                file:
                  type: string
                  contentEncoding: base64
                labels:
                  type: array
                  xml: {name: Labels, wrapped: true}
                  items:
                    type: string
                    xml: {name: Label}
      responses:
        '200': {description: ok}
`))
	if err != nil {
		t.Fatal(err)
	}
	ref := doc.Paths.Value("/docs").Post.RequestBody.Value.Content["application/xml"].Schema
	form := map[string]any{"title": `Report "A" & <B>`, "file": "JVBERg==", "labels": []any{"R&D", "数据"}}
	result, err := encodeXMLUpload(ref, form, 1024)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		XMLName xml.Name
		Title   string   `xml:"title,attr"`
		File    string   `xml:"file"`
		Labels  []string `xml:"Labels>Label"`
	}
	if err := xml.Unmarshal(result, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.XMLName != (xml.Name{Space: "urn:example:docs", Local: "Upload"}) || parsed.Title != form["title"] ||
		parsed.File != "JVBERg==" || len(parsed.Labels) != 2 || parsed.Labels[0] != "R&D" || parsed.Labels[1] != "数据" {
		t.Fatalf("unexpected document %s: %+v", result, parsed)
	}
	if _, err := encodeXMLUpload(ref, form, int64(len(result)-1)); err == nil {
		t.Fatal("XML wire byte budget ignored")
	}
	form["title"] = "invalid\x01"
	if _, err := encodeXMLUpload(ref, form, 1024); err == nil {
		t.Fatal("illegal XML control byte accepted")
	}
	unsupported := &openapi3.SchemaRef{Value: &openapi3.Schema{
		XML: &openapi3.XML{Name: "Document", Extensions: map[string]any{"nodeType": "cdata"}},
	}}
	if _, err := encodeXMLUpload(unsupported, "encoded", 1024); err == nil {
		t.Fatal("unsupported XML mapping silently emitted")
	}
}

func TestOrderedMultipartItemSchemaValidatesStreamLengths(t *testing.T) {
	media := &openapi3.MediaType{
		ItemSchema: &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type: &openapi3.Types{"string"}, Format: "binary", MinLength: 3,
		}},
	}
	if _, typ, ok := orderedUploadPart(media, 0); !ok || typ != "application/octet-stream" {
		t.Fatalf("itemSchema media type = %q, ok = %v", typ, ok)
	}
	short := []any{&uploadBinary{Reader: strings.NewReader("hi"), Size: 2}}
	if _, err := encodeOrderedUpload(media, "multipart/mixed", short, 1024); err == nil {
		t.Fatal("too-short file was accepted")
	} else if code, _ := ErrorDetails(err); code != "FILE_BINDING_INVALID" {
		t.Fatalf("unexpected failure code: %s: %v", code, err)
	}
	valid := []any{&uploadBinary{Reader: strings.NewReader("valid"), Size: 5}}
	if _, err := encodeOrderedUpload(media, "multipart/mixed", valid, 1024); err != nil {
		t.Fatalf("valid itemSchema file rejected: %v", err)
	}
}
