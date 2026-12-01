package taskqueue

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestReviewWaitRechecksExpiryAfterWakeAndTimeout(t *testing.T) {
	for _, wake := range []string{"done", "timer"} {
		t.Run(wake, func(t *testing.T) {
			now := time.Now().UTC()
			current := now
			expires := now.Add(time.Hour)
			lookupSeen := make(chan struct{})
			var once sync.Once
			id := "task_0123456789abcdef0123456789abcdef_abcdef0123456789abcdef0123456789"
			j := &job{Snapshot: Snapshot{ID: id, State: "running", Expires: &expires, ResultAvailable: true, InvocationAttempted: true}, done: make(chan struct{}), raw: []byte(`{"ok":true,"data":"private-expired"}`)}
			m := &Manager{options: Options{Now: func() time.Time { once.Do(func() { close(lookupSeen) }); return current }}, jobs: map[string]*job{id: j}}
			result := make(chan error, 1)
			go func() {
				completion, err := m.Wait(context.Background(), id, 500*time.Millisecond)
				if len(completion.Result) > 0 {
					t.Error("expired result returned", string(completion.Result))
				}
				result <- err
			}()
			<-lookupSeen
			m.mu.Lock()
			current = now.Add(2 * time.Hour)
			if wake == "done" {
				j.State = "succeeded"
				close(j.done)
			}
			m.mu.Unlock()
			err := <-result
			code, _ := capability.ErrorDetails(err)
			if code != "TASK_UNKNOWN" {
				t.Fatal("expired waiter did not return unknown", code, err)
			}
		})
	}
}

type reviewLease struct {
	calls, releases atomic.Int32
	cause           error
}

func (l *reviewLease) Execute(context.Context, capability.Request) (any, error) {
	l.calls.Add(1)
	return nil, l.cause
}
func (l *reviewLease) Release()           { l.releases.Add(1) }
func (l *reviewLease) Generation() uint64 { return 7 }

func TestReviewTransportUncertaintyIsUnknownWithoutReplay(t *testing.T) {
	for _, cause := range []error{capability.NewFault("CONNECTION_LOST", "operation outcome unknown", "inspect upstream", nil), io.ErrUnexpectedEOF, capability.NewFault("RESPONSE_TOO_LARGE", "result body unavailable", "inspect upstream", nil)} {
		lease := &reviewLease{cause: cause}
		manager, err := New(Options{Workers: 1, Queue: 1, Records: 2, QueuedBytes: 4096, ResultBytes: 4096, MaxResultBytes: 4096, TTL: time.Hour, Timeout: time.Second}, func() (Lease, error) { return lease, nil })
		if err != nil {
			t.Fatal(err)
		}
		accepted, err := manager.Start(capability.Request{Action: "call", Target: "demo.mutate"})
		if err != nil {
			manager.Close()
			t.Fatal(err)
		}
		result, err := manager.Wait(context.Background(), accepted.ID, time.Second)
		code, _ := capability.ErrorDetails(err)
		want, _ := capability.ErrorDetails(cause)
		manager.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		stopErr := manager.WaitStopped(ctx)
		cancel()
		if code != want || result.Task.State != "unknown" || lease.calls.Load() != 1 {
			t.Fatal(result.Task, code, lease.calls.Load(), err)
		}
		if stopErr != nil {
			t.Fatal(stopErr)
		}
		if lease.releases.Load() != 1 {
			t.Fatal("lease not released exactly once", lease.releases.Load())
		}
	}
}
