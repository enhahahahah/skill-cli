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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

func taskTestLimits() taskqueue.Options {
	return taskqueue.Options{Workers: 1, Queue: 4, Records: 8, QueuedBytes: 8192, ResultBytes: 1 << 20, MaxResultBytes: 1 << 16, TTL: time.Hour, Timeout: time.Minute}
}

func TestTaskRecoveryHandlesSurviveBoundedAndFailedOutput(t *testing.T) {
	const id = "task_0123456789abcdef0123456789abcdef_0123456789abcdef0123456789abcdef"
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	o := &options{maxBytes: 8192, maxOutputBytes: 256, taskRecoveryID: id, invocationAttempted: true, storeResult: true, pretty: true}
	raw, e := captureOutput(t, o, map[string]any{"id": id, "state": "queued", "generation": 1}, nil)
	if e == nil || len(raw) > 256 || !bytes.Contains(raw, []byte(id)) || !bytes.Contains(raw, []byte("result_")) {
		t.Fatal("new recovery handles discarded", string(raw), e)
	}
	o.storeResult = false
	o.selectPaths = []string{"/missing"}
	raw, e = captureOutput(t, o, map[string]any{"id": id}, nil)
	if e == nil || !bytes.Contains(raw, []byte(id)) {
		t.Fatal("selection failure lost task ID", string(raw), e)
	}
	o.selectPaths = nil
	o.outputFile = filepath.Join(t.TempDir(), "race.json")
	if e = os.WriteFile(o.outputFile, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	raw, e = captureOutput(t, o, map[string]any{"id": id}, nil)
	if e == nil || !bytes.Contains(raw, []byte(id)) {
		t.Fatal("file failure lost task ID", string(raw), e)
	}
}
func TestTaskGatewayAuthBeforeAdmissionAndStrictWait(t *testing.T) {
	var acquisitions atomic.Int32
	jobs, e := taskqueue.New(taskTestLimits(), func() (taskqueue.Lease, error) {
		acquisitions.Add(1)
		return nil, capability.InvalidArgument("no execution expected")
	})
	if e != nil {
		t.Fatal(e)
	}
	defer jobs.Close()
	token := strings.Repeat("t", 32)
	var host string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taskHTTPHandler(jobs, &options{maxBytes: 1 << 16}, token, host).ServeHTTP(w, r)
	}))
	defer server.Close()
	host = strings.TrimPrefix(server.URL, "http://")
	for _, kind := range []string{"missing_token", "origin", "wrong_host", "unknown_field", "overflow_wait"} {
		body := `{"action":"start","request":{"action":"call","target":"p.work"}}`
		if kind == "unknown_field" {
			body = `{"action":"start","request":{"action":"call"},"secret":"must reject"}`
		}
		if kind == "overflow_wait" {
			body = `{"action":"wait","id":"task_any","wait_ms":9223372036854775807}`
		}
		req, _ := http.NewRequest("POST", server.URL, strings.NewReader(body))
		if kind != "missing_token" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if kind == "origin" {
			req.Header.Set("Origin", "https://example.com")
		}
		if kind == "wrong_host" {
			req.Host = "foreign"
		}
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Fatal(kind, resp.StatusCode)
		}
	}
	if acquisitions.Load() != 0 {
		t.Fatal("unauthorized/malformed admission", acquisitions.Load())
	}
}
func TestTaskGenerationLeaseSurvivesReload(t *testing.T) {
	entered := make(chan struct{})
	allow := make(chan struct{})
	var oldCalls, newCalls atomic.Int32
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldCalls.Add(1)
		if r.URL.Path == "/first" {
			close(entered)
			<-allow
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"source":"old"}`)
	}))
	defer old.Close()
	fresh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"source":"new"}`)
	}))
	defer fresh.Close()
	holder := newGatewayRuntime(capability.New(capability.Config{Providers: map[string]capability.ProviderConfig{"rest": {Type: "http", URL: old.URL}}}, 1<<16))
	defer holder.Close()
	jobs, e := taskqueue.New(taskTestLimits(), func() (taskqueue.Lease, error) { return holder.acquire() })
	if e != nil {
		t.Fatal(e)
	}
	holder.tasks = jobs
	first, e := jobs.Start(capability.Request{Action: "request", Target: "rest", Method: "POST", Path: "/first"})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	second, e := jobs.Start(capability.Request{Action: "request", Target: "rest", Method: "POST", Path: "/second"})
	if e != nil {
		t.Fatal(e)
	}
	previous := holder.current
	if _, e = holder.replace(capability.New(capability.Config{Providers: map[string]capability.ProviderConfig{"rest": {Type: "http", URL: fresh.URL}}}, 1<<16)); e != nil {
		t.Fatal(e)
	}
	select {
	case <-previous.done:
		t.Fatal("queued generation closed before work")
	default:
	}
	close(allow)
	for _, id := range []string{first.ID, second.ID} {
		got, e := jobs.Wait(context.Background(), id, time.Second)
		if e != nil || got.Task.Generation != 1 || !bytes.Contains(got.Result, []byte(`"old"`)) {
			t.Fatal(got, e)
		}
	}
	third, e := jobs.Start(capability.Request{Action: "request", Target: "rest", Method: "POST", Path: "/third"})
	if e != nil {
		t.Fatal(e)
	}
	got, e := jobs.Wait(context.Background(), third.ID, time.Second)
	if e != nil || got.Task.Generation != 2 || !bytes.Contains(got.Result, []byte(`"new"`)) {
		t.Fatal(got, e)
	}
	if oldCalls.Load() != 2 || newCalls.Load() != 1 {
		t.Fatal("replay or retargeted request", oldCalls.Load(), newCalls.Load())
	}
	select {
	case <-previous.done:
	case <-time.After(time.Second):
		t.Fatal("retired generation lease leaked")
	}
	encoded, _ := json.Marshal(got.Task)
	if bytes.Contains(encoded, []byte(fresh.URL)) {
		t.Fatal("task metadata leaked provider address")
	}
}
