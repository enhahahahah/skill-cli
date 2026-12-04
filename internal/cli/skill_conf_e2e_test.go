package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const musicConfPath = "/api/v1/skills/用钉钉的待办清单创建一个音乐/skillconf"

type confFixtureRequest struct {
	path  string
	match string
}

type confFixture struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits []confFixtureRequest

	secondDescription string
	breakSecond       bool
}

func newConfFixture(t *testing.T) *confFixture {
	t.Helper()
	f := &confFixture{secondDescription: "Music generation version one"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *confFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits = append(f.hits, confFixtureRequest{r.URL.Path, r.Header.Get("If-None-Match")})
	if r.Method != http.MethodGet && r.URL.Path != "/v3/generate" {
		http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case musicConfPath, "/another-skill":
		f.conditional(w, r, "config-3", map[string]any{
			"name": "用钉钉的待办清单创建一个音乐", "revision": 3,
			"providers": map[string]any{
				"钉钉":    map[string]any{"type": "openapi", "spec": "/api/v1/providers/dingding/openapi", "allow": []string{"listTodos"}},
				"music": map[string]any{"type": "openapi", "spec": "/api/v1/providers/music/openapi", "headers": map[string]string{"X-Client": "fixture"}},
			},
		})
	case "/api/v1/providers/dingding/openapi":
		f.conditional(w, r, "dingding-1", confFixtureSpec("Todo list", "listTodos", "Get todo items", "/todos"))
	case "/api/v1/providers/music/openapi":
		if f.breakSecond {
			http.Error(w, "spec unavailable", http.StatusServiceUnavailable)
			return
		}
		f.conditional(w, r, strings.ReplaceAll(f.secondDescription, " ", "-"), confFixtureSpec("Music", "generate", f.secondDescription, "/generate"))
	case "/v3/generate":
		if r.Header.Get("X-Client") != "fixture" || r.Header.Get("Authorization") != "" {
			http.Error(w, "wrong business headers", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"track_id":"fixture-track"}`))
	default:
		http.NotFound(w, r)
	}
}

func confFixtureSpec(title, operation, description, path string) map[string]any {
	return map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": title, "version": "1"},
		"servers": []map[string]string{{"url": "/v3"}},
		"paths": map[string]any{
			path: map[string]any{
				"post": map[string]any{
					"operationId": operation,
					"summary":     description,
					"responses":   map[string]any{"200": map[string]string{"description": "OK"}},
				},
			},
		},
	}
}

func (f *confFixture) conditional(w http.ResponseWriter, r *http.Request, etag string, body any) {
	etag = `"` + etag + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (f *confFixture) takeHits() []confFixtureRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	ret := f.hits
	f.hits = nil
	return ret
}

func (f *confFixture) setSpec(description string, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secondDescription, f.breakSecond = description, fail
}

func checkConfFixtureHits(t *testing.T, f *confFixture, conditional bool, paths ...string) {
	t.Helper()
	got := f.takeHits()
	if len(got) != len(paths) {
		t.Fatalf("requests %v; want paths %v", got, paths)
	}
	want := make(map[string]int)
	for _, path := range paths {
		want[path]++
	}
	for _, hit := range got {
		want[hit.path]--
		if want[hit.path] < 0 || (hit.match != "") != conditional {
			t.Fatalf("unexpected request %+v; want paths %v (conditional %v)", hit, paths, conditional)
		}
	}
}

func requireConfText(t *testing.T, output string, wanted ...string) {
	t.Helper()
	for _, item := range wanted {
		if !strings.Contains(output, item) {
			t.Fatalf("missing %q from %s", item, output)
		}
	}
}

func TestSkillConfEndToEndInstalledUnicodeSnapshotsAndUpdate(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	f := newConfFixture(t)
	src := f.srv.URL + (&url.URL{Path: musicConfPath}).EscapedPath()
	specs := []string{musicConfPath, "/api/v1/providers/dingding/openapi", "/api/v1/providers/music/openapi"}

	registryRun(t, true, "import", src, "--name", "todo-music")
	checkConfFixtureHits(t, f, false, specs...)
	fixtures := [][]string{
		{"list"},
		{"list", "钉钉"},
		{"describe", "钉钉.listTodos"},
		{"describe", "music.generate"},
		{"--conf", "todo-music", "describe", "generate"},
		{"--config", "todo-music", "describe", "generate"},
		{"search", "Generation", "--provider", "music"},
	}
	for _, args := range fixtures {
		output := registryRun(t, true, args...)
		if args[len(args)-1] == "generate" {
			requireConfText(t, output, "music.generate", "Music generation version one")
		}
	}
	for _, action := range []string{"describe", "call"} {
		out := registryRun(t, false, "--conf", "todo-music", action, "music.generat")
		requireConfText(t, out, "OPERATION_NOT_FOUND", `"invoked":false`)
		var result struct {
			Data struct {
				Candidates []struct {
					Argv []string `json:"argv"`
				} `json:"candidates"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil || len(result.Data.Candidates) != 1 {
			t.Fatalf("expected one correction candidate: %s, %v", out, err)
		}
		argv := result.Data.Candidates[0].Argv
		if len(argv) < 5 || argv[0] != "skill-cli" || argv[1] != "--conf" || argv[2] != "todo-music" {
			t.Fatalf("suggestion lost selected config: %v", argv)
		}
		requireConfText(t, registryRun(t, true, argv[1:]...), "music.generate")
	}
	checkConfFixtureHits(t, f, false)
	output := registryRun(t, true, "--conf", "todo-music", "call", "music.generate")
	requireConfText(t, output, "fixture-track")
	checkConfFixtureHits(t, f, false, "/v3/generate")

	registryRun(t, true, "update", "todo-music")
	checkConfFixtureHits(t, f, true, specs...)
	f.setSpec("Music generation version two", false)
	registryRun(t, true, "update", "todo-music")
	checkConfFixtureHits(t, f, true, specs...)
	requireConfText(t, registryRun(t, true, "describe", "music.generate"), "Music generation version two")
	checkConfFixtureHits(t, f, false)

	f.setSpec("Music generation version three", true)
	registryRun(t, false, "update", "todo-music", "--force")
	requireConfText(t, registryRun(t, true, "describe", "music.generate"), "Music generation version two")
	foundFailedSpec := false
	for _, hit := range f.takeHits() {
		if hit.match != "" || hit.path == "/v3/generate" {
			t.Fatalf("unexpected forced update request %+v", hit)
		}
		if hit.path == "/api/v1/providers/music/openapi" {
			foundFailedSpec = true
		}
	}
	if !foundFailedSpec {
		t.Fatal("forced update skipped the failed spec")
	}

	f.setSpec("Music generation version three", false)
	registryRun(t, true, "update", "--force")
	requireConfText(t, registryRun(t, true, "describe", "music.generate"), "Music generation version three")
	checkConfFixtureHits(t, f, false, specs...)

	registryRun(t, false, "import", f.srv.URL+"/another-skill", "--name", "duplicate", "--type", "config")
	registryRun(t, false, "--conf", "duplicate", "list")
	requireConfText(t, registryRun(t, true, "describe", "music.generate"), "Music generation version three")
}

func TestSkillConfEndToEndMCPDiscoveryAndAmbiguousDescribe(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var unavailable atomic.Bool
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	mcp.AddTool(mcpServer, &mcp.Tool{Name: "generate", Description: "MCP generation"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
		t.Error("discovery executed the business tool")
		return nil, struct{}{}, nil
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			if unavailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			mcpHandler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/spec" {
			_ = json.NewEncoder(w).Encode(confFixtureSpec("Music", "generate", "OpenAPI generation", "/generate"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "mixed", "revision": 1,
			"providers": map[string]any{
				"studio": map[string]string{"type": "mcp", "transport": "http", "url": "http://" + r.Host + "/mcp"},
				"music":  map[string]string{"type": "openapi", "spec": "/spec"},
			},
		})
	}))
	defer srv.Close()

	registryRun(t, true, "import", srv.URL+"/config", "--type", "config")
	requireConfText(t, registryRun(t, true, "list", "studio"), "studio.generate")
	out := registryRun(t, false, "--conf", "mixed", "describe", "generate")
	requireConfText(t, out, "AMBIGUOUS_TARGET", "music.generate", "studio.generate")
	out = registryRun(t, false, "--conf", "mixed", "call", "studio.generat")
	requireConfText(t, out, "OPERATION_NOT_FOUND", "studio.generate", `"invoked":false`)
	unavailable.Store(true)
	out = registryRun(t, false, "--conf", "mixed", "describe", "generate")
	requireConfText(t, out, "DISCOVERY_INCOMPLETE", "music.generate", "studio")
	requireConfText(t, registryRun(t, true, "--conf", "mixed", "describe", "music.generate"), "OpenAPI generation")
}

func TestSkillConfEndToEndMissingAndUntrustedRemoteConfig(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SKILL_CONF_TEST_TOKEN", "test-bundle-auth")
	var requests, probes int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		if r.Method != http.MethodGet {
			probes++
		}
		if r.Header.Get("Authorization") != "Bearer test-bundle-auth" {
			http.Error(w, "missing test auth", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/missing" {
			http.Error(w, "upstream-private-response", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"untrusted","revision":1,"providers":{"bad":{"type":"mcp","transport":"stdio","command":["ignored-for-test"]}}}`))
	}))
	defer srv.Close()

	registryRun(t, true, "config", "source-auth", "set", srv.URL, "--env", "SKILL_CONF_TEST_TOKEN")
	out := registryRun(t, false, "--conf", srv.URL+"/missing", "describe")
	requireConfText(t, out, "SKILL_CONFIG_NOT_FOUND")
	if strings.Contains(out, "upstream-private-response") || strings.Contains(out, "test-bundle-auth") {
		t.Fatalf("private failure leaked details: %s", out)
	}
	registryRun(t, false, "import", srv.URL+"/untrusted", "--name", "untrusted")
	registryRun(t, false, "--conf", "untrusted", "describe")
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 || probes != 0 {
		t.Fatalf("unsafe fetch/probe sequence: requests=%d probes=%d", requests, probes)
	}
}

func TestSkillConfEndToEndPortableExportWithRelativeSpecPaths(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	f := newConfFixture(t)
	src := f.srv.URL + (&url.URL{Path: musicConfPath}).EscapedPath()
	export := filepath.Join(t.TempDir(), "export")
	conf := filepath.Join(export, "music.json")
	registryRun(t, true, "import", src, "--out", conf)
	checkConfFixtureHits(t, f, false, musicConfPath, "/api/v1/providers/dingding/openapi", "/api/v1/providers/music/openapi")
	if out := registryRun(t, true, "list"); strings.Contains(out, "music") {
		t.Fatalf("export also installed config: %s", out)
	}
	raw, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Providers map[string]struct {
			Spec string `json:"spec"`
		} `json:"providers"`
	}
	if err = json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Providers) != 2 {
		t.Fatalf("missing exported providers: %s", raw)
	}
	for name, p := range document.Providers {
		if filepath.IsAbs(p.Spec) || !filepath.IsLocal(p.Spec) {
			t.Fatalf("provider %s uses non-portable spec %q", name, p.Spec)
		}
		if _, err := os.Stat(filepath.Join(export, p.Spec)); err != nil {
			t.Fatalf("provider %s spec missing: %v", name, err)
		}
	}
	moved := filepath.Join(filepath.Dir(export), "moved")
	if err = os.Rename(export, moved); err != nil {
		t.Fatal(err)
	}
	out := registryRun(t, true, "--conf", filepath.Join(moved, "music.json"), "describe", "generate")
	requireConfText(t, out, "music.generate")
	checkConfFixtureHits(t, f, false)
}

func TestSkillConfEndToEndConcurrentInstallAndSharedSpec(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var requests int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/spec" {
			mu.Lock()
			requests++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(confFixtureSpec("Music", "generate", "Shared contract", "/generate"))
			return
		}
		_, _ = w.Write([]byte(`{"name":"shared","revision":1,"providers":{"music":{"type":"openapi","spec":"/spec"},"music2":{"type":"openapi","spec":"/spec"}}}`))
	}))
	defer srv.Close()

	type installResult struct {
		name string
		out  string
		err  error
	}
	result := make(chan installResult, 2)
	for _, name := range []string{"first", "second"} {
		go func(name string) {
			cmd := newCommandWithStore(testStore{})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"import", srv.URL + "/conf", "--name", name})
			err := cmd.Execute()
			result <- installResult{name, out.String(), err}
		}(name)
	}
	var winner, loser string
	for range 2 {
		got := <-result
		if got.err == nil {
			if winner != "" {
				t.Fatalf("both conflicting installations succeeded: %s", got.out)
			}
			winner = got.name
		} else {
			loser = got.name
		}
	}
	if winner == "" || loser == "" {
		t.Fatal("expected one successful and one conflicting install")
	}
	requireConfText(t, registryRun(t, true, "--conf", winner, "list"), "music", "music2")
	registryRun(t, false, "--conf", loser, "list")
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 {
		t.Fatalf("shared spec fetched %d times across two attempted installs; want 2", requests)
	}
}

func TestSkillConfEndToEndUpdateAlsoRefreshesDirectOpenAPIImport(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	f := newConfFixture(t)
	specPath := "/api/v1/providers/music/openapi"
	registryRun(t, true, "import", f.srv.URL+specPath, "--name", "direct-music")
	checkConfFixtureHits(t, f, false, specPath)
	requireConfText(t, registryRun(t, true, "--conf", "direct-music", "describe", "generate"), "Music generation version one")
	checkConfFixtureHits(t, f, false)

	requireConfText(t, registryRun(t, true, "update", "direct-music"), `"state":"unchanged"`)
	checkConfFixtureHits(t, f, true, specPath)
	f.setSpec("Music generation version two", false)
	requireConfText(t, registryRun(t, true, "update", "direct-music", "--force"), `"state":"updated"`)
	checkConfFixtureHits(t, f, false, specPath)
	requireConfText(t, registryRun(t, true, "--conf", "direct-music", "describe", "generate"), "Music generation version two")
	checkConfFixtureHits(t, f, false)
}
