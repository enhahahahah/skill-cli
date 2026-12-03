package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestOpenAPIIndependentImportUpdatesAndAtomicFailure(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	out := filepath.Join(dir, "providers.json")
	file := filepath.Join(dir, "api.json")
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"value":1}`)
	}))
	defer api.Close()
	spec := func(op string) string {
		return fmt.Sprintf(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"servers":[{"url":%q}],"paths":{"/read":{"get":{"operationId":%q,"responses":{"200":{"description":"ok"}}}}}}`, api.URL, op)
	}
	write := func(s string) {
		t.Helper()
		if e := os.WriteFile(file, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	run := func(ok bool, args ...string) string {
		t.Helper()
		c := NewCommand()
		var b bytes.Buffer
		c.SetOut(&b)
		c.SetErr(&b)
		c.SetArgs(args)
		e := c.Execute()
		if (e == nil) != ok {
			t.Fatalf("%v: %v %s", args, e, b.String())
		}
		return b.String()
	}
	importArgs := func(args ...string) []string {
		return append([]string{"import", "image", "--type=openapi", "--out", out}, args...)
	}
	read := func() capability.ProviderConfig {
		t.Helper()
		cfg, e := capability.LoadConfig(out)
		if e != nil {
			t.Fatal(e)
		}
		return cfg.Providers["image"]
	}
	unchanged := func(args ...string) {
		t.Helper()
		before, _ := os.ReadFile(out)
		run(false, importArgs(args...)...)
		after, _ := os.ReadFile(out)
		if !bytes.Equal(before, after) {
			t.Fatal("failed import changed published config")
		}
	}
	write(spec("first"))
	run(true, importArgs("--spec", file)...)
	first := read()
	if first.URL != "" || !strings.Contains(first.Spec, ".skill-cli-specs") {
		t.Fatal(first)
	}
	// Changing the source cannot silently change an imported snapshot.
	write(spec("second"))
	got := run(true, "--config", out, "list", "image")
	if !strings.Contains(got, "image.first") {
		t.Fatal(got)
	}
	run(true, importArgs("--url", "http://127.0.0.1:8099/staging")...)
	updated := read()
	if updated.URL != "http://127.0.0.1:8099/staging" || updated.Spec != first.Spec {
		t.Fatal(updated)
	}
	unchanged("--spec", file) // even the same source needs replacement confirmation
	run(true, importArgs("--spec", file, "--replace")...)
	second := read()
	if second.URL != updated.URL || second.Spec == first.Spec {
		t.Fatal(second)
	}
	write("invalid")
	unchanged("--spec", file, "--url", "http://127.0.0.1:8888/new", "--replace")
	write(spec("third"))
	unchanged("--spec", file, "--url", "ftp://invalid/path", "--replace")
	unchanged("--url", "")
	unchanged("--url", api.URL, "--clear-url")
	unchanged("--reference")
	run(true, importArgs("--clear-url")...)
	if read().URL != "" || read().Spec != second.Spec {
		t.Fatal(read())
	}
	run(true, importArgs("--spec", file, "--url", api.URL, "--replace", "--reference")...)
	if read().Spec != file {
		t.Fatal("reference did not preserve original file", read())
	}
	write(spec("live"))
	got = run(true, "--config", out, "list", "image")
	if !strings.Contains(got, "image.live") {
		t.Fatal(got)
	}
	if calls.Load() != 0 {
		t.Fatal("import or discovery invoked a business operation")
	}
	run(true, "--config", out, "call", "image.live")
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	// Retain credential bindings when changing only the destination.
	cfg, e := capability.LoadConfig(out)
	if e != nil {
		t.Fatal(e)
	}
	p := cfg.Providers["image"]
	p.Headers = map[string]string{"Authorization": "Bearer ${keyring:work}"}
	cfg.Providers["image"] = p
	b, _ := json.Marshal(cfg)
	os.WriteFile(out, b, 0600)
	run(true, importArgs("--url", api.URL+"/v2")...)
	if read().Headers["Authorization"] != p.Headers["Authorization"] {
		t.Fatal("credential binding lost")
	}
	// Clearing an override without a usable server fails atomically.
	write(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"paths":{}}`)
	unchanged("--clear-url")
}

func TestOpenAPIFirstImportAndRemoteRelativeServers(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	var business atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/defs/api.json" {
			fmt.Fprint(w, `{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"servers":[{"url":"/business"}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`)
			return
		}
		if r.URL.Path != "/business/read" {
			t.Error("wrong business path", r.URL.Path)
		}
		business.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	// localhost is HTTP with a domain, not the old literal-loopback exception.
	source := strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + "/defs/api.json"
	for _, reference := range []bool{false, true} {
		out := filepath.Join(dir, fmt.Sprintf("%t.json", reference))
		run := func(ok bool, args ...string) string {
			t.Helper()
			c := NewCommand()
			var b bytes.Buffer
			c.SetOut(&b)
			c.SetErr(&b)
			c.SetArgs(args)
			e := c.Execute()
			if (e == nil) != ok {
				t.Fatalf("%v %v %s", args, e, b.String())
			}
			return b.String()
		}
		run(false, "import", "image", "--type=openapi", "--url", server.URL, "--out", out)
		args := []string{"import", "image", "--type=openapi", "--spec", source, "--out", out}
		if reference {
			args = append(args, "--reference")
		}
		run(true, args...)
		cfg, e := capability.LoadConfig(out)
		if e != nil {
			t.Fatal(e)
		}
		p := cfg.Providers["image"]
		if p.URL != "" || (!reference && p.SpecBaseURL != source) || (reference && p.SpecBaseURL != "") {
			t.Fatal(p)
		}
		if reference && p.Spec != source {
			t.Fatal(p)
		}
		run(true, "--config", out, "call", "image.read")
		run(true, "--config", out, "call", "image", "/read", "-X", "GET")
	}
	if business.Load() != 4 {
		t.Fatal(business.Load())
	}
	missing := filepath.Join(dir, "missing.json")
	os.WriteFile(missing, []byte(`{"openapi":"3.0.3","info":{"title":"x","version":"1"},"paths":{}}`), 0600)
	cmd := NewCommand()
	var b bytes.Buffer
	cmd.SetOut(&b)
	cmd.SetErr(&b)
	cmd.SetArgs([]string{"import", "image", "--type=openapi", "--spec", missing, "--out", filepath.Join(dir, "no.json")})
	if e := cmd.Execute(); e == nil || !strings.Contains(b.String(), "--url") {
		t.Fatal(e, b.String())
	}
}
