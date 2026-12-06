package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestOpenAPIUploadCodecsConstructWireValues(t *testing.T) {
	for _, tc := range []struct{ name, field, codec, input, expected string }{
		{"base64", `{"type":"string","contentEncoding":"base64"}`, "", "\xfb\xff", `"+/8="`},
		{"base64url", `{"type":"string","contentEncoding":"base64url"}`, "", "\xfb\xff", `"-_8"`},
		{"base64url-padded", `{"type":"string","contentEncoding":"base64url"}`, "base64url-padded", "\xfb\xff", `"-_8="`},
		{"base64 OpenAPI 3.0 format", `{"type":"string","format":"byte"}`, "", "\xfb\xff", `"+/8="`},
		{"bytes", `{"type":"array","items":{"type":"integer","minimum":0,"maximum":255}}`, "bytes", "\xfb\xff", `[251,255]`},
		{"hex", `{"type":"string"}`, "hex", "\xfb\xff", `"fbff"`},
		{"data-url", `{"type":"string","contentMediaType":"application/pdf"}`, "data-url", "\xfb\xff", `"data:application/pdf;base64,+/8="`},
		{"utf8", `{"type":"string"}`, "text", "报告\n", `"报告\n"`},
		{"invalid UTF-8", `{"type":"string"}`, "text", "\xfb\xff", ""},
		{"unsupported declared encoding", `{"type":"string","contentEncoding":"gzip"}`, "", "\xfb\xff", ""},
		{"cannot override unsupported encoding", `{"type":"string","contentEncoding":"gzip"}`, "base64", "\xfb\xff", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				calls <- body
				_, _ = io.WriteString(w, `{}`)
			}))
			defer upstream.Close()
			spec := `{"openapi":"3.1.0","info":{"title":"Upload","version":"1"},"paths":{"/upload":{"post":{"operationId":"upload","requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"object","required":["file"],"properties":{"file":` + tc.field + `}}}}},"responses":{"200":{"description":"ok"}}}}}}`
			ctx := context.Background()
			p, err := newOpenAPI(ctx, ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: upstream.URL}, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			file := UploadBinding{Pointer: "/body/file", Filename: "local.txt", Reader: strings.NewReader(tc.input), Size: int64(len(tc.input)), Encoding: tc.codec}
			data, err := p.(*openAPIProvider).Upload(ctx, "upload", nil, UploadOptions{Files: []UploadBinding{file}, MaxBytes: 1024}, false)
			if tc.expected == "" {
				if err == nil || len(calls) != 0 || !reflect.DeepEqual(data, map[string]any{"invoked": false}) {
					t.Fatal("invalid file was sent", data, err)
				}
				return
			}
			if err != nil || len(calls) != 1 {
				t.Fatal("expected one request", data, err)
			}
			var fields map[string]json.RawMessage
			if payload := <-calls; json.Unmarshal(payload, &fields) != nil || !bytes.Equal(fields["file"], []byte(tc.expected)) {
				t.Errorf("wire body %s, want file %s", payload, tc.expected)
			}
		})
	}
}

func TestDescribeOpenAPIUploadIncludesAlternativeBodyContracts(t *testing.T) {
	spec := `openapi: 3.2.0
info: {title: Upload, version: '1'}
components:
  schemas:
    Metadata:
      type: object
      required: [name, file]
      properties:
        name: {type: string}
        file: {type: string, contentEncoding: base64}
paths:
  /upload:
    post:
      operationId: upload
      requestBody:
        required: true
        content:
          application/xml:
            schema: {$ref: '#/components/schemas/Metadata'}
          multipart/related:
            schema:
              type: array
              prefixItems:
                - {$ref: '#/components/schemas/Metadata'}
                - {}
            prefixEncoding:
              - {contentType: application/json}
              - {contentType: application/pdf}
      responses:
        '200': {description: ok}
`
	ctx := context.Background()
	p, err := newOpenAPI(ctx, ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: "https://example.com"}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	description, err := p.(*openAPIProvider).Describe(ctx, "upload")
	if err != nil {
		t.Fatal(err)
	}
	options := description.RequestBodyOptions
	if len(options) != 2 {
		t.Fatalf("unexpected media options: %#v", description.RequestBodyOptions)
	}
	for _, option := range options {
		bundled, ok := option.BodySchema["$defs"].(map[string]any)
		if !ok || !option.BodyRequired || !reflect.DeepEqual(
			bundled["Metadata"].(map[string]any)["required"], []any{"name", "file"},
		) {
			t.Errorf("required surrounding metadata absent for %s: %#v", option.ContentType, option)
		}
		if len(option.FileBindings) == 0 {
			t.Errorf("file binding absent for %s", option.ContentType)
		}
	}
	if annotations, ok := description.Annotations.(map[string]any); !ok || annotations["requestBodyContractHash"] == nil {
		t.Errorf("expected origin spec digest: %#v", description.Annotations)
	}
}
