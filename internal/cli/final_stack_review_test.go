package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewFinalStackPreservesCommandsAndFlagsWithoutSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("invalid private settings"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path            []string
		commands, flags []string
	}{
		{commands: []string{"capabilities", "doctor", "task", "result", "catalog", "config", "call", "request", "serve", "version", "upgrade"}},
		{path: []string{"config", "profiles"}, commands: []string{"create", "list", "use", "delete"}},
		{path: []string{"config", "source-auth"}, commands: []string{"set", "list", "delete"}},
		{path: []string{"catalog", "use"}, flags: []string{"credential", "token-env", "profile"}},
		{path: []string{"call"}, flags: []string{"paginate", "max-pages", "max-items", "invocation-id", "approval-credential", "args", "expect-contract", "profile", "store-result", "max-output-bytes"}},
		{path: []string{"task", "start"}, flags: []string{"args", "expect-contract", "profile", "store-result"}},
	}
	for _, tc := range cases {
		cmd := newCommandWithStore(finalNoCredentialAccess{t})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"--profile", "unknown-must-not-load", "capabilities"}, tc.path...))
		if err := cmd.Execute(); err != nil {
			t.Fatal(tc.path, out.String(), err)
		}
		var envelope struct {
			OK   bool `json:"ok"`
			Data struct {
				Commands []commandSummary `json:"commands"`
				Flags    []flagSummary    `json:"flags"`
			} `json:"data"`
		}
		if json.Unmarshal(out.Bytes(), &envelope) != nil || !envelope.OK {
			t.Fatal(out.String())
		}
		commands := map[string]bool{}
		for _, item := range envelope.Data.Commands {
			commands[item.Name] = true
		}
		flags := map[string]bool{}
		for _, item := range envelope.Data.Flags {
			if flags[item.Name] {
				t.Fatal("duplicate final flag", tc.path, item.Name)
			}
			flags[item.Name] = true
		}
		for _, name := range tc.commands {
			if !commands[name] {
				t.Fatal("lost final command", tc.path, name)
			}
		}
		for _, name := range tc.flags {
			if !flags[name] {
				t.Fatal("lost final flag", tc.path, name)
			}
		}
	}
}

type finalNoCredentialAccess struct{ t *testing.T }

func (s finalNoCredentialAccess) Get(string) (string, error) {
	s.t.Fatal("interface introspection accessed secret")
	return "", nil
}
func (s finalNoCredentialAccess) Set(string, string) error {
	s.t.Fatal("unexpected credential write")
	return nil
}
func (s finalNoCredentialAccess) Delete(string) error {
	s.t.Fatal("unexpected credential delete")
	return nil
}
