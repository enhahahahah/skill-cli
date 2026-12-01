package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/zalando/go-keyring"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type credentialFixture struct {
	mu    sync.Mutex
	token string
}

func (s *credentialFixture) Get(string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		return "", keyring.ErrNotFound
	}
	return s.token, nil
}
func (s *credentialFixture) Set(_ string, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = value
	return nil
}
func (s *credentialFixture) Delete(string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = ""
	return nil
}
func TestCredentialBindingsRotationAndFailureBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	var expected atomic.Value
	expected.Store("fake-token-one")
	targetCalls := atomic.Int32{}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+expected.Load().(string) || r.Header.Get("X-API-Key") != "api-fixture" {
			t.Error("credential binding missing or stale")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, target.URL, 302)
			return
		}
		_, _ = w.Write([]byte(`{"authorized":true}`))
	}))
	defer srv.Close()
	t.Setenv("SKILL_CLI_FIXTURE_API_KEY", "api-fixture")
	defs := map[string]credentials.Definition{"work": {Source: "keyring"}, "api-key": {Source: "env", Env: "SKILL_CLI_FIXTURE_API_KEY"}}
	cfg := Config{Credentials: defs, Providers: map[string]ProviderConfig{"api": {Type: "http", URL: srv.URL, BearerCredential: "work", HeaderCredentials: map[string]string{"X-API-Key": "api-key"}}}}
	store := &credentialFixture{token: "fake-token-one"}
	runtime := NewWithCredentials(cfg, 1<<20, credentials.New(defs, store))
	defer runtime.Close()
	request := Request{Action: "request", Target: "api", Method: "GET", Path: "/check"}
	if _, err := runtime.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	_ = store.Set("work", "fake-token-two")
	expected.Store("fake-token-two")
	if _, err := runtime.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	request.Path = "/redirect"
	if _, err := runtime.Execute(context.Background(), request); err == nil {
		t.Fatal("redirect accepted")
	}
	if targetCalls.Load() != 0 {
		t.Fatal("cross-origin credential forwarding")
	}
	_ = store.Delete("work")
	request.Path = "/check"
	before := calls.Load()
	_, err := runtime.Execute(context.Background(), request)
	code, _ := ErrorDetails(err)
	if code != "CREDENTIAL_NOT_FOUND" || calls.Load() != before {
		t.Fatal("missing credential reached upstream", code)
	}
}
func TestManagedMCPAuthenticationHTTPAndSSE(t *testing.T) {
	for _, transport := range []string{"http", "sse"} {
		t.Run(transport, func(t *testing.T) {
			var count atomic.Int32
			server := fixtureMCP(&count)
			var handler http.Handler
			if transport == "http" {
				handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			} else {
				handler = mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return server }, nil)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer mcp-fixture-token" {
					w.WriteHeader(401)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer srv.Close()
			defs := map[string]credentials.Definition{"work": {Source: "keyring"}}
			cfg := Config{Credentials: defs, Providers: map[string]ProviderConfig{"private": {Type: "mcp", Transport: transport, URL: srv.URL, BearerCredential: "work"}}}
			runtime := NewWithCredentials(cfg, 1<<20, credentials.New(defs, &credentialFixture{token: "mcp-fixture-token"}))
			defer runtime.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := runtime.Execute(ctx, Request{Action: "list", Target: "private"}); err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.Execute(ctx, Request{Action: "call", Target: "private.echo", Args: map[string]any{"message": "hello"}}); err != nil {
				t.Fatal(err)
			}
			if count.Load() != 1 {
				t.Fatal("call retried")
			}
		})
	}
}

func TestMCPHTTPAuthAndRateErrorsAreActionable(t *testing.T) {
	for status, expected := range map[int]string{401: "AUTH_FAILED", 403: "PERMISSION_DENIED", 429: "RATE_LIMITED"} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var message struct {
					Method string `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&message)
				// The SDK can probe server/discover before legacy initialize.
				// Count actual initialization, not the distinct metadata probe.
				if message.Method == "initialize" {
					calls.Add(1)
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte("body must not appear in credential diagnostics"))
			}))
			defer srv.Close()
			runtime := New(Config{Providers: map[string]ProviderConfig{"private": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20)
			defer runtime.Close()
			_, err := runtime.Execute(context.Background(), Request{Action: "list", Target: "private"})
			code, _ := ErrorDetails(err)
			if code != expected || calls.Load() != 1 {
				t.Fatal("HTTP status mapping or no-replay failed", code, calls.Load())
			}
			if strings.Contains(err.Error(), "body must not appear") {
				t.Fatal("upstream auth body leaked")
			}
		})
	}
}
func TestCredentialStdioHelper(t *testing.T) {
	if os.Getenv("SKILL_CLI_AUTH_STDIO_HELPER") != "1" {
		return
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "credential-helper", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "authorized"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return nil, map[string]any{"authorized": os.Getenv("DEMO_TOKEN") == "fake-stdio-token"}, nil
	})
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
func TestManagedStdioEnvironment(t *testing.T) {
	t.Setenv("SKILL_CLI_AUTH_STDIO_HELPER", "1")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]credentials.Definition{"work": {Source: "keyring"}}
	cfg := Config{Credentials: defs, Providers: map[string]ProviderConfig{"private": {Type: "mcp", Transport: "stdio", Command: []string{binary, "-test.run=^TestCredentialStdioHelper$"}, EnvCredentials: map[string]string{"DEMO_TOKEN": "work"}}}}
	runtime := NewWithCredentials(cfg, 1<<20, credentials.New(defs, &credentialFixture{token: "fake-stdio-token"}))
	defer runtime.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := runtime.Execute(ctx, Request{Action: "call", Target: "private.authorized"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), `"authorized":true`) || strings.Contains(string(raw), "fake-stdio-token") {
		t.Fatal("stdio credential binding failed or leaked")
	}
}
func TestConfigRejectsAmbiguousAndUnpinnedCredentials(t *testing.T) {
	defs := map[string]credentials.Definition{"work": {Source: "keyring"}}
	bad := []ProviderConfig{
		{Type: "http", URL: "https://example.com", BearerCredential: "missing"},
		{Type: "http", URL: "https://example.com", BearerCredential: "work", Headers: map[string]string{"Authorization": "Bearer ${TOKEN}"}},
		{Type: "openapi", Spec: "api.json", BearerCredential: "work"},
		{Type: "http", URL: "http://example.com", BearerCredential: "work"},
		{Type: "http", URL: "https://example.com", HeaderCredentials: map[string]string{"Host": "work"}},
		{Type: "http", URL: "https://example.com", BearerCredential: "work", Headers: map[string]string{"authorization": "${TOKEN}"}},
		{Type: "http", URL: "https://example.com", HeaderCredentials: map[string]string{"x-api-key": "work"}, Headers: map[string]string{"X-API-Key": "${TOKEN}"}},
		{Type: "http", URL: "https://example.com", EnvCredentials: map[string]string{"TOKEN": "work"}},
		{Type: "mcp", Transport: "stdio", Command: []string{"unused"}, Env: map[string]string{"TOKEN": "SOURCE"}, EnvCredentials: map[string]string{"TOKEN": "work"}},
	}
	for i, provider := range bad {
		path := filepath.Join(t.TempDir(), "config.json")
		data, _ := json.Marshal(Config{Credentials: defs, Providers: map[string]ProviderConfig{"api": provider}})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("bad config accepted: %d", i)
		}
	}
	// Secret literals and misspelled source fields are rejected by strict JSON decoding.
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, []byte(`{"credentials":{"work":{"source":"keyring","value":"secret"}},"providers":{}}`), 0600)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("plaintext secret field accepted")
	}
}

type brokenDiscovery struct{}

func (*brokenDiscovery) Discover(context.Context) ([]Capability, error) {
	return nil, NewFault("AUTH_FAILED", "never return fake-secret-sentinel", "Run auth status --check.", nil)
}
func (*brokenDiscovery) Invoke(context.Context, string, map[string]any) (any, error) {
	return nil, fmt.Errorf("unavailable")
}
func (*brokenDiscovery) Close() error { return nil }
func TestBestEffortSearchReportsCompleteness(t *testing.T) {
	runtime := New(Config{Providers: map[string]ProviderConfig{"a": {Type: "http"}, "b": {Type: "http"}}}, 1<<20)
	defer runtime.Close()
	runtime.providers["a"] = &catalogFixture{}
	runtime.providers["b"] = &brokenDiscovery{}
	if _, err := runtime.Execute(context.Background(), Request{Action: "search", Query: "search"}); err == nil {
		t.Fatal("default search swallowed failure")
	}
	result, err := runtime.Execute(context.Background(), Request{Action: "search", Query: "search", BestEffort: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(DiscoveryResult)
	if got.Complete || len(got.Failures) != 1 || got.Failures[0].Code != "AUTH_FAILED" || len(got.Items) != 2 {
		t.Fatal(got)
	}
	if strings.Contains(string(Encode(result, nil)), "fake-secret-sentinel") {
		t.Fatal("discovery warning leaked backend message")
	}
	runtime.providers["a"] = &brokenDiscovery{}
	result, err = runtime.Execute(context.Background(), Request{Action: "search", BestEffort: true})
	if err == nil || result.(DiscoveryResult).Complete {
		t.Fatal("all-failed discovery reported success")
	}
}
