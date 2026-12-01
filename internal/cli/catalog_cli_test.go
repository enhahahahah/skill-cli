package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCatalogCLIRoutingValidationAndConflict(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	calls, gets := 0, 0
	conflict := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" && r.Header.Get("Authorization") != "Bearer second-token" {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/skills":
			if r.URL.Query().Get("limit") != "5" {
				t.Error("default remote limit should be 5")
			}
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "items": []map[string]string{{"id": "demo", "name": "demo", "description": "math", "revision": "1"}}, "next_cursor": nil})
		case "/api/v1/skills/demo":
			gets++
			rev := "1"
			if conflict && calls > 0 {
				rev = "2"
			}
			w.Header().Set("ETag", strconv.Quote("rev"+rev))
			w.Header().Set("X-Skill-Visibility-ID", "scope")
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "id": "demo", "revision": rev, "name": "demo", "description": "math", "operations": []any{map[string]any{"id": "add", "description": "add", "inputSchema": map[string]any{"type": "object", "required": []string{"a"}, "properties": map[string]any{"a": map[string]any{"type": "number"}}, "additionalProperties": false}}}})
		case "/api/v1/skills/demo/invoke":
			calls++
			if conflict {
				w.WriteHeader(409)
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "REVISION_CHANGED"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"revision": "1", "result": map[string]int{"sum": 3}}})
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	run := func(args ...string) (map[string]any, error) {
		cmd := newCommandWithStore(testStore{"work": "fixture-token", "other": "second-token"})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"--catalog", server.URL + "/api/v1/skills", "--catalog-credential", "work"}, args...))
		err := cmd.Execute()
		var o map[string]any
		if out.Len() > 0 {
			if e := json.Unmarshal(out.Bytes(), &o); e != nil {
				t.Fatal(out.String(), e)
			}
		}
		if strings.Contains(out.String(), "fixture-token") {
			t.Fatal("secret leaked")
		}
		return o, err
	}
	if _, err := run("search", "math"); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatal("search eagerly fetched a skill")
	}
	if _, err := run("call", "demo.add", "a=2", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("dry-run invoked")
	}
	if _, err := run("call", "demo.add", "a=wrong"); err == nil {
		t.Fatal("invalid arguments passed")
	}
	if calls != 0 {
		t.Fatal("invalid args invoked")
	}
	plan, err := run("plan", "demo.add", "a=2")
	if err != nil {
		t.Fatal(err)
	}
	hash := plan["data"].(map[string]any)["contractHash"].(string)
	guarded, err := run("--catalog-credential", "other", "call", "demo.add", "a=2", "--expect-contract", hash)
	if err == nil || guarded["code"] != "CONTRACT_CHANGED" || calls != 0 {
		t.Fatal("cross-token plan accepted", guarded, err, calls)
	}
	if _, err := run("call", "demo.add", "a=2"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	conflict = true
	o, err := run("call", "demo.add", "a=2")
	if err == nil || o["code"] != "REVISION_CHANGED" || calls != 2 {
		t.Fatal(o, err, calls)
	}
	if _, err := run("--config", "nonexistent.json", "list"); err == nil {
		t.Fatal("ambiguous modes accepted")
	}
}

func TestCatalogSettingsAndCredentialOriginBinding(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("saved credential forwarded to another origin")
		}
		w.WriteHeader(401)
	}))
	defer server.Close()
	if err := editSettings(func(s *settings) error {
		s.CatalogSource = "https://original.example/api/v1/skills"
		s.CatalogCredential = "work"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cmd := newCommandWithStore(testStore{"work": "secret"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--catalog", server.URL + "/api/v1/skills", "list"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("missing credential accepted")
	}
	cmd = newCommandWithStore(testStore{})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"catalog", "use", server.URL + "/api/v1/skills", "--credential", "work"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	s, err := readSettings()
	if err != nil || s.CatalogSource != server.URL+"/api/v1/skills" {
		t.Fatal(s, err)
	}
	native := filepath.Join(t.TempDir(), "native.json")
	if err := os.WriteFile(native, []byte(`{"providers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	nativeCmd := newCommandWithStore(testStore{})
	nativeCmd.SetOut(&out)
	nativeCmd.SetErr(&out)
	nativeCmd.SetArgs([]string{"--config", native, "list"})
	if err := nativeCmd.Execute(); err != nil {
		t.Fatal("explicit config did not override saved catalog", err)
	}
	switchCmd := newCommandWithStore(testStore{})
	switchCmd.SetOut(&out)
	switchCmd.SetErr(&out)
	switchCmd.SetArgs([]string{"config", "use", native})
	if err := switchCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	saved, err := readSettings()
	if err != nil || saved.CatalogSource != "" || saved.ConfigSource == "" {
		t.Fatal("config use did not clear catalog", saved, err)
	}

}

func TestCatalogAuthManagementDoesNotLoadNativeConfig(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	// A saved invalid native config must not affect local catalog credential checks.
	native := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(native, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := editSettings(func(s *settings) error {
		s.ConfigSource = native
		s.CatalogSource = "https://catalog.example/api/v1/skills"
		s.CatalogCredential = "work"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store := testStore{"work": "fixture-token"}
	run := func(args ...string) (string, error) {
		cmd := newCommandWithStore(store)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := run("auth", "status", "work", "--check"); err != nil || !strings.Contains(out, `"ready"`) {
		t.Fatal(out, err)
	}
	if out, err := run("auth", "status", "--check"); err != nil || !strings.Contains(out, `"work"`) {
		t.Fatal(out, err)
	}
	t.Setenv("SKILL_CLI_CATALOG_TEST_SECRET", "synthetic-created-token")
	if _, err := run("auth", "set", "created", "--from-env", "SKILL_CLI_CATALOG_TEST_SECRET"); err != nil {
		t.Fatal("local credential set tried native config", err)
	}
	if store["created"] != "synthetic-created-token" {
		t.Fatal("local credential set failed")
	}
	for _, args := range [][]string{{"auth", "discover", "feishu"}, {"auth", "login", "feishu"}, {"auth", "logout", "feishu"}, {"auth", "status", "feishu", "--oauth"}} {
		_, err := run(args...)
		if err == nil || !strings.Contains(err.Error(), "native provider config") {
			t.Fatal("OAuth catalog mode was not rejected before config read", args, err)
		}
	}
	if _, err := run("auth", "delete", "work"); err != nil {
		t.Fatal(err)
	}
	if _, exists := store["work"]; exists {
		t.Fatal("local credential delete did not execute")
	}
	// Explicit native config still takes precedence over saved catalog for OAuth.
	_, err := run("--config", native, "auth", "discover", "feishu")
	if err == nil || strings.Contains(err.Error(), "MCP OAuth commands require") {
		t.Fatal("explicit native config did not select native mode", err)
	}
}
