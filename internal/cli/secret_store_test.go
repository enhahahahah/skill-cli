package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

// SKILL_CLI_SECRET_STORE=file keeps keyring references in owner-only files, so
// auth commands and keyring headers work on a host without a usable OS keyring.
func TestFileSecretStoreServesAuthCommandsAndKeyringHeaders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	t.Setenv(credentials.SecretStoreEnv, "file")
	var authorized atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized.Store(r.Header.Get("Authorization") == "Bearer file-store-sentinel")
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "providers.json")
	if err := os.WriteFile(config, []byte(`{"providers":{"fixture":{"type":"http","url":"`+server.URL+`","headers":{"Authorization":"Bearer ${keyring:github}"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args []string, input string) capability.Envelope {
		t.Helper()
		cmd := NewCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(input))
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil && out.Len() == 0 {
			out.Write(capability.Encode(nil, err))
		}
		if strings.Contains(out.String(), "file-store-sentinel") && len(args) > 2 && args[1] != "set" {
			t.Fatal("CLI printed the credential")
		}
		var result capability.Envelope
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("not one JSON envelope: %v %s", err, out.String())
		}
		return result
	}
	call := []string{"--config", config, "call", "fixture", "/"}
	if result := run(call, ""); result.OK || result.Code != "CREDENTIAL_NOT_FOUND" {
		t.Fatal("missing secret did not stop before the request", result.Code)
	}
	if result := run([]string{"auth", "set", "github", "--stdin"}, "file-store-sentinel\n"); !result.OK {
		t.Fatal(result.Code)
	}
	if result := run([]string{"auth", "status", "github", "--check"}, ""); !result.OK {
		t.Fatal(result.Code)
	}
	if result := run(call, ""); !result.OK || !authorized.Load() {
		t.Fatal("keyring header was not read from the file store", result.Code)
	}
	secrets := filepath.Join(home, "secrets")
	entries, err := os.ReadDir(secrets)
	if err != nil || len(entries) != 1 {
		t.Fatal("expected one secret file beside the settings", entries, err)
	}
	if path, err := settingsPath(); err != nil || path != filepath.Join(home, "settings.json") {
		t.Fatal("settings and secret store do not share one root", path, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(secrets); err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("secrets directory is not owner-only", info, err)
		}
		if info, err := os.Stat(filepath.Join(secrets, entries[0].Name())); err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("secret file is not owner-only", info, err)
		}
		if data, err := os.ReadFile(filepath.Join(secrets, entries[0].Name())); err != nil || string(data) != "file-store-sentinel" {
			t.Fatal("stored value differs from what was read back", err)
		}
	}
	if result := run([]string{"auth", "delete", "github"}, ""); !result.OK {
		t.Fatal(result.Code)
	}
	if result := run(call, ""); result.OK || result.Code != "CREDENTIAL_NOT_FOUND" {
		t.Fatal("deleted secret is still in use", result.Code)
	}
	if entries, err = os.ReadDir(secrets); err != nil || len(entries) != 0 {
		t.Fatal("deleted secret was not removed", entries, err)
	}
	// A misspelled store never falls back to the OS keyring.
	t.Setenv(credentials.SecretStoreEnv, "fiel")
	if result := run([]string{"auth", "set", "github", "--stdin"}, "file-store-sentinel\n"); result.OK || result.Code != "CONFIG_ERROR" {
		t.Fatal(result.Code)
	}
	if entries, err = os.ReadDir(secrets); err != nil || len(entries) != 0 {
		t.Fatal("a rejected store still wrote a secret", entries, err)
	}
}
