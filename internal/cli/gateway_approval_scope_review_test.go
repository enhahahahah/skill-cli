package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReviewApprovalSecretNeverLeaksThroughAutomaticRevisionReload(t *testing.T) {
	for _, reflected := range []string{"revision", "etag", "escaped-schema-key"} {
		t.Run(reflected, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("SKILL_CLI_HOME", home)
			t.Setenv("XDG_CACHE_HOME", home)
			t.Setenv("LOCALAPPDATA", home)
			const approval = "automatic-reload-approval-secret-sentinel"
			var invoked atomic.Bool
			var posts, gets atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/skills/demo/invoke" {
					posts.Add(1)
					if r.Header.Get("X-Skill-Approval-Token") != approval {
						t.Error("approval header absent")
					}
					invoked.Store(true)
					w.WriteHeader(409)
					json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "REVISION_CHANGED"})
					return
				}
				gets.Add(1)
				if r.Header.Get("X-Skill-Approval-Token") != "" {
					t.Error("approval sent to metadata GET")
				}
				revision := "7"
				if invoked.Load() && reflected == "revision" {
					revision = approval
				}
				if invoked.Load() && reflected == "etag" {
					w.Header().Set("ETag", `"`+approval+`"`)
				}
				w.Header().Set("X-Skill-Visibility-ID", "scope")
				schema := map[string]any{"type": "object"}
				if invoked.Load() && reflected == "escaped-schema-key" {
					schema["properties"] = map[string]any{approval: map[string]any{"type": "string"}}
				}
				body, _ := json.Marshal(map[string]any{"schema_version": 1, "visibility_id": "scope", "id": "demo", "revision": revision, "name": "Demo", "description": "demo", "operations": []any{map[string]any{"id": "add", "inputSchema": schema}}})
				if invoked.Load() && reflected == "escaped-schema-key" {
					body = bytes.ReplaceAll(body, []byte(approval), []byte(`\u0061`+approval[1:]))
				}
				w.Write(body)
			}))
			defer server.Close()
			cmd := newCommandWithStore(testStore{"catalog": "synthetic-gateway-token", "approval": approval})
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			cmd.SetArgs([]string{"--catalog", server.URL + "/api/v1/skills", "--catalog-credential", "catalog", "call", "demo.add", "--approval-credential", "approval"})
			err := cmd.Execute()
			if err == nil || posts.Load() != 1 || gets.Load() != 2 {
				t.Fatal("expected one rejected invoke and metadata reload", err, posts.Load(), gets.Load())
			}
			if strings.Contains(output.String(), approval) {
				t.Error("approval credential reflected through current_revision", output.String())
			}
			filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
				if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".json") {
					body, e := os.ReadFile(path)
					if e == nil && bytes.Contains(body, []byte(approval)) {
						t.Error("approval credential persisted in automatic reload cache", path)
					}
				}
				return nil
			})

		})
	}
}
