package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func TestStreamDefaultLeavesCallWithoutTotalDeadline(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		c := &cobra.Command{}
		c.SetContext(context.Background())
		flags := addStreamFlags(c)
		o := &options{}
		c.Flags().DurationVar(&o.timeout, "timeout", 30*time.Second, "")
		if err := c.Flags().Set("no-buffer", "true"); err != nil {
			t.Fatal(err)
		}
		if explicit {
			if err := c.Flags().Set("timeout", "2m"); err != nil {
				t.Fatal(err)
			}
		}
		s, err := flags.begin(c, o)
		if err != nil {
			t.Fatal(err)
		}
		total, hasTotal := s.ctx.Deadline()
		startup, cancel := s.startupContext()
		startupDeadline, hasStartup := startup.Deadline()
		cancel()
		s.cancel()
		if hasTotal != explicit || !hasStartup || startupDeadline.Sub(s.start) != 30*time.Second || explicit && total.Sub(s.start) != 2*time.Minute {
			t.Fatalf("explicit %v, total duration %s (%v), startup duration %s (%v)", explicit, total.Sub(s.start), hasTotal, startupDeadline.Sub(s.start), hasStartup)
		}
	}
}

func TestStreamIncompatibleFlagsUseStderrBeforeAnyRequest(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	for _, flags := range [][]string{
		{"--pretty"}, {"--select", "/body"}, {"--dry-run"}, {"--store-result"}, {"--paginate"},
		{"--timeout", "0s"}, {"--idle-timeout", "0s"}, {"--stream-format", "json"},
		{"--invocation-id="}, {"--approval-credential="},
	} {
		c := NewCommand()
		var out, diagnostic bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&diagnostic)
		c.SetArgs(append([]string{"call", server.URL, "-N"}, flags...))
		err := c.Execute()
		var envelope capability.Envelope
		if err == nil || out.Len() != 0 || json.Unmarshal(diagnostic.Bytes(), &envelope) != nil || envelope.OK || envelope.Code != "INVALID_ARGUMENT" {
			t.Fatalf("flags %v, stdout %q, stderr %q, err %v", flags, out.String(), diagnostic.String(), err)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("invalid options made %d requests", requests.Load())
	}
}

func TestStreamAcceptsOpenAPIAndRawFileUploads(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	want := []byte{0, 128, 255, '\n'}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, want) || r.Method != "PUT" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("unexpected upload: %s %v %q %v", r.Method, r.Header, body, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: completed\ndata: uploaded\n\n")
	}))
	defer server.Close()
	dir := t.TempDir()
	spec := filepath.Join(dir, "jobs.yaml")
	config := filepath.Join(dir, "providers.json")
	source := filepath.Join(dir, "sample.bin")
	for path, data := range map[string][]byte{
		spec: []byte(`openapi: 3.1.0
info: {title: File upload, version: '1'}
paths:
  /upload:
    put:
      operationId: run
      requestBody:
        required: true
        content:
          application/octet-stream: {}
      responses:
        '200':
          description: Upload succeeded
          content:
            text/event-stream: {}
`),
		config: []byte(`{"providers":{"jobs":{"type":"openapi","spec":"jobs.yaml","url":"` + server.URL + `"}}}`),
		source: want,
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"--conf", config, "call", "jobs.run", "--file", "/body=" + source},
		{"call", server.URL + "/upload", "-T", source},
	} {
		c := NewCommand()
		var out, diagnostic bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&diagnostic)
		c.SetArgs(append(args, "-N", "--stream-format", "ndjson"))
		var event capability.SSEEvent
		if err := c.Execute(); err != nil || diagnostic.Len() != 0 || json.Unmarshal(out.Bytes(), &event) != nil || event.Event != "completed" || event.Data != "uploaded" {
			t.Fatalf("stdout %q, stderr %q, err %v", out.String(), diagnostic.String(), err)
		}
	}
	if requests.Load() != 2 {
		t.Fatalf("got %d requests, want 2", requests.Load())
	}
}
