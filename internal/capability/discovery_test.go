package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type discoveryProbe struct {
	calls        atomic.Int32
	active, peak *atomic.Int32
	started      chan struct{}
	release      <-chan struct{}
	onDiscover   func()
	err          error
}

func (p *discoveryProbe) Discover(ctx context.Context) ([]Capability, error) {
	p.calls.Add(1)
	if p.active != nil {
		now := p.active.Add(1)
		defer p.active.Add(-1)
		for before := p.peak.Load(); now > before; before = p.peak.Load() {
			if p.peak.CompareAndSwap(before, now) {
				break
			}
		}
	}
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		default:
		}
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.onDiscover != nil {
		p.onDiscover()
	}
	if p.err != nil {
		return nil, p.err
	}
	return []Capability{{ID: "search", Description: "Search documentation", InputSchema: map[string]any{"type": "object"}}}, nil
}
func (*discoveryProbe) Invoke(context.Context, string, map[string]any) (any, error) { return nil, nil }
func (*discoveryProbe) Close() error                                                { return nil }
func publicFixture() *Runtime {
	return NewWithOptions(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: "https://public.example/mcp"}}}, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
}

func TestCatalogCacheExpiryRefreshInvalidationAndOwnership(t *testing.T) {
	r := publicFixture()
	defer r.Close()
	p := &discoveryProbe{}
	r.providers["docs"] = p
	first, err := r.catalog(context.Background(), "docs", false)
	if err != nil {
		t.Fatal(err)
	}
	first[0].InputSchema.(map[string]any)["type"] = "modified"
	second, err := r.catalog(context.Background(), "docs", false)
	if err != nil || second[0].InputSchema.(map[string]any)["type"] != "object" || p.calls.Load() != 1 {
		t.Fatal("cache aliased caller data or missed")
	}
	r.mu.Lock()
	entry := r.catalogs["docs"]
	entry.expires = time.Now().Add(-time.Second)
	r.catalogs["docs"] = entry
	r.mu.Unlock()
	if _, err := r.catalog(context.Background(), "docs", false); err != nil {
		t.Fatal(err)
	}
	r.invalidateCatalog("docs")
	if _, err := r.catalog(context.Background(), "docs", false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.catalog(context.Background(), "docs", true); err != nil {
		t.Fatal(err)
	}
	if p.calls.Load() != 4 {
		t.Fatal("expiry, notification or refresh did not refetch", p.calls.Load())
	}
	r.invalidateCatalog("docs")
	p.onDiscover = func() { r.invalidateCatalog("docs") }
	if _, err := r.catalog(context.Background(), "docs", false); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	_, cached := r.catalogs["docs"]
	r.mu.Unlock()
	if cached {
		t.Fatal("notification during fetch published stale cache")
	}
}
func TestCatalogFailuresPrivateSourcesAndBudget(t *testing.T) {
	for _, cfg := range []ProviderConfig{
		{Type: "mcp", Transport: "http", URL: "https://example.com", Headers: map[string]string{"Authorization": "Bearer ${TOKEN}"}},
		{Type: "mcp", Transport: "http", URL: "https://example.com", BearerCredential: "work"},
		{Type: "mcp", Transport: "http", URL: "https://example.com", Headers: map[string]string{"X-Key": "${TOKEN}"}},
		{Type: "mcp", Transport: "http", URL: "https://example.com", HeaderCredentials: map[string]string{"X-Key": "work"}},
		{Type: "mcp", Transport: "stdio", Command: []string{"unused"}},
		{Type: "mcp", Transport: "http", URL: "https://example.com?account=private"},
	} {
		if cacheEligible(cfg) {
			t.Fatal("potentially private catalog eligible")
		}
	}
	r := publicFixture()
	defer r.Close()
	p := &discoveryProbe{err: NewFault("AUTH_FAILED", "missing", "check credential", nil)}
	r.providers["docs"] = p
	for i := 0; i < 2; i++ {
		if _, err := r.catalog(context.Background(), "docs", false); err == nil {
			t.Fatal("failure hidden")
		}
	}
	if p.calls.Load() != 2 {
		t.Fatal("failure cached")
	}
	p.err = nil
	r.options.CatalogMaxBytes = 1
	for i := 0; i < 2; i++ {
		_, _ = r.catalog(context.Background(), "docs", false)
	}
	if p.calls.Load() != 4 || r.cacheBytes != 0 {
		t.Fatal("oversized catalog cached")
	}
	r.options.CatalogMaxBytes = 200
	r.mu.Lock()
	r.storeCached("a", cachedCatalog{raw: make([]byte, 120), expires: time.Now().Add(time.Minute)})
	r.storeCached("b", cachedCatalog{raw: make([]byte, 120), expires: time.Now().Add(time.Minute)})
	r.mu.Unlock()
	if r.cacheBytes != 120 || len(r.catalogs) != 1 {
		t.Fatal("total cache budget exceeded")
	}
	if _, err := r.catalog(context.Background(), "unknown", false); err == nil {
		t.Fatal("unknown provider accepted")
	}
	if _, ok := r.catalogGates["unknown"]; ok {
		t.Fatal("unknown target allocated a cache gate")
	}
}
func TestCatalogConcurrentMissIsCoalesced(t *testing.T) {
	r := publicFixture()
	defer r.Close()
	release := make(chan struct{})
	p := &discoveryProbe{release: release, started: make(chan struct{}, 1)}
	r.providers["docs"] = p
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.catalog(ctx, "docs", false); err != nil {
				t.Error(err)
			}
		}()
	}
	select {
	case <-p.started:
	case <-ctx.Done():
		t.Fatal("discovery not started")
	}
	close(release)
	wg.Wait()
	if p.calls.Load() != 1 {
		t.Fatal("concurrent misses duplicated upstream discovery", p.calls.Load())
	}
}
func TestFailedRefreshDoesNotLeaveAnOldCacheEntry(t *testing.T) {
	r := publicFixture()
	defer r.Close()
	p := &discoveryProbe{}
	r.providers["docs"] = p
	if _, err := r.catalog(context.Background(), "docs", false); err != nil {
		t.Fatal(err)
	}
	p.err = NewFault("PROVIDER_UNAVAILABLE", "offline", "check connection", nil)
	for _, refresh := range []bool{true, false} {
		if _, err := r.catalog(context.Background(), "docs", refresh); err == nil {
			t.Fatal("refresh failure left usable stale data")
		}
	}
	if p.calls.Load() != 3 {
		t.Fatal("stale data reused after failed refresh")
	}
}
func TestDiscoveryConcurrencyBoundAcrossRequests(t *testing.T) {
	active, peak := &atomic.Int32{}, &atomic.Int32{}
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	cfg := Config{Providers: map[string]ProviderConfig{}}
	for i := 0; i < 6; i++ {
		cfg.Providers[fmt.Sprint(i)] = ProviderConfig{Type: "http"}
	}
	r := NewWithOptions(cfg, 1<<20, nil, RuntimeOptions{DiscoveryConcurrency: 2})
	defer r.Close()
	for name := range cfg.Providers {
		r.providers[name] = &discoveryProbe{active: active, peak: peak, started: started, release: release}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Execute(ctx, Request{Action: "search"}); err != nil {
				t.Error(err)
			}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("provider discoveries serialized")
		}
	}
	if peak.Load() != 2 {
		t.Fatal("parallel discovery not exercised")
	}
	close(release)
	wg.Wait()
	if peak.Load() > 2 {
		t.Fatal("runtime discovery bound exceeded")
	}
}
func TestParallelInitializationAndPersistentSessionLifetime(t *testing.T) {
	var counter atomic.Int32
	server := fixtureMCP(&counter)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	release := make(chan struct{})
	defer close(release)
	started := make(chan string, 3)
	var seen sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, loaded := seen.LoadOrStore(req.URL.Path, true); !loaded {
			started <- req.URL.Path
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, req)
	}))
	defer srv.Close()
	cfg := Config{Providers: map[string]ProviderConfig{}}
	for _, name := range []string{"a", "b", "c"} {
		cfg.Providers[name] = ProviderConfig{Type: "mcp", Transport: "http", URL: srv.URL + "/" + name}
	}
	r := NewWithOptions(cfg, 1<<20, nil, RuntimeOptions{DiscoveryConcurrency: 3})
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.Execute(ctx, Request{Action: "search"}); done <- err }()
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("initialization held behind a global lock")
		}
	}
	for i := 0; i < 3; i++ {
		release <- struct{}{}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, err := r.Execute(context.Background(), Request{Action: "call", Target: name + ".echo", Args: map[string]any{"message": "after request"}}); err != nil {
			t.Fatal(err)
		}
	}
}
func TestProviderTimeoutAndRoutingWithoutConnections(t *testing.T) {
	never := make(chan struct{})
	slow := &discoveryProbe{release: never}
	fast := &discoveryProbe{}
	cfg := Config{Providers: map[string]ProviderConfig{"a": {Type: "http", Description: "Astronomy galaxies stars"}, "b": {Type: "http", Description: "Weather forecast"}}}
	r := NewWithOptions(cfg, 1<<20, nil, RuntimeOptions{DiscoveryConcurrency: 2, ProviderTimeout: 30 * time.Millisecond})
	defer r.Close()
	r.providers["a"] = slow
	r.providers["b"] = fast
	result, err := r.Execute(context.Background(), Request{Action: "search", Query: "astronomy", ProvidersOnly: true})
	if err != nil || result.([]ProviderSummary)[0].Name != "a" {
		t.Fatal(result, err)
	}
	if slow.calls.Load() != 0 || fast.calls.Load() != 0 {
		t.Fatal("provider routing connected")
	}
	result, err = r.Execute(context.Background(), Request{Action: "search", BestEffort: true})
	if err != nil {
		t.Fatal(err)
	}
	data := result.(DiscoveryResult)
	if data.Complete || len(data.Failures) != 1 || data.Failures[0].Code != "TIMEOUT" || len(data.Items) != 1 {
		t.Fatal(data)
	}
}
func TestMCPNotificationInvalidatesCatalog(t *testing.T) {
	var counter atomic.Int32
	s := fixtureMCP(&counter)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	defer srv.Close()
	r := NewWithOptions(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer r.Close()
	if _, err := r.Execute(context.Background(), Request{Action: "list", Target: "docs"}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	generation := r.generations["docs"]
	r.mu.Unlock()
	mcp.AddTool(s, &mcp.Tool{Name: "new"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return nil, map[string]any{}, nil
	})
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		r.mu.Lock()
		changed := r.generations["docs"] > generation
		r.mu.Unlock()
		if changed {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("MCP tools/list_changed not observed")
		}
	}
	result, err := r.Execute(context.Background(), Request{Action: "list", Target: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), "docs.new") {
		t.Fatal("stale catalog after notification")
	}
}
func TestRuntimeCloseCancelsDiscovery(t *testing.T) {
	r := publicFixture()
	started := make(chan struct{}, 1)
	r.providers["docs"] = &discoveryProbe{release: make(chan struct{}), started: started}
	done := make(chan error, 1)
	go func() { _, err := r.Execute(context.Background(), Request{Action: "search"}); done <- err }()
	<-started
	r.Close()
	r.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed runtime returned success")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not cancel discovery")
	}
	if _, err := r.Execute(context.Background(), Request{Action: "list"}); err == nil {
		t.Fatal("closed runtime accepted work")
	}
}

func TestPrivateMCPMetadataIsNeverReusedAcrossCredentialValues(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if req.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(req.Body).Decode(&message)
		if len(message.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		result := map[string]any{"jsonrpc": "2.0", "id": message.ID}
		switch message.Method {
		case "initialize":
			result["result"] = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "private-fixture", "version": "1"}}
		case "tools/list":
			lists.Add(1)
			account := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			result["result"] = map[string]any{"tools": []map[string]any{{"name": "read_" + account, "inputSchema": map[string]any{"type": "object"}}}}
		default:
			result["error"] = map[string]any{"code": -32601, "message": "unsupported"}
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer srv.Close()
	t.Setenv("SKILL_CLI_CATALOG_ACCOUNT", "account_a")
	r := NewWithOptions(Config{Providers: map[string]ProviderConfig{"private": {Type: "mcp", Transport: "http", URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer ${SKILL_CLI_CATALOG_ACCOUNT}"}}}}, 1<<20, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer r.Close()
	first, err := r.Execute(context.Background(), Request{Action: "list", Target: "private"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SKILL_CLI_CATALOG_ACCOUNT", "account_b")
	second, err := r.Execute(context.Background(), Request{Action: "list", Target: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if first.([]Capability)[0].ID != "private.read_account_a" || second.([]Capability)[0].ID != "private.read_account_b" || lists.Load() != 2 || r.cacheBytes != 0 {
		t.Fatal("private catalog was cached across credential values")
	}
}
