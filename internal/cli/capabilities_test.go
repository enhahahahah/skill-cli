package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type introspectionStore struct{ t *testing.T }

func (s introspectionStore) Get(string) (string, error) {
	s.t.Fatal("introspection accessed credentials")
	return "", nil
}
func (s introspectionStore) Set(string, string) error {
	s.t.Fatal("introspection wrote credentials")
	return nil
}
func (s introspectionStore) Delete(string) error {
	s.t.Fatal("introspection deleted credentials")
	return nil
}

func TestCapabilitiesIndependentOfUserSettingsAndSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("invalid private settings"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"capabilities"}, {"--catalog-credential", "SECRET-SENTINEL", "capabilities", "call"}, {"capabilities", "auth", "login"}} {
		c := newCommandWithStore(introspectionStore{t})
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&out)
		c.SetArgs(args)
		if err := c.Execute(); err != nil {
			t.Fatal(err)
		}
		var e struct {
			OK   bool           `json:"ok"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(out.Bytes(), &e); err != nil || !e.OK || e.Data["schema_version"] != float64(1) {
			t.Fatal(out.String(), err)
		}
		if strings.Contains(out.String(), "SECRET-SENTINEL") || strings.Contains(out.String(), "private settings") {
			t.Fatal("runtime values leaked")
		}
		if len(args) > 1 && args[len(args)-1] == "call" {
			found := false
			for _, raw := range e.Data["flags"].([]any) {
				f := raw.(map[string]any)
				if f["name"] == "args" {
					found = true
					if f["type"] != "string" {
						t.Fatal(f)
					}
				}
			}
			if !found {
				t.Fatal("call args contract missing")
			}
		}
	}
}
func TestCapabilitiesRejectsUnknownPathWithoutInvocation(t *testing.T) {
	c := newCommandWithStore(introspectionStore{t})
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"capabilities", "call", "invented"})
	if err := c.Execute(); err == nil {
		t.Fatal("unknown command accepted")
	}
}
