package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCatalogSourceDirectoryDoesNotImportOrInvoke(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var gets, posts, sources atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sources.Add(1)
		t.Error("directory metadata caused automatic source fetch")
	}))
	defer source.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			posts.Add(1)
			w.WriteHeader(500)
			return
		}
		gets.Add(1)
		if r.Header.Get("Authorization") != "Bearer source-directory-token" {
			t.Error("missing catalog authentication")
		}
		switch r.URL.Path {
		case "/api/v1/skills":
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "items": []any{map[string]any{"id": "docs", "name": "Docs", "description": "Document API", "revision": "1"}}, "next_cursor": nil})
		case "/api/v1/skills/docs":
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "id": "docs", "revision": "1", "name": "Docs", "description": "Document API", "sources": []any{map[string]any{"type": "openapi", "url": source.URL + "/openapi.json"}}})
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer gateway.Close()
	run := func(args ...string) (string, error) {
		c := newCommandWithStore(testStore{"directory": "source-directory-token"})
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&bytes.Buffer{})
		c.SetArgs(append([]string{"--catalog", gateway.URL + "/api/v1/skills", "--catalog-credential", "directory"}, args...))
		err := c.Execute()
		return out.String(), err
	}
	if out, err := run("search", "document"); err != nil {
		t.Fatal(out, err)
	}
	out, err := run("describe", "docs")
	if err != nil || gets.Load() != 2 || posts.Load() != 0 || sources.Load() != 0 {
		t.Fatal(out, err, gets.Load(), posts.Load(), sources.Load())
	}
	var body struct {
		Data struct {
			Imported  bool `json:"imported"`
			Suggested []struct {
				Argv []string `json:"argv"`
			} `json:"suggested_imports"`
		}
	}
	if json.Unmarshal([]byte(out), &body) != nil || body.Data.Imported || len(body.Data.Suggested) != 1 || strings.Join(body.Data.Suggested[0].Argv, "|") != "skill-cli|import|"+source.URL+"/openapi.json|--name|docs|--type|openapi" {
		t.Fatal(out)
	}
	if out, err := run("call", "docs.anything"); err == nil || posts.Load() != 0 || sources.Load() != 0 {
		t.Fatal("source-only directory fell back to execution", out, err)
	}
}
