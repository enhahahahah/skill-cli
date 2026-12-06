package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrettyProviderListAndOAuthStatus(t *testing.T) {
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.json")
	if e := os.WriteFile(path, []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"https://mcp.example.com/mcp","oauth":{}}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	for _, args := range [][]string{{"list"}, {"auth", "status", "docs", "--oauth"}} {
		cmd := newCommandWithStore(testStore{})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"--pretty", "--config", path}, args...))
		if e := cmd.Execute(); e != nil {
			t.Fatal(e)
		}
		if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "\n  \"ok\": true") {
			t.Fatal("missing pretty envelope", out.String())
		}
		if args[0] == "auth" && !strings.Contains(out.String(), "logged_out") {
			t.Fatal(out.String())
		}
	}
	if string(formatJSON([]byte(`{"n":9007199254740993}`), true)) != "{\n  \"n\": 9007199254740993\n}" {
		t.Fatal("format changed numeric value")
	}
}
