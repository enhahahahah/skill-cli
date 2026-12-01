package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Shutdown is cancellation, unlike generation retirement for reload. A provider
// must be allowed to observe that cancellation before Close waits for its lease.
func TestReviewRuntimeCloseCancelsLeasedWork(t *testing.T) {
	r := publicFixture()
	old := &recoveryProbe{started: make(chan struct{}), release: make(chan struct{})}
	r.providers["docs"] = manageProvider(old)
	result := make(chan error, 1)
	go func() {
		_, err := r.Execute(context.Background(), Request{Action: "call", Target: "docs.echo"})
		result <- err
	}()
	<-old.started
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(200 * time.Millisecond):
		// Keep a failing regression bounded and release every test goroutine.
		close(old.release)
		<-closed
		<-result
		t.Fatal("Runtime.Close did not cancel active work before waiting for leases")
	}
	<-result
}

type reviewCatalogProvider struct{ discover func() []Capability }

func (p *reviewCatalogProvider) Discover(context.Context) ([]Capability, error) {
	return p.discover(), nil
}
func (p *reviewCatalogProvider) Invoke(context.Context, string, map[string]any) (any, error) {
	return nil, nil
}
func (p *reviewCatalogProvider) Close() error { return nil }

func TestReviewInspectionDoesNotPairStaleMetadataWithNewSession(t *testing.T) {
	r := publicFixture()
	defer r.Close()
	oldCap := Capability{ID: "echo", Description: "old contract", InputSchema: map[string]any{"type": "object", "maxProperties": 0}}
	newCap := Capability{ID: "echo", Description: "new contract", InputSchema: map[string]any{"type": "object", "minProperties": 1}}
	next := manageProvider(&reviewCatalogProvider{discover: func() []Capability { return []Capability{newCap} }})
	var old *managedProvider
	old = manageProvider(&reviewCatalogProvider{discover: func() []Capability {
		// Force a concurrent-generation transition before catalog returns its snapshot.
		r.retireProvider("docs", old)
		r.mu.Lock()
		r.providers["docs"] = next
		r.mu.Unlock()
		return []Capability{oldCap}
	}})
	r.providers["docs"] = old
	provider, cap, err := r.inspectOperation(context.Background(), "docs", "echo", false)
	if err == nil && provider == next && cap.Description == oldCap.Description {
		t.Fatal("new session paired with stale contract; expected-contract guard can validate obsolete schema")
	}
}

func TestReviewRecoveryApplicationErrorPrecedence(t *testing.T) {
	for _, code := range []string{"AUTH_FAILED", "PERMISSION_DENIED", "RATE_LIMITED", "TOOL_ERROR", "INVALID_ARGUMENT"} {
		t.Run(code, func(t *testing.T) {
			r := publicFixture()
			defer r.Close()
			cause := NewFault(code, "application failure", "", mcp.ErrConnectionClosed)
			holder := manageProvider(&recoveryProbe{discoverErr: cause})
			r.providers["docs"] = holder
			_, err := r.catalog(context.Background(), "docs", false)
			if !errors.Is(err, cause) || r.providers["docs"] != holder {
				t.Fatal("application failure triggered session replacement", err)
			}
		})
	}
}

func TestReviewWireMutationLossDoesNotReplay(t *testing.T) {
	var calls, forwarded atomic.Int32
	server := fixtureMCP(&forwarded)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var message struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &message)
			if message.Method == "tools/call" && calls.Add(1) == 1 {
				// The externally visible side effect has occurred, but its response is lost.
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"docs": {Type: "mcp", Transport: "http", URL: upstream.URL}}}, 1<<20)
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := Request{Action: "call", Target: "docs.echo", Args: map[string]any{"message": "hello"}}
	_, err := r.Execute(ctx, args)
	code, _ := ErrorDetails(err)
	if code != "CONNECTION_LOST" || calls.Load() != 1 || forwarded.Load() != 0 {
		t.Fatalf("wire mutation replayed or wrong fault: calls=%d forwarded=%d err=%v", calls.Load(), forwarded.Load(), err)
	}
	if _, err = r.Execute(ctx, args); err != nil || calls.Load() != 2 || forwarded.Load() != 1 {
		t.Fatalf("next explicit call failed: calls=%d forwarded=%d err=%v", calls.Load(), forwarded.Load(), err)
	}
}
