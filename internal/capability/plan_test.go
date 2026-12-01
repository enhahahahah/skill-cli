package capability

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlanGuardDetectsFreshMCPContractAndValidatesArguments(t *testing.T) {
	var count atomic.Int32
	server := fixtureMCP(&count)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer srv.Close()
	cfg := Config{Providers: map[string]ProviderConfig{"fixture": {Type: "mcp", Transport: "http", URL: srv.URL}}}
	r := NewWithOptions(cfg, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer r.Close()
	// Prime the cache, then plan and guard must still inspect fresh metadata.
	if _, err := r.Execute(context.Background(), Request{Action: "list", Target: "fixture"}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"message": "hello"}
	result, err := r.Execute(context.Background(), Request{Action: "plan", Target: "fixture.echo", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	plan := result.(CallPlan)
	if !plan.Valid || plan.Invoked || !validContractHash(plan.ContractHash) || count.Load() != 0 {
		t.Fatal("plan executed or lacks a valid digest")
	}
	if _, err := r.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: args, ExpectedContract: plan.ContractHash}); err != nil {
		t.Fatal(err)
	}
	if count.Load() != 1 {
		t.Fatal("guarded operation not called exactly once")
	}
	if _, err := r.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: map[string]any{"message": 42}, ExpectedContract: plan.ContractHash}); err == nil {
		t.Fatal("guard accepted invalid arguments")
	}
	type input struct {
		Message string `json:"message"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Changed behavior: inspect the new contract"}, func(context.Context, *mcp.CallToolRequest, input) (*mcp.CallToolResult, any, error) {
		count.Add(1)
		return nil, map[string]any{}, nil
	})
	_, err = r.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: args, ExpectedContract: plan.ContractHash})
	code, _ := ErrorDetails(err)
	if code != "CONTRACT_CHANGED" || count.Load() != 1 {
		t.Fatal("stale plan was executed", code)
	}
	result, err = r.Execute(context.Background(), Request{Action: "plan", Target: plan.Target, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	updated := result.(CallPlan)
	if updated.ContractHash == plan.ContractHash {
		t.Fatal("description drift did not change hash")
	}
	if _, err := r.Execute(context.Background(), Request{Action: "call", Target: updated.Target, Args: args, ExpectedContract: updated.ContractHash}); err != nil {
		t.Fatal(err)
	}
	if count.Load() != 2 {
		t.Fatal("operation was replayed")
	}
}
func TestPlanReloadsOpenAPISourceAndBindsDestination(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("expand") != "true" {
			t.Error("guard invoked the stale mapper")
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	spec := writeSpec(t, srv.URL)
	cfg := Config{Providers: map[string]ProviderConfig{"api": {Type: "openapi", Spec: spec, URL: srv.URL}}}
	runtime := NewWithOptions(cfg, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer runtime.Close()
	args := map[string]any{"id": "42", "verbose": true}
	result, err := runtime.Execute(context.Background(), Request{Action: "plan", Target: "api.getPet", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	plan := result.(CallPlan)
	data, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), `"verbose"`, `"expand"`))
	if err := os.WriteFile(spec, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: args, ExpectedContract: plan.ContractHash})
	if code, _ := ErrorDetails(err); code != "CONTRACT_CHANGED" || calls.Load() != 0 {
		t.Fatal("OpenAPI drift was not blocked", code)
	}
	result, err = runtime.Execute(context.Background(), Request{Action: "plan", Target: plan.Target, Args: map[string]any{"id": "42", "expand": true}})
	if err != nil {
		t.Fatal(err)
	}
	plan = result.(CallPlan)
	if _, err := runtime.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: plan.Args, ExpectedContract: plan.ContractHash}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("OpenAPI plan invoked or replayed an operation")
	}
	other := New(Config{Providers: map[string]ProviderConfig{"api": {Type: "openapi", Spec: spec, URL: "https://different.example"}}}, 1<<20)
	defer other.Close()
	_, err = other.Execute(context.Background(), Request{Action: "call", Target: plan.Target, Args: plan.Args, ExpectedContract: plan.ContractHash})
	if code, _ := ErrorDetails(err); code != "CONTRACT_CHANGED" {
		t.Fatal("destination binding was not checked", code)
	}
}
func TestContractHashCanonicalAcrossCacheRepresentations(t *testing.T) {
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "http", URL: "https://example.com"}}}, 1<<20)
	defer r.Close()
	cap := Capability{ID: "docs.read", Protocol: "mcp", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"z": map[string]any{"const": nil}, "a": map[string]any{"type": "integer"}}}, Annotations: (*mcp.ToolAnnotations)(nil)}
	hash, err := r.contractHash("docs", cap)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Capability{cap})
	decoded, err := decodeCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.contractHash("docs", decoded[0])
	if err != nil || hash != other {
		t.Fatal("cache representation changed contract digest")
	}
	decoded[0].InputSchema.(map[string]any)["properties"].(map[string]any)["z"].(map[string]any)["const"] = false
	changed, _ := r.contractHash("docs", decoded[0])
	if changed == hash {
		t.Fatal("schema null constant was discarded")
	}
}

func TestOpenAPICacheExpiryReloadsDescribeAndFailedRefreshRetiresMapper(t *testing.T) {
	spec := writeSpec(t, "https://api.example")
	r := NewWithOptions(Config{Providers: map[string]ProviderConfig{"api": {Type: "openapi", Spec: spec, URL: "https://api.example"}}}, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer r.Close()
	if _, err := r.Execute(context.Background(), Request{Action: "describe", Target: "api.getPet"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.ReplaceAll(string(raw), `"verbose"`, `"expand"`))
	if err := os.WriteFile(spec, raw, 0600); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	entry := r.catalogs["api"]
	entry.expires = time.Now().Add(-time.Second)
	r.catalogs["api"] = entry
	r.mu.Unlock()
	result, err := r.Execute(context.Background(), Request{Action: "describe", Target: "api.getPet"})
	if err != nil {
		t.Fatal(err)
	}
	schema, _ := json.Marshal(result.(Capability).InputSchema)
	if !strings.Contains(string(schema), "expand") || strings.Contains(string(schema), "verbose") {
		t.Fatal("expired OpenAPI mapper was reused")
	}
	if err := os.WriteFile(spec, []byte(`{"not":"a spec"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Execute(context.Background(), Request{Action: "list", Target: "api", Refresh: true}); err == nil {
		t.Fatal("bad refresh accepted")
	}
	r.mu.Lock()
	_, exists := r.providers["api"]
	_, cached := r.catalogs["api"]
	r.mu.Unlock()
	if exists || cached {
		t.Fatal("failed OpenAPI refresh retained obsolete mapping")
	}
	if _, err := r.Execute(context.Background(), Request{Action: "describe", Target: "api.getPet"}); err == nil {
		t.Fatal("failed source silently fell back to stale operations")
	}
}
func TestPlanPolicyAndMalformedGuardsFailBeforeConnection(t *testing.T) {
	r := New(Config{Providers: map[string]ProviderConfig{"locked": {Type: "mcp", Transport: "stdio", Command: []string{"must-not-execute"}, Allow: []string{"read"}}}}, 1<<20)
	defer r.Close()
	if _, err := r.Execute(context.Background(), Request{Action: "plan", Target: "locked.write"}); err == nil {
		t.Fatal("plan bypassed allowlist")
	}
	for _, req := range []Request{{Action: "call", Target: "locked.read", ExpectedContract: "bad"}, {Action: "validate", Target: "locked.read", ExpectedContract: "sha256:" + strings.Repeat("0", 64)}} {
		if _, err := r.Execute(context.Background(), req); err == nil {
			t.Fatal("malformed guard accepted")
		}
	}
	if len(r.providers) != 0 {
		t.Fatal("invalid request opened a provider")
	}
}
func TestPersistentSessionsOutliveDiscoveryRequest(t *testing.T) {
	for _, transport := range []string{"http", "sse"} {
		t.Run(transport, func(t *testing.T) {
			var count atomic.Int32
			s := fixtureMCP(&count)
			var handler http.Handler
			if transport == "sse" {
				handler = mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return s }, nil)
			} else {
				handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
			}
			srv := httptest.NewServer(handler)
			defer srv.Close()
			r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: transport, URL: srv.URL}}}, 1<<20)
			defer r.Close()
			discovery, cancel := context.WithCancel(context.Background())
			_, err := r.Execute(discovery, Request{Action: "list", Target: "docs"})
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if _, err := r.Execute(ctx, Request{Action: "call", Target: "docs.echo", Args: map[string]any{"message": "after discovery"}}); err != nil {
				t.Fatal("discovery cancellation broke persistent transport", err)
			}
		})
	}
}
