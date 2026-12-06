package catalog_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
)

const skillBody = `{"schema_version":1,"visibility_id":"view-a","id":"demo","revision":"7","name":"Demo","description":"Demo tools","operations":[{"id":"add","description":"Add numbers","inputSchema":{"type":"object","properties":{"a":{"type":"number"},"b":{"type":"number"}},"required":["a","b"],"additionalProperties":false}}]}`

func newClient(t *testing.T, base, token, dir string, max int64) *catalog.Client {
	t.Helper()
	c, e := catalog.New(catalog.Options{BaseURL: base, Token: token, CacheDir: dir, MaxBytes: max})
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func TestLazySearchAndPersistentConditionalConfiguration(t *testing.T) {
	var searches, gets, notModified atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-a" {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/skills":
			searches.Add(1)
			if r.URL.Query().Get("q") != "add" || r.URL.Query().Get("limit") != "5" {
				t.Error("query not forwarded")
			}
			w.Write([]byte(`{"schema_version":1,"visibility_id":"view-a","items":[{"id":"demo","name":"Demo","description":"tools","revision":"7"}],"next_cursor":"page-two"}`))
		case "/api/v1/skills/demo":
			gets.Add(1)
			w.Header().Set("ETag", `"demo-r7"`)
			w.Header().Set("X-Skill-Visibility-ID", "view-a")
			if r.Header.Get("If-None-Match") == `"demo-r7"` {
				notModified.Add(1)
				w.WriteHeader(304)
				return
			}
			w.Write([]byte(skillBody))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := newClient(t, srv.URL+"/api/v1/skills", "synthetic-a", dir, 0)
	found, e := c.Search(context.Background(), "add", 5, "")
	if e != nil || len(found.Items) != 1 {
		t.Fatal(found, e)
	}
	if gets.Load() != 0 || searches.Load() != 1 {
		t.Fatal("search eagerly downloaded config")
	}
	if found.NextCursor == nil || *found.NextCursor != "page-two" {
		t.Fatal("pagination lost")
	}
	s, e := c.Get(context.Background(), "demo")
	if e != nil || s.Revision != "7" || len(s.Operations) != 1 {
		t.Fatal(s, e)
	}
	c = newClient(t, srv.URL+"/api/v1/skills", "synthetic-a", dir, 0)
	s, e = c.Get(context.Background(), "demo")
	if e != nil || s.Revision != "7" || notModified.Load() != 1 {
		t.Fatal("cross-client cache/revalidation failed", s, e)
	}
}

func TestAuthPartitionRevocationAndVisibilityChange(t *testing.T) {
	var revoked, mismatch atomic.Bool
	var wrongAccountETag atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if revoked.Load() {
			w.WriteHeader(404)
			w.Write([]byte(`{"ok":false,"code":"SKILL_NOT_AVAILABLE","error":"unavailable"}`))
			return
		}
		if r.Header.Get("Authorization") == "Bearer other" && r.Header.Get("If-None-Match") != "" {
			wrongAccountETag.Store(true)
		}
		w.Header().Set("ETag", `"r7"`)
		w.Header().Set("X-Skill-Visibility-ID", "view-a")
		if r.Header.Get("If-None-Match") != "" {
			if mismatch.Load() {
				w.Header().Set("X-Skill-Visibility-ID", "view-b")
			}
			w.WriteHeader(304)
			return
		}
		w.Write([]byte(skillBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := newClient(t, srv.URL+"/api/v1/skills", "one", dir, 0)
	if _, e := c.Get(context.Background(), "demo"); e != nil {
		t.Fatal(e)
	}
	other := newClient(t, srv.URL+"/api/v1/skills", "other", dir, 0)
	if _, e := other.Get(context.Background(), "demo"); e != nil {
		t.Fatal(e)
	}
	if wrongAccountETag.Load() {
		t.Fatal("account cache crossed auth contexts")
	}
	mismatch.Store(true)
	if _, e := c.Get(context.Background(), "demo"); e == nil {
		t.Fatal("cross-visibility 304 accepted")
	}
	revoked.Store(true)
	if _, e := c.Get(context.Background(), "demo"); e == nil {
		t.Fatal("revocation fell back to cache")
	}
}

func TestCorruptDiskCacheDoesNotBecomeAuthority(t *testing.T) {
	var conditional atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
		}
		w.Header().Set("ETag", `"r7"`)
		w.Header().Set("X-Skill-Visibility-ID", "view-a")
		w.Write([]byte(skillBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := newClient(t, srv.URL+"/api/v1/skills", "one", dir, 0)
	if _, e := c.Get(context.Background(), "demo"); e != nil {
		t.Fatal(e)
	}
	files := 0
	filepath.Walk(dir, func(p string, i os.FileInfo, e error) error {
		if e == nil && !i.IsDir() && strings.HasSuffix(p, ".json") {
			files++
			os.WriteFile(p, []byte(`{"partial":`), 0600)
		}
		return nil
	})
	if files == 0 {
		t.Fatal("expected persistent config files")
	}
	c = newClient(t, srv.URL+"/api/v1/skills", "one", dir, 0)
	s, e := c.Get(context.Background(), "demo")
	if e != nil || s.Revision != "7" {
		t.Fatal(s, e)
	}
	if conditional.Load() != 0 {
		t.Fatal("corrupt config reused conditional authority")
	}
}

func TestInvokePayloadAndRevisionFailureNeverRetries(t *testing.T) {
	var calls atomic.Int32
	var conflict atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/skills/demo/invoke" || r.Method != "POST" {
			t.Error("wrong invoke route")
		}
		var p struct {
			Operation, Revision string
			Arguments           map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&p) != nil || p.Operation != "add" || p.Revision != "7" || p.Arguments["a"] != float64(2) {
			t.Error("payload mismatch")
		}
		if conflict.Load() {
			w.WriteHeader(409)
			w.Write([]byte(`{"ok":false,"code":"REVISION_CHANGED","error":"Changed","hint":"Reload"}`))
			return
		}
		w.Write([]byte(`{"ok":true,"data":{"revision":"7","result":{"sum":5}}}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/api/v1/skills", "one", t.TempDir(), 0)
	if _, e := c.Invoke(context.Background(), "demo", "add", "7", map[string]any{"a": 2, "b": 3}); e != nil {
		t.Fatal(e)
	}
	conflict.Store(true)
	_, e := c.Invoke(context.Background(), "demo", "add", "7", map[string]any{"a": 2, "b": 3})
	code, _ := capability.ErrorDetails(e)
	if code != "REVISION_CHANGED" || calls.Load() != 2 {
		t.Fatal("conflict lost or retried", code, calls.Load())
	}
}

func TestRejectPathsRedirectsOversizeAndMalformedResponses(t *testing.T) {
	for _, base := range []string{"http://gateway.internal:8080/api/v1/skills", "http://10.2.3.4:9080/api/v1/skills", "https://[::1]:9443/api/v1/skills"} {
		if _, e := catalog.New(catalog.Options{BaseURL: base, Token: "x", CacheDir: t.TempDir()}); e != nil {
			t.Fatal("explicit catalog address refused", e)
		}
	}
	for _, base := range []string{"ftp://example.com/api/v1/skills", "https://user:secret@example.com/api/v1/skills", "https://example.com/api/v1/skills?token=x"} {
		if _, e := catalog.New(catalog.Options{BaseURL: base, Token: "x", CacheDir: t.TempDir()}); e == nil {
			t.Fatal("unsafe source accepted")
		}
	}
	var mode atomic.Int32
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			http.Redirect(w, r, target.URL, 302)
		case 2:
			w.Write([]byte(strings.Repeat("x", 2048)))
		case 3:
			w.Write([]byte(`{"schema_version":999,"id":"demo"}`))
		default:
			w.Write([]byte(skillBody))
		}
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/api/v1/skills", "synthetic-secret", t.TempDir(), 1024)
	for _, id := range []string{"../secret", "a/b", "%2e%2e", "a?token=x", "a#fragment"} {
		if _, e := c.Get(context.Background(), id); e == nil {
			t.Fatal("unsafe id accepted", id)
		}
	}
	for _, m := range []int32{1, 2, 3} {
		mode.Store(m)
		if _, e := c.Get(context.Background(), "demo"); e == nil {
			t.Fatal("bad response accepted", m)
		} else if strings.Contains(e.Error(), "synthetic-secret") {
			t.Fatal("secret leaked")
		}
	}
	if targetCalls.Load() != 0 {
		t.Fatal("credential redirect followed")
	}
}

func TestLogicalToolFailurePreservesCorrectionWithoutToken(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"ok":false,"code":"TOOL_ERROR","error":"Tool failed","hint":"Correct arguments","data":{"structuredContent":{"code":"INVALID_NUMBER_STRING","field":"value","correction":"Use digits only","reflected":"synthetic-secret"}}}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/api/v1/skills", "synthetic-secret", t.TempDir(), 0)
	data, err := c.Invoke(context.Background(), "demo", "add", "7", map[string]any{"value": "1,234"})
	code, _ := capability.ErrorDetails(err)
	raw, _ := json.Marshal(data)
	if code != "TOOL_ERROR" || !strings.Contains(string(raw), "INVALID_NUMBER_STRING") || !strings.Contains(string(raw), "Use digits only") || strings.Contains(string(raw), "synthetic-secret") || calls.Load() != 1 {
		t.Fatalf("correction lost, token leaked or replayed: %s %v", raw, err)
	}
}

func TestFailedConfigurationDoesNotPublishPartialCache(t *testing.T) {
	var corrupt atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"r7"`)
		w.Header().Set("X-Skill-Visibility-ID", "view-a")
		if corrupt.Load() {
			w.Write([]byte(`{"schema_version":1,"id":"demo",`))
			return
		}
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(304)
			return
		}
		w.Write([]byte(skillBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := newClient(t, srv.URL+"/api/v1/skills", "synthetic", dir, 0)
	if _, e := c.Get(context.Background(), "demo"); e != nil {
		t.Fatal(e)
	}
	corrupt.Store(true)
	if _, e := c.Get(context.Background(), "demo"); e == nil {
		t.Fatal("invalid new config silently used stale data")
	}
	corrupt.Store(false)
	c = newClient(t, srv.URL+"/api/v1/skills", "synthetic", dir, 0)
	got, e := c.Get(context.Background(), "demo")
	if e != nil || got.Revision != "7" {
		t.Fatal("old complete cache was not retained", e)
	}
}

func TestConcurrentCachePublication(t *testing.T) {
	var full atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"r7"`)
		w.Header().Set("X-Skill-Visibility-ID", "view-a")
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(304)
			return
		}
		full.Add(1)
		w.Write([]byte(skillBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := newClient(t, srv.URL+"/api/v1/skills", "synthetic", dir, 0)
			got, e := c.Get(context.Background(), "demo")
			if e != nil || got.Revision != "7" {
				t.Error("concurrent get failed", e)
			}
		}()
	}
	wg.Wait()
	if full.Load() != 1 {
		t.Fatal("cache publication/revalidation was not serialized", full.Load())
	}
}

func TestDefaultCacheDirectoryFollowsRelocatedCacheRoot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"r7"`)
		w.Header().Set("X-Skill-Visibility-ID", "view-a")
		w.Write([]byte(skillBody))
	}))
	defer srv.Close()
	root := t.TempDir()
	t.Setenv("SKILL_CLI_CACHE_DIR", root)
	c, e := catalog.New(catalog.Options{BaseURL: srv.URL + "/api/v1/skills", Token: "synthetic"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Get(context.Background(), "demo"); e != nil {
		t.Fatal(e)
	}
	var published []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e == nil && !d.IsDir() && d.Name() == "current.json" {
			published = append(published, path)
		}
		return nil
	})
	if len(published) != 1 {
		t.Fatal("cache was not published under the relocated root", published)
	}
	if runtime.GOOS != "windows" {
		info, e := os.Stat(published[0])
		if e != nil || info.Mode().Perm() != 0600 {
			t.Fatal("catalog cache is not private", info, e)
		}
	}
}
