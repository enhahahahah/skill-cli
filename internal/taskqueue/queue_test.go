package taskqueue

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type testLease struct {
	execute  func(context.Context, capability.Request) (any, error)
	released *atomic.Int32
}

func (l *testLease) Execute(c context.Context, r capability.Request) (any, error) {
	return l.execute(c, r)
}
func (l *testLease) Generation() uint64 { return 7 }
func (l *testLease) Release()           { l.released.Add(1) }
func testOptions() Options {
	return Options{Workers: 1, Queue: 2, Records: 8, QueuedBytes: 4096, ResultBytes: 8192, MaxResultBytes: 4096, TTL: time.Hour, Timeout: time.Minute}
}
func newTestQueue(t *testing.T, o Options, fn func(context.Context, capability.Request) (any, error)) (*Manager, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var acquired, released atomic.Int32
	m, e := New(o, func() (Lease, error) { acquired.Add(1); return &testLease{execute: fn, released: &released}, nil })
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := m.WaitStopped(ctx); e != nil {
			t.Error("workers did not stop", e)
		}
	})
	return m, &acquired, &released
}
func taskCode(e error) string { code, _ := capability.ErrorDetails(e); return code }
func TestQueueSaturationQueuedCancellationAndNoReplay(t *testing.T) {
	entered := make(chan struct{})
	allow := make(chan struct{})
	var calls atomic.Int32
	o := testOptions()
	o.Queue = 1
	m, acquired, released := newTestQueue(t, o, func(ctx context.Context, r capability.Request) (any, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-allow:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return r.Args, nil
	})
	first, e := m.Start(capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	second, e := m.Start(capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Start(capability.Request{Action: "call", Target: "p.work"}); taskCode(e) != "TASK_QUEUE_FULL" || acquired.Load() != 2 {
		t.Fatal("saturated queue acquired work", e, acquired.Load())
	}
	cancelled, e := m.Cancel(second.ID)
	if e != nil || cancelled.State != "cancelled" || cancelled.InvocationAttempted || released.Load() != 1 {
		t.Fatal(cancelled, e, released.Load())
	}
	if _, e = m.Wait(context.Background(), second.ID, time.Second); taskCode(e) != "CANCELLED" {
		t.Fatal("queued cancellation outcome", e)
	}
	args := map[string]any{"value": "original"}
	third, e := m.Start(capability.Request{Action: "call", Target: "p.work", Args: args})
	if e != nil {
		t.Fatal(e)
	}
	args["value"] = "mutated"
	close(allow)
	if _, e = m.Wait(context.Background(), first.ID, time.Second); e != nil {
		t.Fatal(e)
	}
	got, e := m.Wait(context.Background(), third.ID, time.Second)
	if e != nil || string(got.Result) != `{"value":"original"}` || calls.Load() != 2 {
		t.Fatal(string(got.Result), e, calls.Load())
	}
}
func TestDetachedTraceErrorIntegrityWaitDoesNotCancel(t *testing.T) {
	type arbitraryKey struct{}
	entered := make(chan struct{})
	allow := make(chan struct{})
	var calls atomic.Int32
	requestID := strings.Repeat("a", 32)
	ctx, cancel := context.WithCancel(context.WithValue(hostutil.WithRequestID(context.Background(), requestID), arbitraryKey{}, "private-http-context"))
	m, _, _ := newTestQueue(t, testOptions(), func(ctx context.Context, r capability.Request) (any, error) {
		calls.Add(1)
		if hostutil.RequestID(ctx) != requestID {
			t.Error("trace not retained")
		}
		if ctx.Value(arbitraryKey{}) != nil {
			t.Error("arbitrary HTTP context inherited")
		}
		close(entered)
		select {
		case <-allow:
		case <-ctx.Done():
			t.Error("HTTP caller cancellation escaped into job")
		}
		return map[string]any{"n": json.Number("9007199254740993")}, capability.NewFault("TOOL_ERROR", "format invalid", "use digits string", nil)
	})
	task, e := m.StartWithContext(ctx, capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	cancel()
	if _, e = m.Wait(context.Background(), task.ID, 5*time.Millisecond); taskCode(e) != "TASK_PENDING" {
		t.Fatal(e)
	}
	status, _ := m.Status(task.ID)
	if status.StopRequested || status.RequestID != requestID {
		t.Fatal(status)
	}
	close(allow)
	got, e := m.Wait(context.Background(), task.ID, time.Second)
	if taskCode(e) != "TOOL_ERROR" || got.Task.State != "failed" || !strings.Contains(string(got.Result), "9007199254740993") || calls.Load() != 1 {
		t.Fatal(got, e)
	}
}
func TestCancellationDeadlineAndWorkerBound(t *testing.T) {
	entered := make(chan struct{})
	allow := make(chan struct{})
	var calls atomic.Int32
	o := testOptions()
	o.Timeout = time.Second
	m, _, released := newTestQueue(t, o, func(ctx context.Context, r capability.Request) (any, error) {
		calls.Add(1)
		close(entered)
		<-allow
		return nil, ctx.Err()
	})
	first, e := m.Start(capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	second, e := m.Start(capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Cancel(first.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Wait(context.Background(), second.ID, 1500*time.Millisecond); taskCode(e) != "TIMEOUT" {
		t.Fatal("queued deadline did not expire", e)
	}
	if calls.Load() != 1 {
		t.Fatal("uncooperative worker replaced", calls.Load())
	}
	start := time.Now()
	m.Close()
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("Close blocked on uncooperative provider")
	}
	close(allow)
	got, e := m.Wait(context.Background(), first.ID, time.Second)
	if !errors.Is(e, context.Canceled) && taskCode(e) != "CANCELLED" {
		t.Fatal(e)
	}
	if got.Task.State != "unknown" {
		t.Fatal(got.Task)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = m.WaitStopped(ctx); e != nil || released.Load() != 2 {
		t.Fatal("lease leak", e, released.Load())
	}
}
func TestTaskMemoryBudgetExpiryAndRestartUnknown(t *testing.T) {
	var clock sync.Mutex
	now := time.Now()
	o := testOptions()
	o.TTL = time.Second
	o.MaxResultBytes = 256
	o.Now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	m, _, _ := newTestQueue(t, o, func(context.Context, capability.Request) (any, error) { return strings.Repeat("payload", 100), nil })
	task, e := m.Start(capability.Request{Action: "call", Target: "p.work"})
	if e != nil {
		t.Fatal(e)
	}
	got, e := m.Wait(context.Background(), task.ID, time.Second)
	if taskCode(e) != "TASK_RESULT_UNAVAILABLE" || got.Task.State != "succeeded" || got.Task.ResultAvailable {
		t.Fatal(got, e)
	}
	clock.Lock()
	now = now.Add(2 * time.Second)
	clock.Unlock()
	_, e = m.Status(task.ID)
	if taskCode(e) != "TASK_UNKNOWN" {
		t.Fatal(e)
	}
	other, _, _ := newTestQueue(t, testOptions(), func(context.Context, capability.Request) (any, error) {
		t.Fatal("unknown task reissued")
		return nil, nil
	})
	for _, id := range []string{task.ID, "../../secret", "task_fake"} {
		if _, e = other.Status(id); taskCode(e) != "TASK_UNKNOWN" {
			t.Fatal(id, e)
		}
	}
}
