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
	"time"

	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

const openAPIAuthTestSpec = `{
  "openapi":"3.0.3", "info":{"title":"Auth fixture","version":"1"},
  "security":[{"key":[],"token":[]}],
  "paths":{
    "/and":{"get":{"operationId":"and"}},
    "/or":{"get":{"operationId":"or","security":[{"key":[]},{"token":[]}]}},
    "/public":{"get":{"operationId":"public","security":[]}},
    "/optional":{"get":{"operationId":"optional","security":[{"key":[]},{}]}},
    "/upload":{"put":{"operationId":"upload","security":[{"token":[]}],"requestBody":{"required":true,"content":{"application/octet-stream":{}}}}},
    "/stream":{"get":{"operationId":"stream","security":[{"token":[]}],"responses":{"200":{"description":"ok","content":{"text/event-stream":{"schema":{"type":"string"}}}}}}}
  },
  "components":{"securitySchemes":{
    "key":{"type":"apiKey","in":"header","name":"X-API-Key"},
    "token":{"type":"http","scheme":"bearer"}
  }}
}`

func TestOpenAPIOperationAuth(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SKILLCLI_TEST_API_KEY", "fixture-key")
	t.Setenv("SKILLCLI_TEST_TOKEN", "fixture-token")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var key, bearer string
		switch r.URL.Path {
		case "/and":
			key, bearer = "fixture-key", "Bearer fixture-token"
		case "/or":
			key = "fixture-key"
		case "/stream":
			bearer = "Bearer fixture-token"
		}
		if r.Header.Get("X-API-Key") != key || r.Header.Get("Authorization") != bearer {
			t.Errorf("unexpected authentication for %s", r.URL.Path)
		}
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: ready\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	spec := filepath.Join(t.TempDir(), "openapi.json")
	if err := os.WriteFile(spec, []byte(openAPIAuthTestSpec), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := ProviderConfig{Type: "openapi", URL: srv.URL, Spec: spec, AuthBindings: map[string]OpenAPIAuthBinding{
		"key": {Credential: "key"}, "token": {Credential: "token"},
	}}
	newRuntime := func(provider ProviderConfig) *Runtime {
		r := New(Config{Providers: map[string]ProviderConfig{"demo": provider}, Credentials: map[string]credentials.Definition{
			"key": {Source: "env", Env: "SKILLCLI_TEST_API_KEY"}, "token": {Source: "env", Env: "SKILLCLI_TEST_TOKEN"},
		}}, 1<<20)
		t.Cleanup(r.Close)
		return r
	}
	r := newRuntime(cfg)
	checkError := func(runtime *Runtime, req Request, want string) {
		t.Helper()
		before := calls.Load()
		_, err := runtime.Execute(ctx, req)
		if code, _ := ErrorDetails(err); code != want || calls.Load() != before {
			t.Fatalf("want %s before any invocation, got %s (%v)", want, code, err)
		}
	}
	checkError(r, Request{Action: "call", Target: "demo.or"}, "AUTH_AMBIGUOUS")
	checkError(r, Request{Action: "request", Target: "demo", Method: "GET", Path: "/and"}, "AUTH_REQUIRED")
	for _, id := range []string{"and", "public", "optional"} {
		if _, err := r.Execute(ctx, Request{Action: "call", Target: "demo." + id}); err != nil {
			t.Fatalf("call %s: %v", id, err)
		}
	}
	value, err := r.Execute(ctx, Request{Action: "describe", Target: "demo.and"})
	if err != nil {
		t.Fatal(err)
	}
	output, err := json.Marshal(value)
	if err != nil || !strings.Contains(string(output), `"security":{"requirements":[{"key":[],"token":[]}],"managed":true}`) || strings.Contains(string(output), "fixture-") {
		t.Fatalf("invalid security metadata: %s (%v)", output, err)
	}
	cfg.AuthPreference = []string{"key"}
	r = newRuntime(cfg)
	for _, id := range []string{"or", "and", "public"} {
		if _, err := r.Execute(ctx, Request{Action: "call", Target: "demo." + id}); err != nil {
			t.Fatalf("call with preference %s: %v", id, err)
		}
	}
	var stream strings.Builder
	if _, err := r.StreamOperation(ctx, "demo.stream", nil, nil, StreamOptions{Writer: &stream, StartupTimeout: 5 * time.Second}); err != nil || !strings.Contains(stream.String(), "ready") {
		t.Fatalf("authenticated stream: %v, %q", err, stream.String())
	}
	t.Setenv("SKILLCLI_TEST_TOKEN", "")
	before := calls.Load()
	stream.Reset()
	streamResult, err := r.StreamOperation(ctx, "demo.stream", nil, nil, StreamOptions{Writer: &stream, StartupTimeout: 5 * time.Second})
	if code, _ := ErrorDetails(err); code != "AUTH_FAILED" || streamResult.InvocationAttempted || calls.Load() != before {
		t.Fatalf("expected preflight stream failure: %+v, %v (%s)", streamResult, err, code)
	}
	file := UploadBinding{Pointer: "/body", Reader: strings.NewReader("a"), Size: 1}
	value, err = r.ExecuteUpload(ctx, "demo.upload", nil, UploadOptions{Files: []UploadBinding{file}, MaxBytes: 1024}, false, "")
	uploadResult, _ := value.(map[string]any)
	if code, _ := ErrorDetails(err); code != "AUTH_FAILED" || uploadResult["invoked"] != false || calls.Load() != before {
		t.Fatalf("expected preflight upload failure: %+v, %v (%s)", value, err, code)
	}
	cfg.AuthPreference = nil
	cfg.AuthBindings = map[string]OpenAPIAuthBinding{"key": {Credential: "key"}}
	checkError(newRuntime(cfg), Request{Action: "call", Target: "demo.and"}, "AUTH_REQUIRED")
}

func TestOpenAPIAuthRequiresTrustedLocalConfigAndHeaderAPIKey(t *testing.T) {
	config := []byte(`{"providers":{"remote":{"type":"openapi","url":"https://docs.example/api","spec":"https://docs.example/spec","auth_bindings":{"token":{"oauth":{"client_id":"demo","issuer":"https://issuer.example","redirect_url":"http://127.0.0.1:1234/return"}}}}}}`)
	if _, err := ParseConfigContext(context.Background(), config, "https://docs.example/conf"); err == nil {
		t.Fatal("remote configuration accepted a managed OAuth binding")
	}
	path := filepath.Join(t.TempDir(), "openapi.json")
	spec := strings.ReplaceAll(openAPIAuthTestSpec, `"in":"header"`, `"in":"query"`)
	if err := os.WriteFile(path, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := newOpenAPI(context.Background(), ProviderConfig{Type: "openapi", URL: "https://api.example", Spec: path, AuthBindings: map[string]OpenAPIAuthBinding{
		"key": {Credential: "key"},
	}}, 1<<20)
	if code, _ := ErrorDetails(err); code != "CONFIG_ERROR" {
		t.Fatalf("expected unsupported query binding, got %v", err)
	}
	err = CheckOpenAPIOAuth(context.Background(), ProviderConfig{Type: "openapi", URL: "https://api.example", Spec: path, AuthBindings: map[string]OpenAPIAuthBinding{
		"token": {OAuth: &oauthclient.Config{Issuer: "https://issuer.example", ClientID: "test", RedirectURL: "http://127.0.0.1:1234/return"}},
	}}, 1<<20)
	if code, _ := ErrorDetails(err); code != "CONFIG_ERROR" {
		t.Fatalf("expected consent preflight to reject an OAuth binding on a bearer scheme, got %v", err)
	}
}
