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
)

func TestReviewTransferTruncatedMutationNeverPublishesOrReplays(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: 100\r\nConnection: close\r\n\r\npartial")
		buf.Flush()
		conn.Close()
	}))
	defer server.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "providers.json")
	raw, _ := json.Marshal(map[string]any{"providers": map[string]any{"api": map[string]any{"type": "http", "url": server.URL}}})
	os.WriteFile(cfg, raw, 0600)
	target := filepath.Join(dir, "download.bin")
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--config", cfg, "call", "api", "/mutation", "-X", "POST", "--output", target})
	err := cmd.Execute()
	if err == nil || calls.Load() != 1 || !strings.Contains(out.String(), "TRANSFER_OUTCOME_UNKNOWN") || !strings.Contains(out.String(), `"failure_reason":"response_incomplete"`) {
		t.Fatal("mutation replayed or truncation ignored", out.String(), err, calls.Load())
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("partial download published", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".skill-cli-transfer-*"))
	if len(matches) != 0 {
		t.Fatal("staging not cleaned", matches)
	}
}
func TestReviewTransferRacedTargetPreservedAfterExecution(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	target := filepath.Join(dir, "download.bin")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
			t.Error(err)
		}
		w.Write([]byte("complete payload"))
	}))
	defer server.Close()
	cfg := filepath.Join(dir, "providers.json")
	raw, _ := json.Marshal(map[string]any{"providers": map[string]any{"api": map[string]any{"type": "http", "url": server.URL}}})
	os.WriteFile(cfg, raw, 0600)
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--config", cfg, "call", "api", "/file", "-X", "GET", "--output", target})
	err := cmd.Execute()
	b, _ := os.ReadFile(target)
	if err == nil || calls.Load() != 1 || string(b) != "keep" || !strings.Contains(out.String(), "TRANSFER_PUBLISH_FAILED") {
		t.Fatal(out.String(), err, string(b), calls.Load())
	}
}
func TestReviewTransferPathRejectionBeforeKeyringAccess(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	dir := t.TempDir()
	cfg := filepath.Join(dir, "providers.json")
	raw := `{"credentials":{"private":{"source":"keyring"}},"providers":{"api":{"type":"http","url":"https://example.com/base","bearer_credential":"private"}}}`
	os.WriteFile(cfg, []byte(raw), 0600)
	cmd := newCommandWithStore(introspectionStore{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--config", cfg, "call", "api", "https://foreign.example/upload", "-X", "POST", "--output", filepath.Join(dir, "file.bin")})
	if err := cmd.Execute(); err == nil {
		t.Fatal("foreign path accepted", out.String())
	}
}
