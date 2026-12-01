package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestReviewCapabilitiesUsesFlagDefaultsAndNeverConnects(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Error("introspection connected to configured source")
	}))
	defer server.Close()
	cmd := newCommandWithStore(introspectionStore{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--config", server.URL + "/private-config", "--catalog", server.URL + "/api/v1/skills", "--catalog-credential", "PRIVATE-ALIAS-SENTINEL", "--proxy", "https://PRIVATE-PROXY-SENTINEL.example", "capabilities", "auth", "login"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(out.String(), err)
	}
	if calls.Load() != 0 || bytes.Contains(out.Bytes(), []byte("PRIVATE-ALIAS-SENTINEL")) || bytes.Contains(out.Bytes(), []byte("PRIVATE-PROXY-SENTINEL")) || bytes.Contains(out.Bytes(), []byte(server.URL)) {
		t.Fatal("runtime settings leaked into command schema", out.String())
	}
	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			Command string        `json:"command"`
			Flags   []flagSummary `json:"flags"`
		} `json:"data"`
	}
	if json.Unmarshal(out.Bytes(), &envelope) != nil || !envelope.OK || envelope.Data.Command != "skill-cli auth login" {
		t.Fatal(out.String())
	}
	seen := map[string]bool{}
	for _, flag := range envelope.Data.Flags {
		if seen[flag.Name] {
			t.Fatal("duplicate flag in command schema", flag.Name)
		}
		seen[flag.Name] = true
	}
	if !seen["browser"] || !seen["device"] || !seen["config"] {
		t.Fatal("missing actual command flags", seen)
	}
}
