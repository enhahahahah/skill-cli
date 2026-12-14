package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wolvever/skill-cli/internal/capability"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func registryRun(t *testing.T, ok bool, args ...string) string {
	t.Helper()
	cmd := newCommandWithStore(testStore{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	if (err == nil) != ok {
		t.Fatalf("%v: %v %s", args, err, out.String())
	}
	return out.String()
}
func TestRegistryImportOfflineAndIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"Image","version":"1"},"servers":[{"url":"https://api.example.com"}],"paths":{"/generate":{"post":{"operationId":"generate","summary":"Generate an image","requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"object","required":["prompt"],"properties":{"prompt":{"type":"string"}}}}}},"responses":{"200":{"description":"ok"}}}}}}`))
	}))
	output := registryRun(t, true, "import", srv.URL+"/spec")
	if !strings.Contains(output, `"provider":"image"`) || strings.Contains(output, `"operations":[`) {
		t.Fatal(output)
	}
	if reads.Load() != 1 {
		t.Fatal("source downloaded more than once", reads.Load())
	}
	srv.Close()
	registryRun(t, true, "list", "image")
	if out := registryRun(t, true, "describe", "image.generate"); !strings.Contains(out, `"inputSchema"`) || !strings.Contains(out, "prompt") {
		t.Fatal(out)
	}
	registryRun(t, true, "describe", "image")
	if out := registryRun(t, true, "search", "generate image"); !strings.Contains(out, "image.generate") {
		t.Fatal(out)
	}
	if out := registryRun(t, false, "describe", "imag.generate"); !strings.Contains(out, `"target":"image"`) {
		t.Fatal(out)
	}
	if out := registryRun(t, false, "describe", "image.generat"); !strings.Contains(out, "image.generate") {
		t.Fatal(out)
	}
	empty := filepath.Join(home, "empty.json")
	os.WriteFile(empty, []byte(`{"providers":{}}`), 0600)
	if out := registryRun(t, true, "--config", empty, "list"); strings.Contains(out, "image") {
		t.Fatal("explicit config leaked registry", out)
	}
	registryRun(t, false, "config", "use", empty)
	registryRun(t, true, "config", "profiles", "create", "other")
	if out := registryRun(t, true, "--profile", "other", "list"); strings.Contains(out, "image") {
		t.Fatal("profile catalog leaked", out)
	}
}
func TestRegistryExportConflictAndAllowlist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	spec := `{"openapi":"3.0.3","info":{"title":"Image","version":"1"},"servers":[{"url":"https://api.example.com"}],"paths":{"/public":{"get":{"operationId":"public","summary":"Public","responses":{"200":{"description":"ok"}}}},"/private":{"get":{"operationId":"private","summary":"Private","responses":{"200":{"description":"ok"}}}}}}`
	source := filepath.Join(home, "a.json")
	other := filepath.Join(home, "b.json")
	os.WriteFile(source, []byte(spec), 0600)
	os.WriteFile(other, []byte(spec), 0600)
	exported := filepath.Join(home, "export.json")
	registryRun(t, true, "import", source, "--out", exported)
	if out := registryRun(t, true, "list"); strings.Contains(out, "image") {
		t.Fatal("export registered provider", out)
	}
	registryRun(t, true, "import", source)
	registryRun(t, false, "import", other)
	dir := filepath.Join(home, "profiles", "default", "providers")
	recordPath := filepath.Join(dir, "image.json")
	raw, _ := os.ReadFile(recordPath)
	var rec installedProvider
	json.Unmarshal(raw, &rec)
	p := rec.Config.Providers["image"]
	p.Allow = []string{"public"}
	rec.Config.Providers["image"] = p
	raw, _ = json.Marshal(rec)
	os.WriteFile(recordPath, raw, 0600)
	if out := registryRun(t, true, "list", "image"); strings.Contains(out, "private") {
		t.Fatal("allowlist bypass", out)
	}
	if out := registryRun(t, false, "describe", "image.privat"); strings.Contains(out, `"target":"image.private"`) {
		t.Fatal("denied tool suggested", out)
	}
	registryRun(t, false, "describe", "image.private")
	// A bad replacement does not change the previous installed record.
	before, _ := os.ReadFile(recordPath)
	os.WriteFile(source, []byte(`{"openapi":"3.0.3"}`), 0600)
	registryRun(t, false, "import", source, "--replace")
	after, _ := os.ReadFile(recordPath)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replacement changed installation")
	}
}
func TestRegistryMissingConfigNeverFetchesProviderSource(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.Error(w, "unexpected", 500) }))
	defer srv.Close()
	t.Setenv("SKILL_CLI_PROVIDER_SOURCE", srv.URL)
	registryRun(t, false, "describe", "missing.tool")
	if requests.Load() != 0 {
		t.Fatal("automatic provider fetch survived")
	}
}
func TestRegistryReadRejectsMalformedRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	dir := filepath.Join(home, "profiles", "default", "providers")
	os.MkdirAll(dir, 0700)
	rec := installedProvider{SchemaVersion: 1, Name: "image", Config: capability.Config{Providers: map[string]capability.ProviderConfig{"image": {Type: "http", URL: "https://example.com"}}}}
	b, _ := json.Marshal(rec)
	b = append(b, []byte(` {"extra":true}`)...)
	os.WriteFile(filepath.Join(dir, "image.json"), b, 0600)
	registryRun(t, false, "list")
}

func TestRegistryMCPInferenceAndOfflineCatalog(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var invocations atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "Document Service", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "search", Description: "Search documentation"}, func(ctx context.Context, req *mcp.CallToolRequest, in struct {
		Query string `json:"query"`
	}) (*mcp.CallToolResult, any, error) {
		invocations.Add(1)
		return &mcp.CallToolResult{}, nil, nil
	})
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	out := registryRun(t, true, "import", httpServer.URL+"/mcp")
	if !strings.Contains(out, `"provider":"document-service"`) {
		t.Fatal(out)
	}
	if invocations.Load() != 0 {
		t.Fatal("import invoked business operation")
	}
	httpServer.Close()
	registryRun(t, true, "list", "document-service")
	registryRun(t, true, "describe", "document-service.search")
	registryRun(t, true, "search", "documentation")
	if invocations.Load() != 0 {
		t.Fatal("offline metadata invoked operation")
	}
}
func TestRegistryAuthFailuresDoNotProbeMCP(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
		}
		w.WriteHeader(401)
	}))
	defer server.Close()
	registryRun(t, false, "import", server.URL+"/openapi.json")
	if posts.Load() != 0 {
		t.Fatal("auth failure triggered protocol fallback")
	}
	registryRun(t, true, "list")
}
func TestRegistryConcurrentCollisionAndReplacementBindings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	spec := `{"openapi":"3.0.3","info":{"title":"Same","version":"1"},"servers":[{"url":"https://default.example.com"}],"paths":{"/old":{"get":{"operationId":"old","responses":{"200":{"description":"ok"}}}}}}`
	a := filepath.Join(home, "a.json")
	b := filepath.Join(home, "b.json")
	os.WriteFile(a, []byte(spec), 0600)
	os.WriteFile(b, []byte(spec), 0600)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, source := range []string{a, b} {
		wg.Add(1)
		go func(source string) {
			defer wg.Done()
			cmd := newCommandWithStore(testStore{})
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs([]string{"import", source})
			results <- cmd.Execute()
		}(source)
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatal("concurrent conflicting names both published", success)
	}
	recordPath := filepath.Join(home, "profiles", "default", "providers", "same.json")
	raw, _ := os.ReadFile(recordPath)
	var rec installedProvider
	json.Unmarshal(raw, &rec)
	p := rec.Config.Providers["same"]
	p.URL = "https://staging.example.com"
	p.Headers = map[string]string{"X-Workspace": "test"}
	p.Allow = []string{"old", "new"}
	rec.Config.Providers["same"] = p
	raw, _ = json.Marshal(rec)
	os.WriteFile(recordPath, raw, 0600)
	newSpec := strings.ReplaceAll(spec, `"old"`, `"new"`)
	os.WriteFile(rec.Source, []byte(newSpec), 0600)
	registryRun(t, true, "import", rec.Source, "--replace")
	raw, _ = os.ReadFile(recordPath)
	json.Unmarshal(raw, &rec)
	p = rec.Config.Providers["same"]
	if p.URL != "https://staging.example.com" || p.Headers["X-Workspace"] != "test" || len(p.Allow) != 2 {
		t.Fatal("replacement discarded local bindings", p)
	}
	registryRun(t, true, "describe", "same.new")
	registryRun(t, false, "describe", "same.old")
}

func TestRegistryReplaceURLAndAmbiguousAlias(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	source := filepath.Join(home, "api.json")
	spec := `{"openapi":"3.0.3","info":{"title":"Image","version":"1"},"servers":[{"url":"https://default.example.com"}],"paths":{"/list":{"get":{"operationId":"list","responses":{"200":{"description":"ok"}}}}}}`
	os.WriteFile(source, []byte(spec), 0600)
	registryRun(t, true, "import", source, "--url", "https://first.example.com")
	readURL := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(home, "profiles", "default", "providers", "image.json"))
		if err != nil {
			t.Fatal(err)
		}
		var rec installedProvider
		json.Unmarshal(b, &rec)
		return rec.Config.Providers["image"].URL
	}
	if readURL() != "https://first.example.com" {
		t.Fatal(readURL())
	}
	registryRun(t, true, "import", source, "--replace", "--url", "https://second.example.com")
	if readURL() != "https://second.example.com" {
		t.Fatal("explicit URL update lost", readURL())
	}
	registryRun(t, true, "import", source, "--replace", "--clear-url")
	if readURL() != "" {
		t.Fatal("URL override not cleared", readURL())
	}
	registryRun(t, true, "import", source, "--name", "alias")
	registryRun(t, false, "import", source)
	registryRun(t, true, "import", source, "--name", "image")
}

func TestRegistryPrivateReferenceRestoresSourceAuth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	t.Setenv("PRIVATE_REGISTRY_SOURCE", "synthetic-private-registry-secret")
	var authorized atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Source-Key") != "synthetic-private-registry-secret" {
			w.WriteHeader(401)
			return
		}
		authorized.Add(1)
		w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"Private","version":"1"},"servers":[{"url":"https://example.com"}],"paths":{"/list":{"get":{"operationId":"list","responses":{"200":{"description":"ok"}}}}}}`))
	}))
	defer server.Close()
	registryRun(t, true, "config", "source-auth", "set", server.URL, "--env", "PRIVATE_REGISTRY_SOURCE", "--header", "X-Source-Key")
	registryRun(t, true, "import", server.URL+"/spec", "--reference")
	count := authorized.Load()
	registryRun(t, true, "describe", "private.list")
	if authorized.Load() <= count {
		t.Fatal("reference did not authenticate reloaded provider")
	}
	raw, _ := os.ReadFile(filepath.Join(home, "profiles", "default", "providers", "private.json"))
	if bytes.Contains(raw, []byte("synthetic-private-registry-secret")) {
		t.Fatal("resolved source credential persisted")
	}
}
func TestRegistryBestEffortReportsPrivateDiscoveryFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	endpoint := server.URL
	server.Close()
	dir := filepath.Join(home, "profiles", "default", "providers")
	os.MkdirAll(dir, 0700)
	good := installedProvider{SchemaVersion: 1, Name: "good", Source: "local", Config: capability.Config{Providers: map[string]capability.ProviderConfig{"good": {Type: "http", URL: "https://example.com"}}}, Capabilities: []capability.Capability{{ID: "find", Description: "Find public documents", Protocol: "http"}}}
	bad := installedProvider{SchemaVersion: 1, Name: "bad", Source: endpoint, Config: capability.Config{Providers: map[string]capability.ProviderConfig{"bad": {Type: "mcp", Transport: "http", URL: endpoint, Headers: map[string]string{"X-Private": "private"}}}}}
	for _, rec := range []installedProvider{good, bad} {
		b, _ := json.Marshal(rec)
		os.WriteFile(filepath.Join(dir, rec.Name+".json"), b, 0600)
	}
	out := registryRun(t, true, "search", "documents", "--best-effort")
	if !strings.Contains(out, `"complete":false`) || !strings.Contains(out, `"provider":"bad"`) || !strings.Contains(out, "good.find") {
		t.Fatal(out)
	}
}

func TestRegistrySearchReadOnlyRequiresLocalClassification(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	provider := capability.ProviderConfig{
		Type: "openapi", URL: "https://example.com", Spec: "recorded.json",
		Allow: []string{"createPolicy", "getPolicy"}, ReadOnly: []string{"getPolicy", "removedPolicy"},
	}
	rec := installedProvider{
		SchemaVersion: 1, Name: "policy", Source: "local",
		OpenAPIRouteVersion: openAPIRouteCatalogVersion,
		Config:              capability.Config{Providers: map[string]capability.ProviderConfig{"policy": provider}},
		Capabilities: []capability.Capability{
			{ID: "createPolicy", Description: "Show and create policy", Protocol: "openapi"},
			{ID: "getPolicy", Description: "Get policy", Protocol: "openapi"},
			{ID: "removedPolicy", Description: "Read policy", Protocol: "openapi"},
		},
	}
	dir := filepath.Join(home, "profiles", "default", "providers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	output := registryRun(t, true, "search", "policy", "--read-only", "--limit", "1")
	if !strings.Contains(output, "policy.getPolicy") || strings.Contains(output, "policy.createPolicy") || strings.Contains(output, "policy.removedPolicy") {
		t.Fatal(output)
	}
	registryRun(t, false, "search", "policy", "--read-only", "--providers")
	output = registryRun(t, false, "--catalog", "https://example.com/catalog", "search", "policy", "--read-only")
	if !strings.Contains(output, "requires trusted local configuration") {
		t.Fatal(output)
	}
}
