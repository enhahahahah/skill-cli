package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUnifiedCallCurlWireAndCredentialIsolation(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("UNIFIED_CALL_TOKEN", "synthetic-managed-token")
	type received struct {
		method, query, kind, accept, auth string
		body                              []byte
	}
	var got received
	events := make(chan received, 32)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		events <- received{r.Method, r.URL.RawQuery, r.Header.Get("Content-Type"), r.Header.Get("Accept"), r.Header.Get("Authorization"), body}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	os.WriteFile(cfg, []byte(`{"providers":{"api":{"type":"http","url":"`+server.URL+`","headers":{"Authorization":"Bearer ${UNIFIED_CALL_TOKEN}"}}}}`), 0600)
	file := filepath.Join(dir, "input")
	os.WriteFile(file, []byte{0xff, 'a', '\r', '\n', 0, 'b'}, 0600)
	run := func(stdin string, args ...string) (string, error) {
		cmd := NewCommand()
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetArgs(append([]string{"--config", cfg}, args...))
		before := calls.Load()
		err := cmd.Execute()
		if calls.Load() > before {
			got = <-events
		}
		return output.String(), err
	}
	if out, err := run(`{"nested":[1,{"x":true}]}`, "call", "api", "/json", "--json", "@-"); err != nil || got.method != "POST" || got.kind != "application/json" || got.accept != "application/json" || got.auth != "Bearer synthetic-managed-token" || string(got.body) != `{"nested":[1,{"x":true}]}` {
		t.Fatal(out, err, got)
	}
	if out, err := run("", "call", server.URL+"/binary", "--data-binary", "@"+file); err != nil || got.auth != "" || got.kind != "application/x-www-form-urlencoded" || !bytes.Equal(got.body, []byte{0xff, 'a', '\r', '\n', 0, 'b'}) {
		t.Fatal(out, err, got)
	}
	if out, err := run("", "call", "api", "/form", "-d", "@"+file); err != nil || !bytes.Equal(got.body, []byte{0xff, 'a', 'b'}) {
		t.Fatal(out, err, got)
	}
	if out, err := run("", "call", "api", "/search?fixed=1", "-G", "--data-urlencode", "q=汉字 & value", "-d", "tag=a", "-d", "tag=b"); err != nil || got.method != "GET" || len(got.body) != 0 {
		t.Fatal(out, err, got)
	}
	query, _ := url.ParseQuery(got.query)
	if query.Get("q") != "汉字 & value" || query.Get("fixed") != "1" || strings.Join(query["tag"], ",") != "a,b" {
		t.Fatal(got.query)
	}
	if out, err := run("", "call", "api", "/upload", "-T", file); err != nil || got.method != "PUT" || got.kind != "application/octet-stream" || !bytes.Equal(got.body, []byte{0xff, 'a', '\r', '\n', 0, 'b'}) {
		t.Fatal(out, err, got)
	}
	destination := filepath.Join(dir, "response.json")
	if out, err := run("{}", "call", "api", "/json", "--json", "@-", "-H", "Accept: application/custom", "-o", destination); err != nil || got.accept != "application/custom" || !strings.Contains(out, `"saved":true`) {
		t.Fatal(out, err, got)
	}
	body, _ := os.ReadFile(destination)
	if string(body) != `{"ok":true}` {
		t.Fatal(string(body))
	}
	before := calls.Load()
	if out, err := run("", "call", "api", "/dry", "-d", "x=1", "--dry-run", "-o", filepath.Join(dir, "absent")); err != nil || calls.Load() != before || !strings.Contains(out, `"invoked":false`) {
		t.Fatal(out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Fatal("dry-run published file", err)
	}
	for _, args := range [][]string{{"call", "api.typo"}, {"call", "api.typo", "-X", "GET"}, {"call", "api", "/x", "-H", "Authorization: override"}, {"call", "api", "/x", "--expect-contract", "sha256:" + strings.Repeat("0", 64)}, {"call", "api", "/x", "--json", "invalid"}, {"request", "api", "GET", "/x"}, {"plan", "api.foo"}} {
		if _, err := run("", args...); err == nil || calls.Load() != before {
			t.Fatal("invalid or removed form dispatched", args, err, calls.Load())
		}
	}
}

func TestUnifiedCallMultipartAndNoRawAllowlistBypass(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" {
			t.Error(r.Method)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		if r.FormValue("note") != "a=@not-a-file" {
			t.Error("literal multipart value interpreted as local file", r.Form)
		}
		if r.FormValue("title") != "报告" {
			t.Error(r.Form)
		}
		file, _, err := r.FormFile("attachment")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		raw, _ := io.ReadAll(file)
		if string(raw) != "payload" {
			t.Error(string(raw))
		}
		io.WriteString(w, `{}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "data.txt")
	os.WriteFile(file, []byte("payload"), 0600)
	cfg := filepath.Join(dir, "config.json")
	configuration := map[string]any{"providers": map[string]any{"api": map[string]any{"type": "http", "url": server.URL}}}
	raw, _ := json.Marshal(configuration)
	os.WriteFile(cfg, raw, 0600)
	cmd := NewCommand()
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"--config", cfg, "call", "api", "/multi", "-F", "title=报告", "-F", "note=a=@not-a-file", "-F", "attachment=@" + file})
	if err := cmd.Execute(); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	configuration["providers"].(map[string]any)["api"].(map[string]any)["allow"] = []string{"read"}
	raw, _ = json.Marshal(configuration)
	os.WriteFile(cfg, raw, 0600)
	cmd = NewCommand()
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"--config", cfg, "call", "api", "/multi", "-d", "x=1"})
	if err := cmd.Execute(); err == nil || calls.Load() != 1 {
		t.Fatal("allowlist bypass", err, calls.Load())
	}
}
