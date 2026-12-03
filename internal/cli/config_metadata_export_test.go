package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestConfigExportPreservesNativeMetadataAndPolicies(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	source := filepath.Join(home, "source.json")
	destination := filepath.Join(home, "export.json")
	body := `{"name":"weekly-report","revision":3,"description":"Weekly report APIs","credentials":{"work":{"source":"keyring"}},"providers":{"api":{"type":"http","url":"https://api.example.com","headers":{"X-Tenant":"work"},"allow":["read"],"bearer_credential":"work","pagination":{"GET /items":{"mode":"cursor","items_pointer":"/items","cursor_pointer":"/next","parameter":"cursor"}}}}}`
	if err := os.WriteFile(source, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newCommandWithStore(testStore{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--config", source, "--out", destination})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err, out.String())
	}
	cfg, err := capability.LoadConfig(destination)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "weekly-report" || cfg.Revision != 3 || cfg.Description != "Weekly report APIs" || cfg.Providers["api"].BearerCredential != "work" || cfg.Providers["api"].Headers["X-Tenant"] != "work" || len(cfg.Providers["api"].Allow) != 1 || cfg.Providers["api"].Pagination["GET /items"].Parameter != "cursor" || cfg.Credentials["work"].Source != "keyring" {
		t.Fatal("export dropped native config metadata/settings", cfg)
	}
	raw, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	var exported map[string]json.RawMessage
	if err = json.Unmarshal(raw, &exported); err != nil {
		t.Fatal(err)
	}
	if string(exported["revision"]) != "3" {
		t.Fatal("revision was not a JSON integer", string(raw))
	}
}
