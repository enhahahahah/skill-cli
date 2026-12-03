package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTraceExcludesErrorTextAndTarget(t *testing.T) {
	var out bytes.Buffer
	writeTrace(&out, hostutil.NewRequestID(), "call", time.Millisecond, capability.InvalidArgument("secret-value"))
	var v map[string]any
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v) != 4 || v["code"] != "INVALID_ARGUMENT" || strings.Contains(out.String(), "secret") {
		t.Fatal(out.String())
	}
}
func TestStatsGatewayRequiresAuthentication(t *testing.T) {
	r := capability.New(capability.Config{}, 4096)
	defer r.Close()
	token := strings.Repeat("x", 32)
	opts := &options{maxBytes: 4096, timeout: time.Second}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { gatewayHandler(r, opts, token, q.Host).ServeHTTP(w, q) }))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/invoke", "application/json", strings.NewReader(`{"action":"stats"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal(resp.StatusCode)
	}
	t.Setenv("TRACE_TEST_GATEWAY", token)
	opts.gateway = srv.URL
	opts.tokenEnv = "TRACE_TEST_GATEWAY"
	if _, err = remote(context.Background(), opts, capability.Request{Action: "stats"}); err != nil {
		t.Fatal(err)
	}
}

func TestTraceBoundsUntrustedFaultCode(t *testing.T) {
	var out bytes.Buffer
	writeTrace(&out, "id", "call", time.Second, capability.NewFault(strings.Repeat("secret", 10000), "", "", nil))
	if strings.Contains(out.String(), "secret") || out.Len() > 256 {
		t.Fatal("unbounded untrusted code")
	}
	if !strings.Contains(out.String(), "UPSTREAM_ERROR") {
		t.Fatal(out.String())
	}
}

func TestTraceCommandSeparatesStreamsAndPropagatesID(t *testing.T) {
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("X-Skill-CLI-Request-ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"done":true}`))
	}))
	defer server.Close()
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(file, []byte(`{"providers":{"test":{"type":"http","url":"`+server.URL+`"}}}`), 0600)
	c := NewCommand()
	var out, diag bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&diag)
	c.SetArgs([]string{"--config", file, "--trace", "call", "test", "/resource", "-X", "GET"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result["ok"] != true {
		t.Fatal(out.String(), err)
	}
	var event map[string]any
	if err := json.Unmarshal(diag.Bytes(), &event); err != nil {
		t.Fatal(diag.String(), err)
	}
	if len(seen) != 32 || event["request_id"] != seen || event["code"] != "OK" {
		t.Fatal(event, seen)
	}
}
