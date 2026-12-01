package capability

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A retired session cannot accept new work. Existing work retains its lease
// until it finishes; metadata recovery must never close a concurrent mutation.
type managedProvider struct {
	p       Provider
	mu      sync.Mutex
	users   int
	retired bool
	closing bool
	done    chan struct{}
}

func manageProvider(p Provider) *managedProvider {
	return &managedProvider{p: p, done: make(chan struct{})}
}
func (p *managedProvider) acquire() (Provider, func(), error) {
	p.mu.Lock()
	if p.retired {
		p.mu.Unlock()
		return nil, func() {}, mcp.ErrConnectionClosed
	}
	p.users++
	p.mu.Unlock()
	return p.p, func() { p.mu.Lock(); p.users--; p.maybeClose(); p.mu.Unlock() }, nil
}

// Caller holds mu. Close runs outside the mutex and never blocks retirement.
func (p *managedProvider) maybeClose() {
	if p.retired && p.users == 0 && !p.closing {
		p.closing = true
		go func() { _ = p.p.Close(); close(p.done) }()
	}
}
func (p *managedProvider) retire()      { p.mu.Lock(); p.retired = true; p.maybeClose(); p.mu.Unlock() }
func (p *managedProvider) Close() error { p.retire(); <-p.done; return nil }
func providerLease(p Provider) (Provider, func(), error) {
	if managed, ok := p.(*managedProvider); ok {
		return managed.acquire()
	}
	return p, func() {}, nil
}
func (p *managedProvider) Discover(ctx context.Context) ([]Capability, error) {
	raw, release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	return raw.Discover(ctx)
}
func (p *managedProvider) Invoke(ctx context.Context, op string, args map[string]any) (any, error) {
	raw, release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	return raw.Invoke(ctx, op, args)
}
func brokenSession(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var fault *Fault
	if errors.As(err, &fault) {
		return false
	}
	// Only typed transport/session failures qualify. Tool, auth, rate-limit and
	// application errors never trigger reconnects, nor do error-message matches.
	return errors.Is(err, mcp.ErrConnectionClosed) || errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.EOF)
}
func (r *Runtime) retireProvider(name string, expected Provider) {
	r.mu.Lock()
	if r.providers[name] != expected {
		r.mu.Unlock()
		return
	}
	delete(r.providers, name)
	r.generations[name]++
	r.removeCached(name)
	if r.retireManagedLocked(expected) {
		r.mu.Unlock()
		return
	}

	r.mu.Unlock()
	_ = expected.Close()
}

// Caller holds r.mu; retain active generations so shutdown owns their closure.
func (r *Runtime) retireManagedLocked(provider Provider) bool {
	p, ok := provider.(*managedProvider)
	if !ok {
		return false
	}
	pending := r.retired[:0]
	for _, old := range r.retired {
		select {
		case <-old.done:
		default:
			pending = append(pending, old)
		}
	}
	r.retired = append(pending, p)
	p.retire()
	return true
}
func (r *Runtime) invokeProvider(ctx context.Context, name string, p Provider, op string, args map[string]any) (any, error) {
	result, err := p.Invoke(ctx, op, args)
	if err != nil && r.config.Providers[name].Type == "mcp" && brokenSession(err) {
		r.retireProvider(name, p)
		return result, NewFault("CONNECTION_LOST", "MCP connection lost; operation outcome may be unknown", "No automatic replay was attempted. Check upstream state before explicitly calling again.", err)
	}
	return result, err
}
