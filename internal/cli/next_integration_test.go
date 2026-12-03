package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNextCombinedModesKeepCatalogOAuthOutOfNativeFilesAndLocalTasks(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte("binary-file")) }))
	defer api.Close()
	cfg := filepath.Join(dir, "native.json")
	raw, _ := json.Marshal(map[string]any{"providers": map[string]any{"api": map[string]any{"type": "http", "url": api.URL}}})
	os.WriteFile(cfg, raw, 0600)
	oauth := filepath.Join(dir, "oauth.json")
	os.WriteFile(oauth, []byte(`{"client_id":"public-client","redirect_url":"http://127.0.0.1:9876/callback","issuer":"https://issuer.example"}`), 0600)
	run := func(args ...string) (string, error) {
		cmd := newCommandWithStore(introspectionStore{t})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := run("catalog", "use", "https://catalog.example/api/v1/skills", "--oauth-config", oauth); err != nil {
		t.Fatal(out, err)
	}
	target := filepath.Join(dir, "file.bin")
	if out, err := run("call", "api", "/file", "-X", "GET", "--output", target); err == nil || calls.Load() != 0 {
		t.Fatal("persisted OAuth catalog escaped native-only file guard", out, err)
	}
	if out, err := run("--config", cfg, "call", "api", "/file", "-X", "GET", "--output", target); err != nil || calls.Load() != 1 {
		t.Fatal("explicit native config did not override catalog", out, err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "binary-file" {
		t.Fatal("native transfer corrupted", string(data))
	}
	var waits atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request taskRequest
		json.NewDecoder(r.Body).Decode(&request)
		if request.Action != "wait" || request.ID != followTestID {
			t.Error("unexpected task action", request)
		}
		waits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": followFixture("succeeded")})
	}))
	defer gateway.Close()
	t.Setenv("NEXT_GATEWAY_TOKEN", strings.Repeat("x", 32))
	out, err := run("--gateway", gateway.URL, "--gateway-token-env", "NEXT_GATEWAY_TOKEN", "task", "wait", followTestID, "--follow")
	if err != nil || waits.Load() != 1 || !strings.Contains(out, `"sum":5`) {
		t.Fatal("local gateway inherited catalog OAuth", out, err, waits.Load())
	}
}
