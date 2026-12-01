package capability

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"go.yaml.in/yaml/v4"
)

func compatibilitySpec(t *testing.T, data []byte, yamlFormat bool) string {
	t.Helper()
	if yamlFormat {
		var doc any
		if e := json.Unmarshal(data, &doc); e != nil {
			t.Fatal(e)
		}
		var e error
		data, e = yaml.Marshal(doc)
		if e != nil {
			t.Fatal(e)
		}
	}
	file := filepath.Join(t.TempDir(), "api.spec")
	if e := os.WriteFile(file, data, 0600); e != nil {
		t.Fatal(e)
	}
	return file
}
func TestSwaggerNormalizationBodyRefsAndNoAutoAuth(t *testing.T) {
	for _, yamlFormat := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "yaml"}[yamlFormat], func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/pets/42" || r.Method != "POST" || r.URL.RawQuery != "tag=a%2Cb,x+y&labels=a%7Cb|x+y" {
					t.Errorf("wire %s %s", r.Method, r.RequestURI)
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("X-API-Key") != "" || r.Header.Get("Cookie") != "" {
					t.Error("spec security automatically authenticated")
				}
				b, _ := io.ReadAll(r.Body)
				if string(b) != `{"name":"cat"}` {
					t.Error(string(b))
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"ok":true}`)
			}))
			defer server.Close()
			spec := `{"swagger":"2.0","info":{"title":"compat","version":"1"},"host":"` + strings.TrimPrefix(server.URL, "http://") + `","basePath":"/v1","schemes":["http"],"consumes":["application/json"],"produces":["application/json"],"securityDefinitions":{"key":{"type":"apiKey","in":"header","name":"X-API-Key"}},"security":[{"key":[]}],"parameters":{"tags":{"name":"tag","in":"query","type":"array","items":{"type":"string"}}},"definitions":{"Pet":{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}},"paths":{"/pets/{id}":{"parameters":[{"in":"path","name":"id","required":true,"type":"integer"}],"post":{"operationId":"savePet","parameters":[{"$ref":"#/parameters/tags"},{"in":"query","name":"labels","type":"array","items":{"type":"string"},"collectionFormat":"pipes"},{"in":"body","name":"pet","required":true,"schema":{"$ref":"#/definitions/Pet"}}],"responses":{"200":{"description":"ok","schema":{"$ref":"#/definitions/Pet"}}}}}}}`
			t.Setenv("X_API_KEY", "must-not-be-sent")
			provider, e := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), yamlFormat)}, 1<<20)
			if e != nil {
				t.Fatal(e)
			}
			defer provider.Close()
			caps, e := provider.Discover(context.Background())
			if e != nil || len(caps) != 1 || caps[0].ID != "savePet" {
				t.Fatal(caps, e)
			}
			described, e := provider.(*openAPIProvider).Describe(context.Background(), "savePet")
			if e != nil {
				t.Fatal(e)
			}
			schema, _ := json.Marshal(described.InputSchema)
			if !strings.Contains(string(schema), `"name"`) {
				t.Fatal("internal body ref missing", string(schema))
			}
			args := map[string]any{"id": 42, "tag": []any{"a,b", "x y"}, "labels": []any{"a|b", "x y"}, "body": map[string]any{"name": "cat"}}
			if _, e = provider.(*openAPIProvider).invoke(context.Background(), "savePet", args, true); e != nil {
				t.Fatal(e)
			}
			if calls.Load() != 0 {
				t.Fatal("dry-run sent business call")
			}
			invalid := map[string]any{"id": 42, "body": map[string]any{}}
			if _, e = provider.Invoke(context.Background(), "savePet", invalid); e == nil || calls.Load() != 0 {
				t.Fatal("body ref validation did not stop call", e)
			}
			if _, e = provider.Invoke(context.Background(), "savePet", args); e != nil || calls.Load() != 1 {
				t.Fatal(e, calls.Load())
			}
		})
	}
}

func TestSwaggerExternalReferencesAndUnsupportedCollections(t *testing.T) {
	var fetched atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fetched.Add(1); io.WriteString(w, `{"type":"string"}`) }))
	defer external.Close()
	for _, ref := range []string{external.URL + "/schema.json", "file:///tmp/secret.json"} {
		spec := `{"swagger":"2.0","info":{"title":"bad","version":"1"},"definitions":{"Secret":{"$ref":"` + ref + `"}},"paths":{}}`
		if _, e := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: external.URL}, 1<<20); e == nil {
			t.Fatal("external Swagger ref allowed", ref)
		}
	}
	if fetched.Load() != 0 {
		t.Fatal("external ref fetched")
	}
	for _, format := range []string{"tsv", "unknown"} {
		spec := `{"swagger":"2.0","info":{"title":"bad","version":"1"},"parameters":{"tags":{"in":"query","name":"tags","type":"array","items":{"type":"string"},"collectionFormat":"` + format + `"}},"paths":{}}`
		if _, e := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), true), URL: external.URL}, 1<<20); e == nil {
			t.Fatal("unsupported collectionFormat normalized silently")
		}
	}
}

func TestDelimitedQueryComponentEncodingAndValidation(t *testing.T) {
	for _, style := range []string{"spaceDelimited", "pipeDelimited"} {
		t.Run(style, func(t *testing.T) {
			var calls atomic.Int32
			raw := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw = r.URL.RawQuery
				io.WriteString(w, `{}`)
			}))
			defer server.Close()
			paths := `{"/items":{"get":{"operationId":"get","parameters":[{"in":"query","name":"values","style":"` + style + `","explode":false,"schema":{"type":"array","items":{"type":"string"}}}],"responses":{"200":{"description":"ok"}}}}}`
			p := extendedOpenAPI(t, "3.1.0", server.URL, paths)
			args := map[string]any{"values": []any{"a|b", "北 京", "%/,+"}}
			if _, e := p.(*openAPIProvider).invoke(context.Background(), "get", args, true); e != nil || calls.Load() != 0 {
				t.Fatal("dry-run", e)
			}
			if _, e := p.Invoke(context.Background(), "get", args); e != nil {
				t.Fatal(e)
			}
			separator := "%20"
			if style == "pipeDelimited" {
				separator = "|"
			}
			want := "values=" + strings.Join([]string{"a%7Cb", "%E5%8C%97+%E4%BA%AC", "%25%2F%2C%2B"}, separator)
			if raw != want {
				t.Fatalf("query %q want %q", raw, want)
			}
			for _, v := range []any{"scalar", map[string]any{"x": "y"}, []any{[]any{"nested"}}} {
				if _, e := p.Invoke(context.Background(), "get", map[string]any{"values": v}); e == nil || calls.Load() != 1 {
					t.Fatal("invalid composite sent", e)
				}
			}
			if _, e := p.Invoke(context.Background(), "get", map[string]any{"values": []any{}}); e != nil || raw != "values=" {
				t.Fatal("empty array", raw, e)
			}
		})
	}
}

func TestDelimitedStylesRejectExplodeAndQueryKeyCollisions(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	for _, style := range []string{"spaceDelimited", "pipeDelimited"} {
		for _, explode := range []bool{false, true} {
			exp := "false"
			if explode {
				exp = "true"
			}
			paths := `{"/items":{"get":{"operationId":"get","parameters":[{"in":"query","name":"values","style":"` + style + `","explode":` + exp + `,"schema":{"type":"array","items":{"type":"string"}}},{"in":"query","name":"filter","schema":{"type":"object","additionalProperties":{"type":"string"}}}],"responses":{"200":{"description":"ok"}}}}}`
			p := extendedOpenAPI(t, "3.0.3", server.URL, paths)
			args := map[string]any{"values": []any{"one", "two"}}
			if !explode {
				args["filter"] = map[string]any{"values": "collision"}
			}
			for _, dryRun := range []bool{false, true} {
				if _, e := p.(*openAPIProvider).invoke(context.Background(), "get", args, dryRun); e == nil {
					t.Fatal("invalid explode/collision accepted", style, explode, dryRun)
				}
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid delimited calls sent", calls.Load())
	}
}
