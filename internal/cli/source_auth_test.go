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

func TestPrivateSourceAuthCLIConfigAndSpec(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SOURCE_KEY_ENV", "private-source-sentinel")
	var calls atomic.Int32
	var mode atomic.Value
	mode.Store("config")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Api-Key") != "private-source-sentinel" {
			w.WriteHeader(401)
			return
		}
		if mode.Load().(string) == "invalid" {
			w.Write([]byte(`{"private-source-sentinel":true}`))
			return
		}
		if r.URL.Path == "/spec" {
			w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"x","version":"1"},"paths":{"/":{"get":{"operationId":"find","responses":{"200":{"description":"ok"}}}}}}`))
			return
		}
		w.Write([]byte(`{"providers":{"api":{"type":"openapi","spec":"/spec","url":"https://example.com"}}}`))
	}))
	defer srv.Close()
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := newCommandWithStore(testStore{})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if (err == nil) != ok {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
		if strings.Contains(out.String(), "private-source-sentinel") || err != nil && strings.Contains(err.Error(), "private-source-sentinel") {
			t.Fatal("source secret leaked")
		}
		return out.String()
	}
	run(true, "config", "source-auth", "set", srv.URL, "--env", "SOURCE_KEY_ENV", "--header", "X-Api-Key")
	run(true, "--config", srv.URL+"/config", "list", "api")
	if calls.Load() != 2 {
		t.Fatal("config/spec were not fetched", calls.Load())
	}
	saved := filepath.Join(t.TempDir(), "saved.json")
	run(true, "--config", srv.URL+"/config", "--out", saved)
	raw, err := os.ReadFile(saved)
	if err != nil || bytes.Contains(raw, []byte("private-source-sentinel")) {
		t.Fatal(err)
	}
	var cfg map[string]any
	json.Unmarshal(raw, &cfg)
	if cfg["providers"].(map[string]any)["api"].(map[string]any)["catalog_source"] == nil {
		t.Fatal("sync lost provenance")
	}
	run(true, "--config", saved, "list", "api")
	empty := filepath.Join(t.TempDir(), "empty.json")
	os.WriteFile(empty, []byte(`{"providers":{}}`), 0600)
	run(false, "config", "set", "provider_source", srv.URL+"/config")
	run(false, "--config", empty, "describe", "api.find")
	mode.Store("invalid")
	run(false, "--config", srv.URL+"/config", "list")
	run(true, "config", "source-auth", "delete", srv.URL)
}
