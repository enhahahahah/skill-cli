// Package taskqueue wraps explicit gateway invocations in bounded in-memory jobs.
// It is not the MCP Tasks protocol and never reissues a business operation.
package taskqueue

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"regexp"
	"sync"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type Lease interface {
	Execute(context.Context, capability.Request) (any, error)
	Release()
	Generation() uint64
}
type Options struct {
	Workers, Queue, Records                  int
	QueuedBytes, ResultBytes, MaxResultBytes int64
	TTL, Timeout                             time.Duration
	Now                                      func() time.Time
}
type Snapshot struct {
	RequestID             string     `json:"request_id,omitempty"`
	ID                    string     `json:"id"`
	State                 string     `json:"state"`
	Generation            uint64     `json:"generation"`
	Created               time.Time  `json:"created_at"`
	Deadline              time.Time  `json:"deadline"`
	Started               *time.Time `json:"started_at,omitempty"`
	Finished              *time.Time `json:"finished_at,omitempty"`
	Expires               *time.Time `json:"expires_at,omitempty"`
	InvocationAttempted   bool       `json:"invocation_attempted"`
	CancellationRequested bool       `json:"cancellation_requested"`
	StopRequested         bool       `json:"stop_requested"`
	ResultAvailable       bool       `json:"result_available"`
	Code                  string     `json:"code,omitempty"`
}
type Completion struct {
	Task   Snapshot        `json:"task"`
	Result json.RawMessage `json:"result,omitempty"`
}
type job struct {
	Snapshot
	request capability.Request
	size    int64
	lease   Lease
	ctx     context.Context
	cancel  context.CancelFunc
	stop    func() bool
	done    chan struct{}
	raw     []byte
}
type Manager struct {
	mu                       sync.Mutex
	options                  Options
	acquire                  func() (Lease, error)
	instance                 string
	jobs                     map[string]*job
	queue                    []*job
	notify                   chan struct{}
	ctx                      context.Context
	cancel                   context.CancelFunc
	closed                   bool
	queuedBytes, resultBytes int64
	stopped                  chan struct{}
}

var idPattern = regexp.MustCompile(`^task_[0-9a-f]{32}_[0-9a-f]{32}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

var codePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

func fault(code, message, hint string) error { return capability.NewFault(code, message, hint, nil) }
func unknown() error {
	return fault("TASK_UNKNOWN", "task is unknown, expired or from another gateway lifetime", "The task may already have executed. Do not start a duplicate mutation; inspect upstream state.")
}
func New(o Options, acquire func() (Lease, error)) (*Manager, error) {
	if acquire == nil || o.Workers < 1 || o.Workers > 16 || o.Queue < 1 || o.Queue > 256 || o.Records < o.Workers+o.Queue || o.Records > 4096 || o.QueuedBytes < 1024 || o.QueuedBytes > 1<<30 || o.ResultBytes < 1024 || o.ResultBytes > 1<<30 || o.MaxResultBytes < 256 || o.MaxResultBytes > 1<<30 || o.TTL < time.Second || o.TTL > 24*time.Hour || o.Timeout < time.Second || o.Timeout > 24*time.Hour {
		return nil, errors.New("invalid task queue limits")
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{options: o, acquire: acquire, instance: hex.EncodeToString(nonce[:]), jobs: map[string]*job{}, notify: make(chan struct{}), ctx: ctx, cancel: cancel, stopped: make(chan struct{})}
	var wg sync.WaitGroup
	for i := 0; i < o.Workers; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m.worker() }()
	}
	go func() { wg.Wait(); close(m.stopped) }()
	return m, nil
}
func terminal(state string) bool {
	return state != "queued" && state != "running" && state != "cancelling"
}
func uncertain(e error) bool {
	if e == nil {
		return false
	}
	var network net.Error
	if errors.As(e, &network) || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, io.ErrClosedPipe) || errors.Is(e, net.ErrClosed) {
		return true
	}
	code, _ := capability.ErrorDetails(e)
	switch code {
	case "CONNECTION_LOST", "PROVIDER_UNAVAILABLE", "RUNTIME_CLOSED", "TIMEOUT", "CANCELLED", "RESPONSE_TOO_LARGE":
		return true
	}
	return false
}
func (m *Manager) signal() { close(m.notify); m.notify = make(chan struct{}) }
func (m *Manager) prune() {
	for id, j := range m.jobs {
		if j.Expires != nil && !j.Expires.After(m.options.Now()) {
			m.resultBytes -= int64(len(j.raw))
			delete(m.jobs, id)
		}
	}
}
func (m *Manager) snapshot(j *job) Snapshot {
	s := j.Snapshot
	if s.Started != nil {
		v := *s.Started
		s.Started = &v
	}
	if s.Finished != nil {
		v := *s.Finished
		s.Finished = &v
	}
	if s.Expires != nil {
		v := *s.Expires
		s.Expires = &v
	}
	return s
}
func (m *Manager) lookup(id string) (*job, error) {
	if !idPattern.MatchString(id) {
		return nil, unknown()
	}
	m.prune()
	j := m.jobs[id]
	if j == nil {
		return nil, unknown()
	}
	return j, nil
}
func (m *Manager) finish(j *job, state, code string) {
	now := m.options.Now().UTC()
	expires := now.Add(m.options.TTL)
	j.State = state
	j.Code = code
	j.Finished = &now
	j.Expires = &expires
	j.request = capability.Request{}
	close(j.done)
}
func (m *Manager) removeQueued(j *job) {
	for i, item := range m.queue {
		if item == j {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			m.queuedBytes -= j.size
			break
		}
	}
}
func takeLease(j *job) Lease { lease := j.lease; j.lease = nil; return lease }
func (m *Manager) stopJob(j *job) {
	var release Lease
	m.mu.Lock()
	if !terminal(j.State) {
		j.StopRequested = true
		if j.State == "queued" {
			m.removeQueued(j)
			code := "CANCELLED"
			if errors.Is(j.ctx.Err(), context.DeadlineExceeded) {
				code = "TIMEOUT"
			}
			m.finish(j, "cancelled", code)
			release = takeLease(j)
			m.signal()
		} else {
			j.State = "cancelling"
		}
	}
	m.mu.Unlock()
	if release != nil {
		release.Release()
	}
}
func (m *Manager) Start(request capability.Request) (Snapshot, error) {
	return m.StartWithContext(context.Background(), request)
}
func (m *Manager) StartWithContext(inbound context.Context, request capability.Request) (Snapshot, error) {
	if request.Action != "call" && request.Action != "request" {
		return Snapshot{}, fault("INVALID_ARGUMENT", "tasks wrap call or request only", "Use task start or task start-request.")
	}
	raw, e := json.Marshal(request)
	if e != nil || int64(len(raw)) > m.options.QueuedBytes {
		return Snapshot{}, fault("TASK_QUEUE_FULL", "task arguments exceed queue byte budget", "Reduce the explicit arguments; no business invocation was sent.")
	}
	var clone capability.Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&clone) != nil {
		return Snapshot{}, errors.New("invalid task arguments")
	}
	m.mu.Lock()
	m.prune()
	full := m.closed || len(m.queue) >= m.options.Queue || len(m.jobs) >= m.options.Records || int64(len(raw)) > m.options.QueuedBytes-m.queuedBytes
	m.mu.Unlock()
	if full {
		return Snapshot{}, fault("TASK_QUEUE_FULL", "task queue is unavailable or full", "No task was accepted. Do not retry an ambiguous previously accepted task.")
	}
	lease, e := m.acquire()
	if e != nil {
		return Snapshot{}, e
	}
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		lease.Release()
		return Snapshot{}, e
	}
	m.mu.Lock()
	m.prune()
	if m.closed || len(m.queue) >= m.options.Queue || len(m.jobs) >= m.options.Records || int64(len(raw)) > m.options.QueuedBytes-m.queuedBytes {
		m.mu.Unlock()
		lease.Release()
		return Snapshot{}, fault("TASK_QUEUE_FULL", "task queue is unavailable or full", "No task was accepted.")
	}
	requestID := hostutil.RequestID(inbound)
	ctx, cancel := context.WithTimeout(hostutil.WithRequestID(m.ctx, requestID), m.options.Timeout)
	deadline, _ := ctx.Deadline()
	j := &job{Snapshot: Snapshot{RequestID: requestID, ID: "task_" + m.instance + "_" + hex.EncodeToString(nonce[:]), State: "queued", Generation: lease.Generation(), Created: m.options.Now().UTC(), Deadline: deadline.UTC()}, request: clone, size: int64(len(raw)), lease: lease, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	m.jobs[j.ID] = j
	m.queue = append(m.queue, j)
	m.queuedBytes += j.size
	j.stop = context.AfterFunc(ctx, func() { m.stopJob(j) })
	snapshot := m.snapshot(j)
	m.signal()
	m.mu.Unlock()
	return snapshot, nil
}
func (m *Manager) worker() {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		if len(m.queue) == 0 {
			notify := m.notify
			m.mu.Unlock()
			select {
			case <-notify:
				continue
			case <-m.ctx.Done():
				return
			}
		}
		j := m.queue[0]
		m.queue = m.queue[1:]
		m.queuedBytes -= j.size
		if j.ctx.Err() != nil {
			code := "CANCELLED"
			if errors.Is(j.ctx.Err(), context.DeadlineExceeded) {
				code = "TIMEOUT"
			}
			m.finish(j, "cancelled", code)
			lease := takeLease(j)
			m.mu.Unlock()
			if lease != nil {
				lease.Release()
			}
			j.stop()
			j.cancel()
			continue
		}
		now := m.options.Now().UTC()
		j.State = "running"
		j.Started = &now
		j.InvocationAttempted = true
		lease := j.lease
		request := j.request
		m.mu.Unlock()
		data, e := lease.Execute(j.ctx, request)
		raw := capability.Encode(data, e)
		code := "OK"
		if e != nil {
			code, _ = capability.ErrorDetails(e)
		}
		if !codePattern.MatchString(code) {
			code = "UPSTREAM_ERROR"
		}
		state := "succeeded"
		if e != nil {
			state = "failed"
			if j.ctx.Err() != nil || uncertain(e) {
				state = "unknown"
			}
		}
		m.mu.Lock()
		if int64(len(raw)) <= m.options.MaxResultBytes && int64(len(raw)) <= m.options.ResultBytes-m.resultBytes {
			j.raw = raw
			j.ResultAvailable = true
			m.resultBytes += int64(len(raw))
		}
		m.finish(j, state, code)
		release := takeLease(j)
		m.mu.Unlock()
		j.stop()
		j.cancel()
		if release != nil {
			release.Release()
		}
	}
}
func (m *Manager) Status(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, e := m.lookup(id)
	if e != nil {
		return Snapshot{}, e
	}
	return m.snapshot(j), nil
}
func (m *Manager) Cancel(id string) (Snapshot, error) {
	m.mu.Lock()
	j, e := m.lookup(id)
	if e != nil {
		m.mu.Unlock()
		return Snapshot{}, e
	}
	if terminal(j.State) {
		s := m.snapshot(j)
		m.mu.Unlock()
		return s, nil
	}
	j.CancellationRequested = true
	j.StopRequested = true
	cancel := j.cancel
	m.mu.Unlock()
	cancel()
	m.stopJob(j)
	return m.Status(id)
}
func (m *Manager) Wait(ctx context.Context, id string, wait time.Duration) (Completion, error) {
	if wait <= 0 || wait > 30*time.Second {
		return Completion{}, fault("INVALID_ARGUMENT", "task wait must be greater than0 and at most30s", "Use wait-timeout30s or less; wait timeout does not cancel the task.")
	}
	m.mu.Lock()
	j, e := m.lookup(id)
	if e != nil {
		m.mu.Unlock()
		return Completion{}, e
	}
	done := j.done
	m.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
		return Completion{}, ctx.Err()
	case <-timer.C:
		s, statusErr := m.Status(id)
		if statusErr != nil {
			return Completion{}, statusErr
		}
		return Completion{Task: s}, fault("TASK_PENDING", "task has not finished", "Poll this task ID again. Do not start a duplicate mutation.")
	}
	m.mu.Lock()
	j, e = m.lookup(id)
	if e != nil {
		m.mu.Unlock()
		return Completion{}, e
	}
	snapshot := m.snapshot(j)
	raw := bytes.Clone(j.raw)
	m.mu.Unlock()
	if !snapshot.ResultAvailable {
		if !snapshot.InvocationAttempted {
			return Completion{Task: snapshot}, fault(snapshot.Code, "task stopped before invocation", "No business invocation was attempted by this task.")
		}
		return Completion{Task: snapshot}, fault("TASK_RESULT_UNAVAILABLE", "task result was not retained or no invocation occurred", "Inspect task state and upstream outcome. Do not reissue a mutation to recover output.")
	}
	var envelope struct {
		OK                bool            `json:"ok"`
		Data              json.RawMessage `json:"data"`
		Error, Code, Hint string
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if dec.Decode(&envelope) != nil || dec.Decode(new(any)) != io.EOF {
		return Completion{Task: snapshot}, fault("TASK_RESULT_UNAVAILABLE", "task result is invalid", "Inspect upstream outcome; do not reissue.")
	}
	completion := Completion{Task: snapshot, Result: envelope.Data}
	if !envelope.OK {
		if snapshot.State == "unknown" {
			envelope.Hint += " The business outcome is unknown. Inspect upstream state; do not start a duplicate mutation."
		}
		return completion, capability.NewFault(envelope.Code, envelope.Error, envelope.Hint, nil)
	}
	return completion, nil
}

// Close signals cancellation, releases queued leases and returns without waiting
// for an uncooperative provider. No replacement worker is spawned for it.
func (m *Manager) Close() {
	var leases []Lease
	var cancels []context.CancelFunc
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	for _, j := range m.jobs {
		if terminal(j.State) {
			continue
		}
		cancels = append(cancels, j.cancel)
		j.StopRequested = true
		if j.State == "queued" {
			m.finish(j, "cancelled", "CANCELLED")
			if lease := takeLease(j); lease != nil {
				leases = append(leases, lease)
			}
		} else {
			j.State = "cancelling"
		}
	}
	m.queue = nil
	m.queuedBytes = 0
	m.signal()
	m.mu.Unlock()
	m.cancel()
	for _, cancel := range cancels {
		cancel()
	}
	for _, lease := range leases {
		lease.Release()
	}
}
func (m *Manager) WaitStopped(ctx context.Context) error {
	select {
	case <-m.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
