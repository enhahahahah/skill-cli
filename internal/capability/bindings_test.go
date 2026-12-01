package capability

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wolvever/skill-cli/internal/credentials"
)

func TestBindingExpansion(t *testing.T) {
	t.Setenv("BINDING_TOKEN", "sample-secret")
	t.Setenv("BINDING_EMPTY", "")
	t.Setenv("BINDING_LITERAL", "${NOT_RECURSIVE}")
	store := &credentialFixture{token: "stored-secret"}
	c := ProviderConfig{resolver: credentials.New(nil, store)}
	for _, tc := range []struct{ input, want string }{
		{"fixed", "fixed"}, {"Bearer ${BINDING_TOKEN}", "Bearer sample-secret"},
		{"${BINDING_EMPTY:-cn}", "cn"}, {"${BINDING_EMPTY:-}", ""},
		{"${BINDING_LITERAL}", "${NOT_RECURSIVE}"},
		{"Bearer ${keyring:work}", "Bearer stored-secret"},
	} {
		got, err := expandBinding(context.Background(), c, tc.input, true)
		if err != nil || got != tc.want {
			t.Fatalf("template expansion failed: %v", err)
		}
	}
	for _, input := range []string{"${BINDING_EMPTY}", "${}", "${bad-name}", "${BINDING_TOKEN", "${keyring:}", "${keyring:work:-fallback}", "${BINDING_TOKEN:-${NESTED}}", "value\r\nInjected: yes"} {
		if _, err := expandBinding(context.Background(), c, input, true); err == nil {
			t.Fatalf("accepted invalid binding %q", input)
		}
	}
	t.Setenv("BINDING_TOKEN", "secret\r\nInjected: yes")
	_, err := expandBinding(context.Background(), c, "${BINDING_TOKEN}", true)
	if err == nil || strings.Contains(err.Error(), "Injected") {
		t.Fatal("unsafe value accepted or disclosed")
	}
	t.Setenv("BINDING_TOKEN", strings.Repeat("x", 65537))
	if _, err := expandBinding(context.Background(), c, "${BINDING_TOKEN}", true); err == nil {
		t.Fatal("accepted oversized value")
	}
}

func TestBindingHeadersAcrossProtocols(t *testing.T) {
	for _, protocol := range []string{"http", "sse", "rest", "openapi"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("BINDING_TOKEN", "first")
			var calls atomic.Int32
			server := mcp.NewServer(&mcp.Implementation{Name: "bindings", Version: "1"}, nil)
			mcp.AddTool(server, &mcp.Tool{Name: "ping"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, map[string]bool, error) {
				return nil, map[string]bool{"ok": true}, nil
			})
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"ok":true}`))
			})
			if protocol == "http" {
				handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			}
			if protocol == "sse" {
				handler = mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return server }, nil)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer first" || r.Header.Get("X-Client") != "skill-cli" || r.Header.Get("X-API-Key") != "keyring-value" {
					t.Error("missing configured headers")
					w.WriteHeader(401)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer srv.Close()
			p := ProviderConfig{Type: "mcp", Transport: protocol, URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer ${BINDING_TOKEN}", "X-Client": "skill-cli", "X-API-Key": "${keyring:api}"}}
			if protocol == "rest" {
				p.Type = "http"
				p.Transport = ""
			}
			if protocol == "openapi" {
				p.Type = "openapi"
				p.Transport = ""
				p.Spec = filepath.Join(t.TempDir(), "api.json")
				os.WriteFile(p.Spec, []byte(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"paths":{"/ping":{"get":{"operationId":"ping","responses":{"200":{"description":"ok"}}}}}}`), 0600)
			}
			r := NewWithCredentials(Config{Providers: map[string]ProviderConfig{"test": p}}, 1<<20, credentials.New(nil, &credentialFixture{token: "keyring-value"}))
			defer r.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req := Request{Action: "call", Target: "test.ping"}
			if protocol == "rest" {
				req = Request{Action: "request", Target: "test", Method: "GET", Path: "/ping"}
			}
			if _, err := r.Execute(ctx, req); err != nil {
				t.Fatal(err)
			}
			if calls.Load() == 0 {
				t.Fatal("provider was never reached")
			}
		})
	}
}

func TestTemplateStdioEnvironment(t *testing.T) {
	t.Setenv("SKILL_CLI_AUTH_STDIO_HELPER", "1")
	t.Setenv("BINDING_STDIO", "fake-stdio-token")
	for _, value := range []string{"fake-stdio-token", "${BINDING_STDIO}", "${keyring:stdio}"} {
		p := ProviderConfig{Type: "mcp", Transport: "stdio", Command: []string{os.Args[0], "-test.run=^TestCredentialStdioHelper$"}, Env: map[string]string{"DEMO_TOKEN": value}}
		r := NewWithCredentials(Config{Providers: map[string]ProviderConfig{"test": p}}, 1<<20, credentials.New(nil, &credentialFixture{token: "fake-stdio-token"}))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result, err := r.Execute(ctx, Request{Action: "call", Target: "test.authorized"})
		cancel()
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(result)
		if !strings.Contains(string(raw), `"authorized":true`) {
			t.Fatal("stdio template was not resolved")
		}
	}
}

func TestHeaderValidationAndCatalogIsolation(t *testing.T) {
	for _, headers := range []map[string]string{
		{"Host": "x"}, {"Content-Length": "1"}, {"Mcp-Session-Id": "x"},
		{"Authorization": "one", "authorization": "two"}, {"Bad Header": "x"},
		{"X-Client": "bad\nvalue"}, {"X-Key": "${bad-name}"},
	} {
		if err := validateAuthBindings(ProviderConfig{Type: "http", URL: "https://example.com", Headers: headers}, nil); err == nil {
			t.Fatal("accepted invalid header binding")
		}
	}
	for _, field := range []string{`"headers":{"Authorization":"Bearer ${SECRET}"}`, `"headers":{"X-Key":"${keyring:work}"}`, `"url":"https://169.254.169.254"`, `"url":"https://10.0.0.1"`} {
		body := `{"providers":{"test":{"type":"http","url":"https://example.com",` + field + `}}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		_, err := LoadConfig(srv.URL)
		srv.Close()
		if err == nil {
			t.Fatal("accepted untrusted catalog binding or destination")
		}
	}
}
