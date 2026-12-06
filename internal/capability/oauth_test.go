package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/oauthclient"
	"github.com/zalando/go-keyring"
)

type oauthStore struct {
	mu    sync.Mutex
	items map[string]string
}

func (s *oauthStore) Get(k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[k]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}
func (s *oauthStore) Set(k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[k] = v
	return nil
}
func (s *oauthStore) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, k)
	return nil
}

func TestOAuthRuntimeIsNoninteractiveAndNeverReplaysRejectedCall(t *testing.T) {
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	for _, transport := range []string{"http", "sse"} {
		t.Run(transport, func(t *testing.T) { testOAuthTransport(t, transport) })
	}
}

func testOAuthTransport(t *testing.T, transport string) {
	var server *httptest.Server
	var httpCalls, toolAttempts, executions atomic.Int32
	var reject atomic.Bool
	ms := mcp.NewServer(&mcp.Implementation{Name: "protected-fixture", Version: "1"}, nil)
	mcp.AddTool(ms, &mcp.Tool{Name: "write", Description: "Synthetic mutation counter"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		executions.Add(1)
		return nil, map[string]any{"written": true}, nil
	})
	var handler http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return ms }, nil)
	if transport == "sse" {
		handler = mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return ms }, nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			var request struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(b, &request)
			if request.Method == "tools/call" {
				toolAttempts.Add(1)
			}
		}
		if reject.Load() || r.Header.Get("Authorization") != "Bearer synthetic-access" {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+server.URL+`/resource"`)
			w.WriteHeader(401)
			return
		}
		handler.ServeHTTP(w, r)
	})
	mux.HandleFunc("/resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": server.URL + "/mcp", "authorization_servers": []string{server.URL}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": server.URL, "authorization_endpoint": server.URL + "/authorize", "token_endpoint": server.URL + "/token", "code_challenge_methods_supported": []string{"S256"}, "response_types_supported": []string{"code"}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"synthetic-access","token_type":"Bearer","expires_in":3600}`))
	})
	server = httptest.NewServer(mux)
	defer server.Close()
	store := &oauthStore{items: map[string]string{}}
	p := ProviderConfig{Type: "mcp", Transport: transport, URL: server.URL + "/mcp", OAuth: &oauthclient.Config{ClientID: "pre-registered", RedirectURL: "http://127.0.0.1:7332/oauth/callback"}}
	config := Config{Providers: map[string]ProviderConfig{"protected": p}}
	r := NewWithCredentials(config, 1<<20, credentials.New(nil, store))
	defer r.Close()
	_, e := r.Execute(context.Background(), Request{Action: "list", Target: "protected"})
	if code, _ := ErrorDetails(e); code != "AUTH_REQUIRED" || httpCalls.Load() != 0 {
		t.Fatal("missing login sent a request", e, httpCalls.Load())
	}
	m, e := OAuthManager("protected", p, store)
	if e != nil {
		t.Fatal(e)
	}
	e = m.Login(context.Background(), p.OAuth.RedirectURL, func(_ context.Context, raw string) (*oauthclient.AuthorizationResult, error) {
		u, _ := url.Parse(raw)
		return &oauthclient.AuthorizationResult{Code: "test-code", State: u.Query().Get("state")}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.Execute(context.Background(), Request{Action: "call", Target: "protected.write"})
	if e != nil || executions.Load() != 1 {
		t.Fatal("authenticated call", e)
	}
	before := toolAttempts.Load()
	reject.Store(true)
	_, e = r.Execute(context.Background(), Request{Action: "call", Target: "protected.write"})
	if code, _ := ErrorDetails(e); code != "AUTH_FAILED" {
		t.Fatal("upstream rejection", e)
	}
	if toolAttempts.Load() != before+1 || executions.Load() != 1 {
		t.Fatal("rejected mutation was replayed")
	}
	if cacheEligible(p) {
		t.Fatal("OAuth catalogs must remain private/live")
	}
}

func TestOAuthConfigBindingsAndIdentity(t *testing.T) {
	for _, provider := range []string{
		`{"type":"http","url":"https://example.com","oauth":{}}`,
		`{"type":"mcp","transport":"http","url":"https://example.com/mcp","oauth":{},"headers":{"Authorization":"Bearer ${TOKEN}"}}`,
		`{"type":"mcp","transport":"stdio","command":["server"],"oauth":{}}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		_ = os.WriteFile(path, []byte(`{"providers":{"docs":`+provider+`}}`), 0600)
		if _, e := LoadConfig(path); e == nil {
			t.Fatal("accepted invalid OAuth binding")
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"https://example.com/mcp","oauth":{}}}}`), 0600)
	c, e := LoadConfig(path)
	if e != nil || c.Providers["docs"].OAuthProfile != path+"#docs" {
		t.Fatal("OAuth config identity", e)
	}
}
