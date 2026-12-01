package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type recoveryProbe struct {
	discoverErr, invokeErr error
	calls, closed          atomic.Int32
	started, release       chan struct{}
}

func (p *recoveryProbe) Discover(context.Context) ([]Capability, error) { return nil, p.discoverErr }
func (p *recoveryProbe) Invoke(ctx context.Context, _ string, _ map[string]any) (any, error) {
	p.calls.Add(1)
	if p.started != nil {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return "original operation", p.invokeErr
}
func (p *recoveryProbe) Close() error { p.closed.Add(1); return nil }

func TestMetadataRecoveryDrainsConcurrentMutation(t *testing.T) {
	var calls atomic.Int32
	s := fixtureMCP(&calls)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	defer srv.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20)
	defer r.Close()
	old := &recoveryProbe{discoverErr: fmt.Errorf("session: %w", mcp.ErrConnectionClosed), started: make(chan struct{}), release: make(chan struct{})}
	holder := manageProvider(old)
	r.providers["docs"] = holder
	done := make(chan error, 1)
	go func() {
		_, err := r.Execute(context.Background(), Request{Action: "call", Target: "docs.echo"})
		done <- err
	}()
	<-old.started
	caps, err := r.Execute(context.Background(), Request{Action: "list", Target: "docs"})
	if err != nil || len(caps.([]Capability)) == 0 {
		t.Fatalf("metadata recovery failed: %v", err)
	}
	if old.closed.Load() != 0 || old.calls.Load() != 1 {
		t.Fatal("metadata recovery interrupted or replayed an in-flight operation")
	}
	close(old.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-holder.done:
	case <-time.After(time.Second):
		t.Fatal("retired session not drained")
	}
	if old.closed.Load() != 1 {
		t.Fatal("retired session closed more than once")
	}
	replacement := r.providers["docs"]
	r.retireProvider("docs", holder)
	if r.providers["docs"] != replacement {
		t.Fatal("late failure removed a replacement session")
	}
}

func TestBusinessConnectionLossNeverReplays(t *testing.T) {
	var calls atomic.Int32
	s := fixtureMCP(&calls)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	defer srv.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20)
	defer r.Close()
	old := &recoveryProbe{invokeErr: mcp.ErrConnectionClosed}
	r.providers["docs"] = manageProvider(old)
	_, err := r.Execute(context.Background(), Request{Action: "call", Target: "docs.echo", Args: map[string]any{"message": "hello"}})
	code, _ := ErrorDetails(err)
	if code != "CONNECTION_LOST" || old.calls.Load() != 1 || calls.Load() != 0 {
		t.Fatalf("unsafe replay or missing ambiguity: %v", err)
	}
	_, err = r.Execute(context.Background(), Request{Action: "call", Target: "docs.echo", Args: map[string]any{"message": "hello"}})
	if err != nil || calls.Load() != 1 || old.calls.Load() != 1 {
		t.Fatalf("next explicit call did not reconnect: %v", err)
	}
}

func TestRecoveryDoesNotRetryApplicationOrCancellationErrors(t *testing.T) {
	for _, cause := range []error{NewFault("AUTH_FAILED", "auth", "", mcp.ErrConnectionClosed), NewFault("TOOL_ERROR", "tool", "", mcp.ErrConnectionClosed), NewFault("RATE_LIMITED", "rate", "", nil), context.Canceled, context.DeadlineExceeded, errors.New("connection closed")} {
		r := publicFixture()
		old := &recoveryProbe{discoverErr: cause}
		holder := manageProvider(old)
		r.providers["docs"] = holder
		_, err := r.catalog(context.Background(), "docs", false)
		if !errors.Is(err, cause) || r.providers["docs"] != holder {
			t.Errorf("unexpected recovery for %v: %v", cause, err)
		}
		r.Close()
	}
}

func TestMetadataRecoveryBoundedAfterReplacementFailure(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			requests.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20)
	defer r.Close()
	old := &recoveryProbe{discoverErr: mcp.ErrSessionMissing}
	r.providers["docs"] = manageProvider(old)
	_, err := r.catalog(context.Background(), "docs", false)
	if err == nil || requests.Load() != 2 {
		t.Fatalf("expected one SDK Connect (protocol negotiation plus legacy initialize), got: requests=%d err=%v", requests.Load(), err)
	}
}

func TestMetadataReconnectRetryIsLimitedToOnce(t *testing.T) {
	var invokes, lists atomic.Int32
	server := fixtureMCP(&invokes)
	next := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var message struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(body, &message)
			if message.Method == "tools/list" {
				lists.Add(1)
				w.WriteHeader(404)
				return
			}
		}
		next.ServeHTTP(w, r)
	}))
	defer srv.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: srv.URL}}}, 1<<20)
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
	defer cancel()
	_, err := r.catalog(ctx, "docs", false)
	code, _ := ErrorDetails(err)
	if code != "CONNECTION_LOST" || lists.Load() != 2 || invokes.Load() != 0 {
		t.Fatalf("metadata recovery not bounded to two attempts: lists=%d err=%v", lists.Load(), err)
	}
}
