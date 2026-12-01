package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

type reviewTaskLease struct{ calls, releases atomic.Int32 }

func (l *reviewTaskLease) Execute(context.Context, capability.Request) (any, error) {
	l.calls.Add(1)
	return map[string]any{"value": 7}, nil
}
func (l *reviewTaskLease) Release()           { l.releases.Add(1) }
func (l *reviewTaskLease) Generation() uint64 { return 1 }

func TestReviewTaskHTTPAuthorizesBeforeLeaseOrInvocation(t *testing.T) {
	lease := &reviewTaskLease{}
	var acquired atomic.Int32
	manager, err := taskqueue.New(taskqueue.Options{Workers: 1, Queue: 1, Records: 2, QueuedBytes: 4096, ResultBytes: 4096, MaxResultBytes: 4096, TTL: time.Hour, Timeout: time.Second}, func() (taskqueue.Lease, error) { acquired.Add(1); return lease, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	const host = "127.0.0.1:7331"
	token := strings.Repeat("x", 32)
	handler := taskHTTPHandler(manager, &options{maxBytes: 4096}, token, host)
	body := `{"action":"start","request":{"action":"call","target":"demo.echo"}}`
	for _, bad := range []string{"host", "origin", "method", "auth", "json"} {
		request := httptest.NewRequest("POST", "http://"+host+"/v1/tasks", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		want := 403
		switch bad {
		case "host":
			request.Host = "evil.example"
		case "origin":
			request.Header.Set("Origin", "https://evil.example")
		case "method":
			request.Method = "GET"
			want = 405
		case "auth":
			request.Header.Set("Authorization", "Bearer invalid")
			want = 401
		case "json":
			request = httptest.NewRequest("POST", "http://"+host+"/v1/tasks", strings.NewReader(`{"action":"start","request":{"action":"call","unexpected":"private"}}`))
			request.Header.Set("Authorization", "Bearer "+token)
			want = 400
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		if out.Code != want || acquired.Load() != 0 || lease.calls.Load() != 0 {
			t.Fatal("invalid task request accepted", bad, out.Code, acquired.Load(), out.Body.String())
		}
	}
	request := httptest.NewRequest("POST", "http://"+host+"/v1/tasks", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Skill-CLI-Request-ID", "invalid-private-value")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, request)
	var response struct {
		OK   bool               `json:"ok"`
		Data taskqueue.Snapshot `json:"data"`
	}
	if json.Unmarshal(out.Body.Bytes(), &response) != nil || out.Code != 202 || !response.OK || len(response.Data.RequestID) != 32 || strings.Contains(out.Body.String(), "invalid-private-value") {
		t.Fatal(out.Code, out.Body.String())
	}
	completion, err := manager.Wait(context.Background(), response.Data.ID, time.Second)
	if err != nil || completion.Task.State != "succeeded" || lease.calls.Load() != 1 || acquired.Load() != 1 {
		t.Fatal(completion, err)
	}
	manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.WaitStopped(ctx); err != nil {
		t.Fatal(err)
	}
	if lease.releases.Load() != 1 {
		t.Fatal("lease retained after task completion")
	}
}

func TestReviewGatewayShutdownDeadlineIncludesUncooperativeGeneration(t *testing.T) {
	generation := &runtimeGeneration{closing: true, done: make(chan struct{}), users: 1}
	holder := &gatewayRuntime{current: generation, generations: []*runtimeGeneration{generation}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { holder.close(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		close(generation.done)
		<-done
		t.Fatal("generation wait bypassed the shutdown deadline")
	}
	close(generation.done)
	if _, err := holder.acquire(); err == nil {
		t.Fatal("closed gateway accepted another generation lease")
	}
}
