package cli

import (
	"bytes"
	"encoding/json"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/zalando/go-keyring"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testStore map[string]string

func (s testStore) Get(name string) (string, error) {
	v, ok := s[name]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}
func (s testStore) Set(name, value string) error { s[name] = value; return nil }
func (s testStore) Delete(name string) error {
	if _, ok := s[name]; !ok {
		return keyring.ErrNotFound
	}
	delete(s, name)
	return nil
}
func TestAuthCommandsDoNotPrintSecrets(t *testing.T) {
	store := testStore{}
	cfg := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(cfg, []byte(`{"credentials":{"work":{"source":"keyring"},"ci":{"source":"env","env":"SKILL_CLI_TEST_CI"},"external":{"source":"command","command":["unavailable-secret-manager"]}},"providers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SKILL_CLI_TEST_CI", "fake-secret-sentinel")
	run := func(args []string, input string, wantError bool) capability.Envelope {
		t.Helper()
		cmd := newCommandWithStore(store)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(input))
		cmd.SetArgs(args)
		err := cmd.Execute()
		if (err != nil) != wantError {
			t.Fatalf("unexpected success state: %v", err)
		}
		if out.Len() == 0 && err != nil {
			out.Write(capability.Encode(nil, err))
		}
		if strings.Contains(out.String(), "fake-secret-sentinel") {
			t.Fatal("CLI printed a credential")
		}
		var result capability.Envelope
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("not one JSON envelope: %v", err)
		}
		return result
	}
	run([]string{"auth", "set", "work", "--stdin"}, "fake-secret-sentinel\n", false)
	if result := run([]string{"--config", cfg, "auth", "status", "work"}, "", false); !result.OK {
		t.Fatal(result)
	}
	if result := run([]string{"auth", "set", "work", "--from-env", "SKILL_CLI_TEST_CI"}, "", true); result.Code != "CREDENTIAL_EXISTS" {
		t.Fatal(result.Code)
	}
	run([]string{"auth", "set", "work", "--from-env", "SKILL_CLI_TEST_CI", "--replace"}, "", false)
	if result := run([]string{"--config", cfg, "auth", "status"}, "", false); len(result.Data.([]any)) != 3 {
		t.Fatal(result.Data)
	}
	if result := run([]string{"--config", cfg, "auth", "status", "external", "--check"}, "", true); result.Code != "AUTH_FAILED" {
		t.Fatal(result.Code)
	}
	run([]string{"auth", "delete", "work"}, "", false)
	if result := run([]string{"--config", cfg, "auth", "status", "work"}, "", true); result.OK {
		t.Fatal("missing token ready")
	}
	run([]string{"auth", "set", "work"}, "", true)
	run([]string{"--gateway", "http://127.0.0.1:7331", "auth", "set", "work", "--stdin"}, "fake-secret-sentinel", true)
	run([]string{"--config", filepath.Join(filepath.Dir(cfg), "missing.json"), "auth", "status", "work"}, "", true)
	if len(store) != 0 {
		t.Fatal("test credential not deleted")
	}
}
