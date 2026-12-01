package capability

import (
	"context"
	"encoding/json"
	"github.com/getkin/kin-openapi/openapi3"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func extendedOpenAPI(t *testing.T, version string, server string, paths string) Provider {
	t.Helper()
	spec := `{"openapi":"` + version + `","info":{"title":"fixture","version":"1"},"servers":[{"url":"` + server + `"}],"paths":` + paths + `}`
	file := filepath.Join(t.TempDir(), "api.json")
	if err := os.WriteFile(file, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := newOpenAPI(context.Background(), ProviderConfig{Spec: file}, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenAPICompositeParameterWireEncoding(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.RawPath != "/items/a%2Cb,c%2Fd" {
			t.Errorf("escaped path = %q request %q", r.URL.RawPath, r.RequestURI)
		}
		if got := r.URL.Query()["tag"]; len(got) != 2 || got[0] != "a,b" || got[1] != "x y" {
			t.Errorf("tags=%v", got)
		}
		if r.URL.Query().Get("filter[city]") != "北 京" || r.URL.Query().Get("state") != "ok" {
			t.Errorf("query=%s", r.URL.RawQuery)
		}
		if r.Header.Get("X-Shape") != "a=1,b=2" {
			t.Errorf("header=%q", r.Header.Get("X-Shape"))
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	p := extendedOpenAPI(t, "3.0.3", server.URL, `{"/items/{ids}":{"get":{"operationId":"find","parameters":[
 {"name":"ids","in":"path","required":true,"schema":{"type":"array","items":{"type":"string"}}},
 {"name":"tag","in":"query","schema":{"type":"array","items":{"type":"string"}}},
 {"name":"filter","in":"query","style":"deepObject","explode":true,"schema":{"type":"object","additionalProperties":{"type":"string"}}},
 {"name":"props","in":"query","schema":{"type":"object","additionalProperties":{"type":"string"}}},
 {"name":"X-Shape","in":"header","explode":true,"schema":{"type":"object","additionalProperties":{"type":"integer"}}}
 ],"responses":{"200":{"description":"ok"}}}}}`)
	_, err := p.Invoke(context.Background(), "find", map[string]any{"ids": []any{"a,b", "c/d"}, "tag": []any{"a,b", "x y"}, "filter": map[string]any{"city": "北 京"}, "props": map[string]any{"state": "ok"}, "X-Shape": map[string]any{"b": 2, "a": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestOpenAPI31JSONSchemaAssertions(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; io.WriteString(w, `{}`) }))
	defer server.Close()
	p := extendedOpenAPI(t, "3.1.0", server.URL, `{"/check":{"post":{"operationId":"check","requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"object","properties":{"kind":{"const":"safe"},"tuple":{"type":"array","prefixItems":[{"type":"string"},{"type":"integer"}],"items":false},"optional":{"type":["string","null"]},"score":{"type":"number","exclusiveMinimum":2}},"required":["kind","tuple","optional","score"],"unevaluatedProperties":false}}}},"responses":{"200":{"description":"ok"}}}}}`)
	valid := map[string]any{"kind": "safe", "tuple": []any{"x", 3}, "optional": nil, "score": 3}
	if _, err := p.Invoke(context.Background(), "check", map[string]any{"body": valid}); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"kind", "tuple", "score", "extra"} {
		body := map[string]any{}
		for k, v := range valid {
			body[k] = v
		}
		switch field {
		case "kind":
			body[field] = "secret-invalid"
		case "tuple":
			body[field] = []any{4, "x"}
		case "score":
			body[field] = 2
		case "extra":
			body[field] = true
		}
		_, err := p.Invoke(context.Background(), "check", map[string]any{"body": body})
		if err == nil {
			t.Errorf("%s assertion ignored", field)
		} else if strings.Contains(err.Error(), "secret-invalid") {
			t.Fatal("validation leaked input")
		}
	}
	if calls != 1 {
		t.Fatalf("invalid calls reached upstream: %d", calls)
	}
}

func TestOpenAPIInlineMultipartWireAndLimits(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := r.ParseMultipartForm(4096); err != nil {
			t.Error(err)
		}
		if r.FormValue("title") != "你好" || strings.Join(r.MultipartForm.Value["tags"], ",") != "one,two" {
			t.Errorf("form=%v", r.MultipartForm)
		}
		io.WriteString(w, `{}`)
	}))
	defer server.Close()
	p := extendedOpenAPI(t, "3.0.3", server.URL, `{"/form":{"post":{"operationId":"form","requestBody":{"required":true,"content":{"multipart/form-data":{"schema":{"type":"object","properties":{"title":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}}},"required":["title"]}}}},"responses":{"200":{"description":"ok"}}}}}`)
	args := map[string]any{"body": map[string]any{"title": "你好", "tags": []any{"one", "two"}}}
	if err := p.(interface {
		Validate(context.Context, string, map[string]any) error
	}).Validate(context.Background(), "form", args); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("dry run called upstream")
	}
	if _, err := p.Invoke(context.Background(), "form", args); err != nil {
		t.Fatal(err)
	}
	p.(*openAPIProvider).limit = 30
	if _, err := p.Invoke(context.Background(), "form", args); err == nil {
		t.Fatal("multipart limit ignored")
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	desc, err := p.(*openAPIProvider).Describe(context.Background(), "form")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(desc.InputSchema)
	if !strings.Contains(string(raw), `"body"`) {
		t.Fatal("multipart missing from schema")
	}
}

func TestOpenAPIUnsupportedSerializationNoRequest(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()
	for _, parameter := range []string{
		`{"name":"v","in":"cookie","schema":{"type":"string"}}`,
		`{"name":"v","in":"path","required":true,"style":"matrix","schema":{"type":"string"}}`,
		`{"name":"v","in":"query","allowReserved":true,"schema":{"type":"string"}}`,
		`{"name":"v","in":"header","schema":{"type":"string"}}`,
	} {
		p := extendedOpenAPI(t, "3.0.3", server.URL, `{"/{v}":{"get":{"operationId":"get","parameters":[`+parameter+`],"responses":{"200":{"description":"ok"}}}}}`)
		if _, err := p.Invoke(context.Background(), "get", map[string]any{"v": "a,b"}); err == nil {
			t.Fatal("unsupported parameter accepted", parameter)
		}
	}
	p := extendedOpenAPI(t, "3.0.3", server.URL, `{"/":{"get":{"operationId":"get","parameters":[{"name":"v","in":"query","schema":{"type":"object"}},{"name":"x","in":"query","schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}`)
	if _, err := p.Invoke(context.Background(), "get", map[string]any{"v": map[string]any{"x": "one"}, "x": "two"}); err == nil {
		t.Fatal("collision ignored")
	}
	if calls != 0 {
		t.Fatal("invalid call reached upstream")
	}
}
func TestOpenAPIParameterSerializationVariants(t *testing.T) {
	cases := []struct {
		name, in, style string
		explode         bool
		value           any
		want            string
	}{
		{"v", "query", "form", false, []any{"a,b", "c"}, "v=a%2Cb,c"},
		{"v", "query", "form", false, map[string]any{"b": "2", "a": "x,y"}, "v=a,x%2Cy,b,2"},
		{"v", "path", "simple", true, map[string]any{"b": "2", "a": "x,y"}, "a=x%2Cy,b=2"},
		{"v", "header", "simple", false, []any{"x", "y"}, "x,y"},
	}
	for _, tt := range cases {
		t.Run(tt.in+tt.style+tt.want, func(t *testing.T) {
			p := &openapi3.Parameter{Name: tt.name, In: tt.in, Style: tt.style, Explode: &tt.explode}
			got, err := serializeParameter(p, tt.value)
			if err != nil || got != tt.want {
				t.Fatalf("%q %v want %q", got, err, tt.want)
			}
		})
	}
}

func TestOpenAPI31RefSiblingAndBooleanSchemas(t *testing.T) {
	file := filepath.Join(t.TempDir(), "api.json")
	spec := `{"openapi":"3.1.1","info":{"title":"fixture","version":"1"},"servers":[{"url":"https://example.com"}],"components":{"schemas":{"Base":{"type":"string"}}},"paths":{"/":{"post":{"operationId":"check","requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"v":{"$ref":"#/components/schemas/Base","maxLength":2},"forbidden":false},"required":["v"]}}}},"responses":{"200":{"description":"ok"}}}}}}`
	if err := os.WriteFile(file, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	provider, err := newOpenAPI(context.Background(), ProviderConfig{Spec: file}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	p := provider.(*openAPIProvider)
	if err := p.Validate(context.Background(), "check", map[string]any{"body": map[string]any{"v": "ok"}}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{{"v": "long"}, {"v": "ok", "forbidden": 1}} {
		if err := p.Validate(context.Background(), "check", map[string]any{"body": body}); err == nil {
			t.Fatal("3.1 assertion ignored", body)
		}
	}
}
func TestOpenAPIMultipartRejectsUnsafeForms(t *testing.T) {
	for _, test := range []struct {
		name, media string
		body        map[string]any
	}{
		{"binary", `{"schema":{"type":"object","properties":{"file":{"type":"string","format":"binary"}}}}`, map[string]any{"file": "C:/private.txt"}},
		{"encoding", `{"schema":{"type":"object"},"encoding":{"field":{"contentType":"application/json"}}}`, map[string]any{"field": "x"}},
		{"nested", `{"schema":{"type":"object"}}`, map[string]any{"field": map[string]any{"x": 1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var media openapi3.MediaType
			if err := json.Unmarshal([]byte(test.media), &media); err != nil {
				t.Fatal(err)
			}
			if _, _, err := encodeMultipart(&media, test.body, 4096); err == nil {
				t.Fatal("unsafe multipart accepted")
			}
		})
	}
}
