package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReviewSwaggerWireCollectionsAndHeaderProtection(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		want := "default=a%2Cb,x+y&multi=a%2Cb&multi=x+y&space=a%2Cb%20x+y&pipe=a%2Cb|x+y"
		if r.URL.RawQuery != want {
			t.Errorf("raw query %q != %q", r.URL.RawQuery, want)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected credential from spec")
		}
		io.WriteString(w, `{}`)
	}))
	defer upstream.Close()
	spec := `{"swagger":"2.0","info":{"title":"review","version":"1"},"paths":{"/":{"get":{"operationId":"find","parameters":[{"in":"query","name":"default","type":"array","items":{"type":"string"}},{"in":"query","name":"multi","type":"array","collectionFormat":"multi","items":{"type":"string"}},{"in":"query","name":"space","type":"array","collectionFormat":"ssv","items":{"type":"string"}},{"in":"query","name":"pipe","type":"array","collectionFormat":"pipes","items":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`
	provider, err := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), true), URL: upstream.URL}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{}
	for _, name := range []string{"default", "multi", "space", "pipe"} {
		args[name] = []any{"a,b", "x y"}
	}
	if err = provider.(*openAPIProvider).Validate(context.Background(), "find", args); err != nil || calls.Load() != 0 {
		t.Fatal("dry run invoked", err)
	}
	if _, err = provider.Invoke(context.Background(), "find", args); err != nil || calls.Load() != 1 {
		t.Fatal(err)
	}
	for _, name := range []string{"Authorization", "Cookie", "Host", "Content-Length"} {
		t.Run(name, func(t *testing.T) {
			changed := `{"swagger":"2.0","info":{"title":"review","version":"1"},"paths":{"/":{"get":{"operationId":"find","parameters":[{"in":"header","name":"` + name + `","type":"string"}],"responses":{"200":{"description":"ok"}}}}}}`
			p, e := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(changed), false), URL: upstream.URL}, 1<<20)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = p.Invoke(context.Background(), "find", map[string]any{name: "42"}); e == nil || calls.Load() != 1 {
				t.Fatal("protected header sent", e)
			}
		})
	}
}

func TestReviewSwaggerMalformedNodesDoNotPanic(t *testing.T) {
	for _, fragment := range []string{
		`"paths":{"/":null}`,
		`"paths":{"/":{"get":null}}`,
		`"paths":{"/":{"parameters":[null],"get":{"responses":{"200":{"description":"ok"}}}}}`,
		`"paths":{"/":{"get":{"parameters":[null],"responses":{"200":{"description":"ok"}}}}}`,
		`"parameters":{"bad":null},"paths":{}`,
		`"definitions":{"bad":null},"paths":{}`,
		`"responses":{"bad":null},"paths":{}`,
		`"securityDefinitions":{"bad":null},"paths":{}`,
		`"paths":{"/":{"get":{"responses":{"200":null}}}}`,
	} {
		t.Run(fragment, func(t *testing.T) {
			defer func() {
				if v := recover(); v != nil {
					t.Fatalf("untrusted spec panicked: %v", v)
				}
			}()
			spec := `{"swagger":"2.0","info":{"title":"review","version":"1"},` + fragment + `}`
			_, _ = newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: "https://example.com"}, 1<<20)
		})
	}
}

func TestReviewSwaggerExternalReferencesNeverFetched(t *testing.T) {
	var fetched atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		io.WriteString(w, `{"type":"string","title":"external-read-sentinel"}`)
	}))
	defer external.Close()
	file := filepath.Join(t.TempDir(), "secret-schema.json")
	if err := os.WriteFile(file, []byte(`{"type":"string","title":"external-read-sentinel"}`), 0600); err != nil {
		t.Fatal(err)
	}
	fileURI := "file:///" + filepath.ToSlash(file)
	for _, ref := range []string{external.URL + "/schema.json", fileURI, "secret-schema.json#/Token"} {
		escaped, _ := json.Marshal(ref)
		for _, fragment := range []string{
			`"definitions":{"Secret":{"$ref":` + string(escaped) + `}},"paths":{}`,
			`"parameters":{"Secret":{"$ref":` + string(escaped) + `}},"paths":{}`,
			`"responses":{"Secret":{"$ref":` + string(escaped) + `}},"paths":{}`,
			`"paths":{"/":{"get":{"parameters":[{"$ref":` + string(escaped) + `}],"responses":{"200":{"description":"ok"}}}}}`,
		} {
			spec := `{"swagger":"2.0","info":{"title":"review","version":"1"},` + fragment + `}`
			_, err := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: external.URL}, 1<<20)
			if err == nil {
				t.Fatal("external reference accepted", ref, fragment)
			}
			if strings.Contains(err.Error(), "external-read-sentinel") {
				t.Fatal("external content leaked", err)
			}
		}
	}
	if fetched.Load() != 0 {
		t.Fatalf("external ref GET count %d", fetched.Load())
	}
}

func TestReviewSwaggerDisallowedCollectionsAreExplicit(t *testing.T) {
	for _, test := range []struct{ location, format string }{{"query", "tsv"}, {"query", "invalid"}, {"header", "multi"}, {"path", "ssv"}, {"formData", "csv"}} {
		spec := fmt.Sprintf(`{"swagger":"2.0","info":{"title":"review","version":"1"},"paths":{"/":{"get":{"operationId":"find","parameters":[{"in":%q,"name":"values","type":"array","collectionFormat":%q,"items":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`, test.location, test.format)
		if _, err := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: "https://example.com"}, 1<<20); err == nil {
			t.Fatal("unsupported mapping silently accepted", test)
		}
	}
}

func TestReviewOpenAPINullNodesDoNotPanic(t *testing.T) {
	for _, fragment := range []string{
		`"paths":{"/":null}`,
		`"paths":{"/":{"get":null}}`,
		`"paths":{"/":{"parameters":[null],"get":{"responses":{"200":{"description":"ok"}}}}}`,
		`"paths":{"/":{"get":{"parameters":[null],"responses":{"200":{"description":"ok"}}}}}`,
		`"servers":[null],"paths":{}`,
	} {
		t.Run(fragment, func(t *testing.T) {
			defer func() {
				if v := recover(); v != nil {
					t.Fatalf("untrusted OpenAPI spec panicked: %v", v)
				}
			}()
			spec := `{"openapi":"3.1.0","info":{"title":"review","version":"1"},` + fragment + `}`
			_, _ = newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false), URL: "https://example.com"}, 1<<20)
		})
	}
}

func TestReviewOpenAPINullDerivedServerDoesNotPanic(t *testing.T) {
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("null server panicked: %v", v)
		}
	}()
	spec := `{"openapi":"3.0.3","info":{"title":"review","version":"1"},"servers":[null],"paths":{}}`
	if _, err := newOpenAPI(context.Background(), ProviderConfig{Spec: compatibilitySpec(t, []byte(spec), false)}, 1<<20); err == nil {
		t.Fatal("null derived server accepted")
	}
}
