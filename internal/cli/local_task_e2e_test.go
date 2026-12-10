package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/taskqueue"
)

type nativeTaskProcess struct {
	executable string
	home       string
}

type nativeTaskReceipt struct {
	OK   bool   `json:"ok"`
	Code string `json:"code"`
	Data struct {
		ID                    string          `json:"task_id"`
		State                 string          `json:"state"`
		Result                json.RawMessage `json:"result"`
		CancellationRequested bool            `json:"cancellation_requested"`
	} `json:"data"`
}

func buildNativeTaskCLI(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the actual CLI for process lifecycle tests")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	name := "skill-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	provenanceGo(t, root, []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off"}, "build", "-o", bin, "./cmd/skill-cli")
	return bin
}

func (p nativeTaskProcess) run(t *testing.T, args ...string) (nativeTaskReceipt, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.executable, args...)
	cmd.Dir = p.home
	cmd.Env = append(os.Environ(), "SKILL_CLI_HOME="+p.home, "SKILL_CLI_CACHE_DIR="+p.home, "SKILL_CLI_PROFILE=", "SKILL_CLI_GATEWAY_TOKEN=")
	// A detached worker must not inherit the command's output pipe.
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if ctx.Err() != nil || errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("CLI process failed to exit: %v, %v", ctx.Err(), err)
	}
	var out nativeTaskReceipt
	if decode := json.Unmarshal(raw, &out); decode != nil {
		t.Fatalf("CLI returned no single JSON envelope: %v, %v\nstdout: %s\nstderr: %s", err, decode, raw, &stderr)
	}
	return out, err
}

func nativeTaskOpenAPI(t *testing.T, dir, endpoint string, execution map[string]any, streaming bool) string {
	t.Helper()
	response := map[string]any{"description": "Successful execution"}
	if streaming {
		response["content"] = map[string]any{"text/event-stream": map[string]any{"schema": map[string]string{"type": "string"}}}
	}
	paths := map[string]any{"/generate": map[string]any{"post": map[string]any{
		"operationId": "generate",
		"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
			"type": "object", "required": []string{"prompt"}, "properties": map[string]any{"prompt": map[string]string{"type": "string"}},
		}}}},
		"responses": map[string]any{"200": response},
	}}}
	if execution["poll"] != nil {
		paths["/jobs/{id}"] = map[string]any{"get": map[string]any{
			"operationId": "getJob",
			"parameters":  []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]string{"type": "string"}}},
			"responses":   map[string]any{"200": map[string]string{"description": "Job status"}},
		}}
	}
	spec := map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]string{"title": "Task test API", "version": "1"},
		"paths":   paths,
	}
	provider := map[string]any{"type": "openapi", "url": endpoint, "spec": "spec.json"}
	if execution != nil {
		provider["execution"] = map[string]any{"generate": execution}
	}
	for path, value := range map[string]any{
		"spec.json":      spec,
		"providers.json": map[string]any{"providers": map[string]any{"studio": provider}},
		"args.json":      map[string]any{"body": map[string]string{"prompt": "private-test-input"}},
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "providers.json")
}

func startNativeTask(t *testing.T, p nativeTaskProcess, config string) string {
	t.Helper()
	receipt, err := p.run(t, "--conf", config, "--timeout", "40s", "task", "start", "studio.generate", "--args", "@args.json")
	if err != nil || !receipt.OK || !taskqueue.ValidID(receipt.Data.ID) || receipt.Data.State != "queued" {
		t.Fatalf("unexpected local acceptance: %+v, %v", receipt, err)
	}
	return receipt.Data.ID
}

func waitNativeInvocation(t *testing.T, called <-chan struct{}) {
	t.Helper()
	select {
	case <-called:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not send its request")
	}
}

func nativePollExecution() map[string]any {
	return map[string]any{
		"total_timeout": "5s",
		"poll": map[string]any{
			"operation": "getJob", "task_id_pointer": "/task/id", "argument": "id", "status_pointer": "/task/state",
			"success": []string{"ready"}, "failure": []string{"failed"}, "interval": "100ms",
		},
	}
}

func TestNativeTaskCLIProcessLifecycle(t *testing.T) {
	executable := buildNativeTaskCLI(t)
	t.Run("pending_then_succeeded", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var count atomic.Int32
		var finishOnce sync.Once
		called, finish := make(chan struct{}), make(chan struct{})
		release := func() { finishOnce.Do(func() { close(finish) }) }
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if count.Add(1) == 1 {
				close(called)
			}
			var request map[string]string
			if r.Method != http.MethodPost || r.URL.Path != "/generate" || json.NewDecoder(r.Body).Decode(&request) != nil || request["prompt"] != "private-test-input" {
				t.Errorf("worker sent the wrong request: %s %s, %v", r.Method, r.URL.Path, request)
			}
			select {
			case <-finish:
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"answer":"completed"}`)
			case <-r.Context().Done():
				t.Error("invoking CLI exited and cancelled its worker")
			}
		}))
		defer server.Close()
		defer release()
		id := startNativeTask(t, p, nativeTaskOpenAPI(t, p.home, server.URL, nil, false))
		waitNativeInvocation(t, called)
		pending, err := p.run(t, "task", "wait", id, "--wait-timeout", "40ms")
		if err != nil || !pending.OK || pending.Data.ID != id || pending.Data.State != "running" {
			t.Fatalf("a short wait should report an active task and exit successfully: %+v, %v", pending, err)
		}
		release()
		done, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		if err != nil || !done.OK || done.Data.ID != id || done.Data.State != "succeeded" || !bytes.Contains(done.Data.Result, []byte(`"answer":"completed"`)) {
			t.Fatalf("unexpected result from live worker: %+v, %s, %v", done, done.Data.Result, err)
		}
		if calls := count.Load(); calls != 1 {
			t.Fatalf("expected one paid submission, saw %d", calls)
		}
		if created, err := p.run(t, "config", "profiles", "create", "other"); err != nil || !created.OK {
			t.Fatalf("create profile: %+v, %v", created, err)
		}
		if foreign, err := p.run(t, "--profile", "other", "task", "status", id); err == nil || foreign.OK || bytes.Contains(foreign.Data.Result, []byte("completed")) {
			t.Fatalf("task crossed profile boundary: %+v, %v", foreign, err)
		}
	})
	t.Run("disconnect_does_not_replay", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var count atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		}))
		defer server.Close()
		id := startNativeTask(t, p, nativeTaskOpenAPI(t, p.home, server.URL, nil, false))
		failed, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		if err == nil || failed.OK || failed.Data.ID != id || failed.Data.State != "outcome_unknown" {
			t.Fatalf("an ambiguous disconnect must keep the task ID and unknown outcome: %+v, %v", failed, err)
		}
		seen, err := p.run(t, "task", "status", id)
		if err != nil || !seen.OK || seen.Data.ID != id || seen.Data.State != "outcome_unknown" {
			t.Fatalf("status must report the saved state: %+v, %v", seen, err)
		}
		if calls := count.Load(); calls != 1 {
			t.Fatalf("observing an unknown outcome replayed the request: %d calls", calls)
		}
	})
	t.Run("cancel_dispatched_task_does_not_replay", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var count atomic.Int32
		called, disconnected, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if count.Add(1) != 1 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			close(called)
			select {
			case <-r.Context().Done():
				close(disconnected)
			case <-release:
			}
		}))
		defer server.Close()
		defer close(release)
		id := startNativeTask(t, p, nativeTaskOpenAPI(t, p.home, server.URL, nil, false))
		waitNativeInvocation(t, called)
		cancellation, err := p.run(t, "task", "cancel", id)
		if err != nil || !cancellation.OK || cancellation.Data.ID != id || !cancellation.Data.CancellationRequested {
			t.Fatalf("cancellation was not recorded: %+v, %v", cancellation, err)
		}
		terminal, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		if err == nil || terminal.OK || terminal.Code != "TASK_OUTCOME_UNKNOWN" || terminal.Data.ID != id || terminal.Data.State != "outcome_unknown" || !terminal.Data.CancellationRequested {
			t.Fatalf("a dispatched task cannot confirm external cancellation: %+v, %v", terminal, err)
		}
		waitNativeInvocation(t, disconnected)
		if calls := count.Load(); calls != 1 {
			t.Fatalf("cancel or wait repeated the submitted POST: %d calls", calls)
		}
	})
	t.Run("declared_poll_retries_read_only", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var submits, reads atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/generate":
				submits.Add(1)
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"task":{"id":"job_1"}}`)
			case r.Method == http.MethodGet && r.URL.Path == "/jobs/job_1":
				switch reads.Add(1) {
				case 1:
					w.WriteHeader(http.StatusServiceUnavailable)
				case 2:
					_, _ = io.WriteString(w, `{"task":{"state":"active"}}`)
				default:
					_, _ = io.WriteString(w, `{"task":{"state":"ready","answer":"rendered"}}`)
				}
			default:
				t.Errorf("unexpected polling request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		config := nativeTaskOpenAPI(t, p.home, server.URL, nativePollExecution(), false)
		id := startNativeTask(t, p, config)
		done, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		if err != nil || !done.OK || done.Data.ID != id || done.Data.State != "succeeded" || !bytes.Contains(done.Data.Result, []byte(`"answer":"rendered"`)) {
			t.Fatalf("task did not retain the final poll result: %+v, %s, %v", done, done.Data.Result, err)
		}
		if submits.Load() != 1 || reads.Load() != 3 {
			t.Fatalf("expected one submission and three status reads, got %d and %d", submits.Load(), reads.Load())
		}
	})
	t.Run("forbidden_poll_retains_accepted_upstream_id", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var submits, reads atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/generate":
				submits.Add(1)
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"task":{"id":"job_403"}}`)
			case r.Method == http.MethodGet && r.URL.Path == "/jobs/job_403":
				reads.Add(1)
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"private":"internal-failure-detail"}`)
			default:
				t.Errorf("unexpected polling request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		config := nativeTaskOpenAPI(t, p.home, server.URL, nativePollExecution(), false)
		id := startNativeTask(t, p, config)
		unknown, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		var result struct {
			UpstreamTaskID string `json:"upstream_task_id"`
		}
		decodeErr := json.Unmarshal(unknown.Data.Result, &result)
		if err == nil || unknown.OK || unknown.Code != "TASK_OUTCOME_UNKNOWN" || unknown.Data.ID != id || unknown.Data.State != "outcome_unknown" || decodeErr != nil || result.UpstreamTaskID != "job_403" {
			t.Fatalf("the accepted upstream ID was lost: %+v, %s, %v, %v", unknown, unknown.Data.Result, err, decodeErr)
		}
		if bytes.Contains(unknown.Data.Result, []byte("internal-failure-detail")) {
			t.Fatal("the upstream error body was retained in the result")
		}
		if submits.Load() != 1 || reads.Load() != 1 {
			t.Fatalf("expected one submission and one status read, got %d and %d", submits.Load(), reads.Load())
		}
	})
	t.Run("managed_stream_call_and_task", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var count atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			if r.Method != http.MethodPost || r.URL.Path != "/generate" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				t.Errorf("expected managed SSE request, got %s %s %q", r.Method, r.URL.Path, r.Header.Get("Accept"))
			}
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ": heartbeat\n\ndata:\n\ndata: {\"data\":{\"status\":1,\"audio\":\"deadbeef\"}}\n\n")
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, "data: {\"data\":{\"status\":2,\"audio\":\"49443304000000000000\"},\"extra_info\":{\"audio_size\":10}}\n\n")
		}))
		defer server.Close()
		config := nativeTaskOpenAPI(t, p.home, server.URL, map[string]any{
			"response_header_timeout": "2s", "event_idle_timeout": "2s", "total_timeout": "5s",
			"complete_when": map[string]any{"pointer": "/data/status", "equals": 2},
			"save":          map[string]string{"pointer": "/data/audio", "encoding": "hex", "format": "mp3", "size_pointer": "/extra_info/audio_size"},
		}, true)
		checkArtifact := func(t *testing.T, value json.RawMessage) {
			t.Helper()
			var artifact struct {
				Path   string `json:"path"`
				Format string `json:"format"`
				Bytes  int    `json:"bytes"`
			}
			if err := json.Unmarshal(value, &artifact); err != nil || artifact.Format != "mp3" || artifact.Bytes != 10 || !filepath.IsAbs(artifact.Path) {
				t.Fatalf("invalid artifact response %s: %v", value, err)
			}
			media, err := os.ReadFile(artifact.Path)
			if err != nil || !bytes.Equal(media, []byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 0}) {
				t.Fatalf("expected terminal media only: %x, %v", media, err)
			}
		}
		id := startNativeTask(t, p, config)
		done, err := p.run(t, "task", "wait", id, "--follow", "--wait-timeout", "100ms")
		if err != nil || !done.OK || done.Data.ID != id || done.Data.State != "succeeded" {
			t.Fatalf("managed SSE task failed: %+v, %v", done, err)
		}
		checkArtifact(t, done.Data.Result)
		cmd := exec.Command(executable, "--conf", config, "call", "studio.generate", "--args", "@args.json")
		cmd.Dir = p.home
		cmd.Env = append(os.Environ(), "SKILL_CLI_HOME="+p.home, "SKILL_CLI_PROFILE=")
		raw, err := cmd.Output()
		var call struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err != nil || json.Unmarshal(raw, &call) != nil || !call.OK {
			t.Fatalf("managed SSE call failed: %s, %v", raw, err)
		}
		checkArtifact(t, call.Data)
		if calls := count.Load(); calls != 2 {
			t.Fatalf("expected one request per entry point, saw %d", calls)
		}
	})
	t.Run("incomplete_stream_has_no_artifact", func(t *testing.T) {
		p := nativeTaskProcess{executable: executable, home: t.TempDir()}
		var count atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"data\":{\"status\":1,\"audio\":\"deadbeef\"}}\n\n")
		}))
		defer server.Close()
		config := nativeTaskOpenAPI(t, p.home, server.URL, map[string]any{
			"complete_when": map[string]any{"pointer": "/data/status", "equals": 2},
			"save":          map[string]string{"pointer": "/data/audio", "encoding": "hex", "format": "mp3"},
		}, true)
		if incomplete, err := p.run(t, "--conf", config, "call", "studio.generate", "--args", "@args.json"); err == nil || incomplete.OK {
			t.Fatalf("a stream without a terminal event cannot succeed: %+v, %v", incomplete, err)
		}
		if err := filepath.WalkDir(p.home, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && filepath.Ext(path) == ".mp3" {
				t.Errorf("incomplete stream published %s", path)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if calls := count.Load(); calls != 1 {
			t.Fatalf("incomplete stream repeated its POST or failed before testing it: %d calls", calls)
		}
	})
	t.Run("help", func(t *testing.T) {
		cmd := exec.Command(executable, "task", "start", "--help")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "task start") {
			t.Fatalf("task help: %v, %s", err, out)
		}
	})
}
