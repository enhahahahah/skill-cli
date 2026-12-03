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

func TestConfigSettingsExportAndSpecImport(t *testing.T) {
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
	run(false, "config", "use", source)
	run(true, "--config", source, "list")
	run(true, "list")
	run(false, "--config", filepath.Join(dir, "absent.json"), "list")
	run(true, "--config", source, "--out", dest)
	before, _ := os.ReadFile(dest)
	run(false, "--config", source, "--out", dest, "--sha256", strings.Repeat("0", 64))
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

func TestConfigExportUnifiedEntry(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	var configReads, specReads int
	body := `{"providers":{"pets":{"type":"openapi","spec":"./pets.json"}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			configReads++
			w.Write([]byte(body))
			return
		}
		specReads++
		http.Error(w, "spec must not be loaded by export", 500)
	}))
	defer srv.Close()
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := NewCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if (err == nil) != ok {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
		return out.String()
	}
	dest := filepath.Join(dir, "snapshot.json")
	result := run(true, "--config", srv.URL+"/config", "--out", dest)
	if configReads != 1 || specReads != 0 {
		t.Fatalf("unexpected fetch counts: config=%d spec=%d", configReads, specReads)
	}
	before, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(before, []byte(srv.URL+"/pets.json")) || !bytes.Contains(before, []byte("catalog_source")) {
		t.Fatalf("lost relative URL/provenance: %s", before)
	}
	var receipt struct {
		Data struct {
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(result), &receipt); err != nil || len(receipt.Data.SHA256) != 64 {
		t.Fatalf("bad receipt: %s", result)
	}
	run(true, "--config", srv.URL+"/config", "--out", dest, "--sha256", receipt.Data.SHA256)
	body = `{"providers":{"bad":{"type":"openapi"}}}`
	run(false, "--config", srv.URL+"/config", "--out", dest)
	after, _ := os.ReadFile(dest)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid source changed destination")
	}
	run(false, "config", "use", dest)
	second := filepath.Join(dir, "second.json")
	run(true, "--out", second)
	run(false, "--config", dest, "--sha256", receipt.Data.SHA256)
	run(false, "--config", dest, "--out", second, "list")
	run(false, "--config", dest, "--catalog", srv.URL+"/api/v1/skills", "--out", second)
	run(false, "--gateway", srv.URL, "--out", second)
	run(false, "config", "sync", srv.URL+"/config", "--out", second)
}
