package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigSettingsSyncAndSpecImport(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	source := filepath.Join(dir, "source.json")
	dest := filepath.Join(dir, "saved.json")
	os.WriteFile(source, []byte(`{"schema_version":1,"providers":{}}`), 0600)
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := NewCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		e := cmd.Execute()
		if (e == nil) != ok {
			t.Fatalf("%v: %v %s", args, e, out.String())
		}
		return out.String()
	}
	run(true, "config", "use", source)
	run(true, "list")
	run(false, "--config", filepath.Join(dir, "absent.json"), "list")
	run(true, "config", "sync", source, "--out", dest)
	before, _ := os.ReadFile(dest)
	run(false, "config", "sync", source, "--out", dest, "--sha256", strings.Repeat("0", 64))
	after, _ := os.ReadFile(dest)
	if !bytes.Equal(before, after) {
		t.Fatal("checksum failure changed destination")
	}
	spec := `{"openapi":"3.0.3","info":{"title":"Fixture","version":"1"},"paths":{"/items":{"get":{"operationId":"listItems","responses":{"200":{"description":"OK"}}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(spec)) }))
	defer srv.Close()
	run(true, "import", "items", "-type=openapi", "--spec", srv.URL+"/spec", "--url", srv.URL, "--out", dest)
	run(true, "--config", dest, "list", "items")
	before, _ = os.ReadFile(dest)
	spec = "invalid spec"
	run(false, "config", "import", "items", "--type=openapi", "--spec", srv.URL+"/spec", "--url", srv.URL, "--out", dest, "--replace")
	after, _ = os.ReadFile(dest)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid spec replaced working config")
	}
	run(true, "proxy", "set", "http://127.0.0.1:8888")
	run(true, "config", "set", "no_proxy", "localhost,.internal")
	var result map[string]any
	if json.Unmarshal([]byte(run(true, "proxy", "show")), &result) != nil {
		t.Fatal(result)
	}
	run(true, "proxy", "clear")
	run(true, "version")
}

func TestVersionCanRecoverFromFutureSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	if e := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"future_setting":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})
	if e := cmd.Execute(); e != nil || !strings.Contains(out.String(), "version") {
		t.Fatal(e, out.String())
	}
}
