package capability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

const pollTestSpec = `{
  "openapi":"3.0.3",
  "info":{"title":"Jobs","version":"1"},
  "paths":{
    "/jobs":{"post":{"operationId":"submit","responses":{"202":{"description":"accepted"}}}},
    "/jobs/{id}":{"get":{"operationId":"status","parameters":[{
      "in":"path","name":"id","required":true,"schema":{"type":"string"}
    }],"responses":{"200":{"description":"status"}}}},
    "/retry":{"post":{"operationId":"retry","responses":{"202":{"description":"accepted"}}}}
  }
}`

func testManagedPoll(t *testing.T, server string, policy ExecutionPolicy, allow []string) *Runtime {
	t.Helper()
	spec := filepath.Join(t.TempDir(), "jobs.json")
	if err := os.WriteFile(spec, []byte(pollTestSpec), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := New(Config{Providers: map[string]ProviderConfig{"jobs": {
		Type: "openapi", URL: server, Spec: spec, Allow: allow,
		Execution: map[string]ExecutionPolicy{"submit": policy},
	}}}, 4096)
	t.Cleanup(func() { runtime.Close() })
	return runtime
}

func pollPolicy() ExecutionPolicy {
	return ExecutionPolicy{TotalTimeout: "5s", Poll: &ExecutionPoll{
		Operation: "status", Argument: "id", TaskIDPointer: "/data/task/id", StatusPointer: "/status",
		Success: []string{"done"}, Failure: []string{"failed"}, Interval: "100ms",
	}}
}

func TestManagedPollSubmitsOnceAndRecoversReadFailures(t *testing.T) {
	var submissions, reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/jobs":
			submissions.Add(1)
			w.WriteHeader(202)
			fmt.Fprint(w, `{"data":{"task":{"id":"task #1"}},"poll_url":"https://unused.invalid/status"}`)
		case req.Method == http.MethodGet && req.URL.EscapedPath() == "/jobs/task%20%231":
			switch reads.Add(1) {
			case 1:
				w.WriteHeader(503)
			case 2:
				w.Header().Set("Content-Length", "100")
				fmt.Fprint(w, `{"status":`)
			case 3:
				fmt.Fprint(w, `{"status":"running"}`)
			default:
				fmt.Fprint(w, `{"status":"done","score":9007199254740993}`)
			}
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	runtime := testManagedPoll(t, server.URL, pollPolicy(), nil)
	ctx := WithArtifactDirectory(context.Background(), t.TempDir())
	value, err := runtime.Execute(ctx, Request{Action: "call", Target: "jobs.submit"})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExecutionPollResult)
	if result.State != "succeeded" || result.UpstreamTaskID != "task #1" || result.Result == nil ||
		result.Result.Body.(map[string]any)["score"] != json.Number("9007199254740993") ||
		submissions.Load() != 1 || reads.Load() != 4 {
		t.Fatalf("result=%+v submissions=%d reads=%d", result, submissions.Load(), reads.Load())
	}
}

func TestManagedPollReportsKnownAndUnknownOutcomes(t *testing.T) {
	tests := []struct {
		name, submission, expectedTaskID, status, code, state string
		wantReads                                             int32
	}{
		{name: "task failure", submission: "job-1", expectedTaskID: "job-1", status: `{"status":"failed"}`, code: "UPSTREAM_TASK_FAILED", state: "failed", wantReads: 1},
		{name: "invalid status", submission: "job-1", expectedTaskID: "job-1", status: `{"status":false}`, code: "POLL_RESPONSE_INVALID", state: "running", wantReads: 1},
		{name: "unsafe path parameter", submission: "job/other", expectedTaskID: "job/other", code: "POLL_ARGUMENT_INVALID", state: "running"},
		{name: "no ID", submission: "", code: "EXECUTION_OUTCOME_UNKNOWN", state: "outcome_unknown"},
		{name: "deadline", submission: "job-1", expectedTaskID: "job-1", code: "TIMEOUT", state: "running"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var submissions, reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					submissions.Add(1)
					if tc.code == "TIMEOUT" {
						w.Header().Set("Retry-After", "86400")
					}
					w.WriteHeader(202)
					fmt.Fprintf(w, `{"data":{"task":{"id":%q}}}`, tc.submission)
					return
				}
				reads.Add(1)
				fmt.Fprint(w, tc.status)
			}))
			defer server.Close()
			policy := pollPolicy()
			if tc.code == "TIMEOUT" {
				policy.TotalTimeout = "500ms"
			}
			runtime := testManagedPoll(t, server.URL, policy, nil)
			ctx := WithArtifactDirectory(context.Background(), t.TempDir())
			value, err := runtime.Execute(ctx, Request{Action: "call", Target: "jobs.submit"})
			if err == nil {
				t.Fatal("expected error", value)
			}
			code, _ := ErrorDetails(err)
			result, ok := value.(ExecutionPollResult)
			id, _ := result.UpstreamTaskID.(string)
			if code != tc.code || !ok || result.State != tc.state || id != tc.expectedTaskID ||
				submissions.Load() != 1 || reads.Load() != tc.wantReads {
				t.Fatalf("code=%s error=%v result=%+v submissions=%d reads=%d", code, err, value, submissions.Load(), reads.Load())
			}
			if tc.code == "TIMEOUT" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected context deadline, got %v", err)
			}
		})
	}
}

func TestManagedPollRejectsUnsafeTargetBeforeSubmit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		operation string
		allow     []string
	}{
		{name: "denied", operation: "status", allow: []string{"submit"}},
		{name: "mutation", operation: "retry"},
		{name: "unknown", operation: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var submissions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				submissions.Add(1)
				w.WriteHeader(500)
			}))
			defer server.Close()
			policy := pollPolicy()
			policy.Poll.Operation = tc.operation
			runtime := testManagedPoll(t, server.URL, policy, tc.allow)
			ctx := WithArtifactDirectory(context.Background(), t.TempDir())
			_, err := runtime.Execute(ctx, Request{Action: "call", Target: "jobs.submit"})
			if err == nil || submissions.Load() != 0 {
				t.Fatalf("invalid target reached upstream: error=%v calls=%d", err, submissions.Load())
			}
		})
	}
}

func TestPollRetryAfter(t *testing.T) {
	if delay := pollRetryAfter("2"); delay != 2*time.Second {
		t.Fatalf("seconds delay = %s", delay)
	}
	if delay := pollRetryAfter(time.Now().UTC().Add(10 * time.Second).Format(http.TimeFormat)); delay < 8*time.Second || delay > 10*time.Second {
		t.Fatalf("date delay = %s", delay)
	}
	if delay := pollRetryAfter("invalid"); delay != 0 {
		t.Fatalf("invalid delay = %s", delay)
	}
}
