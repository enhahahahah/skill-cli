package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type approvalScopeStore struct{ reads int }

func (s *approvalScopeStore) Get(name string) (string, error) {
	s.reads++
	if name != "approval" {
		panic("unexpected keyring read")
	}
	return "synthetic-approval", nil
}
func (*approvalScopeStore) Set(string, string) error { return nil }
func (*approvalScopeStore) Delete(string) error      { return nil }
func TestCatalogApprovalOnlyAfterValidationAndMetadataSurvivesSelection(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	t.Setenv("TEMP_CATALOG_TOKEN", "first-token")
	store := &approvalScopeStore{}
	calls := 0
	metadata := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer first-token" && r.Header.Get("Authorization") != "Bearer second-token" {
			t.Error("wrong temporary auth")
		}
		if r.Method == "GET" {
			metadata++
			if r.Header.Get("X-Skill-Approval-Token") != "" || r.Header.Get("X-Skill-Invocation-ID") != "" {
				t.Error("metadata received execution tokens")
			}
			w.Header().Set("ETag", `"r1"`)
			w.Header().Set("X-Skill-Visibility-ID", "v")
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "v", "id": "demo", "revision": "1", "name": "demo", "description": "math", "operations": []any{map[string]any{"id": "add", "description": "math", "inputSchema": map[string]any{"type": "object", "required": []string{"a"}, "properties": map[string]any{"a": map[string]any{"type": "number"}}, "additionalProperties": false}}}})
			return
		}
		calls++
		if r.Header.Get("X-Skill-Approval-Token") != "synthetic-approval" {
			t.Error("no approval")
		}
		w.Header().Set("X-Skill-Invocation-ID", r.Header.Get("X-Skill-Invocation-ID"))
		w.Header().Set("X-Skill-Deduplication", "recorded")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"revision": "1", "result": map[string]int{"sum": 5}}})
	}))
	defer srv.Close()
	run := func(args ...string) (map[string]any, error) {
		cmd := newCommandWithStore(store)
		var b bytes.Buffer
		cmd.SetOut(&b)
		cmd.SetErr(&b)
		cmd.SetArgs(append([]string{"--catalog", srv.URL + "/api/v1/skills", "--catalog-token-env", "TEMP_CATALOG_TOKEN"}, args...))
		err := cmd.Execute()
		var v map[string]any
		if b.Len() > 0 {
			if e := json.Unmarshal(b.Bytes(), &v); e != nil {
				t.Fatal(b.String())
			}
		}
		if strings.Contains(b.String(), "synthetic-approval") || strings.Contains(b.String(), "first-token") {
			t.Fatal("secret reflected")
		}
		return v, err
	}
	if _, e := run("call", "demo.add", "a=2", "--dry-run", "--approval-credential", "approval"); e != nil {
		t.Fatal(e)
	}
	if _, e := run("call", "demo.add", "a=bad", "--approval-credential", "approval"); e == nil {
		t.Fatal("invalid input accepted")
	}
	if calls != 0 || store.reads != 0 {
		t.Fatal("approval used before validation", calls, store.reads)
	}
	out, e := run("call", "demo.add", "a=2", "--approval-credential", "approval", "--select", "/sum")
	if e != nil || out["data"] != float64(5) || out["meta"] == nil || store.reads != 1 || calls != 1 {
		t.Fatal(out, e, store.reads, calls)
	}
	out, e = run("call", "demo.add", "a=2", "--approval-credential", "approval", "--select", "/missing")
	if e == nil || out["meta"] == nil || calls != 2 {
		t.Fatal("output failure lost gateway identity or replayed", out, e, calls)
	}
	t.Setenv("TEMP_CATALOG_TOKEN", "second-token")
	if _, e = run("describe", "demo.add"); e != nil {
		t.Fatal(e)
	}
	if metadata != 5 || store.reads != 2 {
		t.Fatal(metadata, store.reads)
	}
}
func TestCatalogTemporarySourceSavedAsReference(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("TEMP_CATALOG_TOKEN", "never-persist-this-token")
	c := NewCommand()
	var b bytes.Buffer
	c.SetOut(&b)
	c.SetArgs([]string{"catalog", "use", "https://gateway.example/api/v1/skills", "--token-env", "TEMP_CATALOG_TOKEN"})
	if e := c.Execute(); e != nil {
		t.Fatal(e)
	}
	s, e := readSettings()
	if e != nil || s.CatalogTokenEnv != "TEMP_CATALOG_TOKEN" || s.CatalogCredential != "" || strings.Contains(b.String(), "never-persist-this-token") {
		t.Fatal(s, e, b.String())
	}
	c = NewCommand()
	c.SetOut(&b)
	c.SetArgs([]string{"catalog", "clear"})
	if e = c.Execute(); e != nil {
		t.Fatal(e)
	}
	s, e = readSettings()
	if e != nil || s.CatalogTokenEnv != "" {
		t.Fatal(s, e)
	}
}
