package cli

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

type runtimeGeneration struct {
	runtime          *capability.Runtime
	users            int
	retired, closing bool
	done             chan struct{}
}
type gatewayRuntime struct {
	tasks       *taskqueue.Manager
	mu          sync.Mutex
	reload      sync.Mutex
	current     *runtimeGeneration
	generations []*runtimeGeneration
	serial      uint64
	closed      bool
}

func newGatewayRuntime(r *capability.Runtime) *gatewayRuntime {
	g := &runtimeGeneration{runtime: r, done: make(chan struct{})}
	return &gatewayRuntime{current: g, generations: []*runtimeGeneration{g}, serial: 1}
}

// Caller holds mu. Existing requests own their generation until completion.
func (h *gatewayRuntime) drain(g *runtimeGeneration) {
	if g.retired && g.users == 0 && !g.closing {
		g.closing = true
		go func() { g.runtime.Close(); close(g.done) }()
	}
}
func (h *gatewayRuntime) Execute(ctx context.Context, req capability.Request) (any, error) {
	lease, e := h.acquire()
	if e != nil {
		return nil, e
	}
	defer lease.Release()
	return lease.Execute(ctx, req)
}

type generationLease struct {
	holder     *gatewayRuntime
	generation *runtimeGeneration
	serial     uint64
	once       sync.Once
}

func (l *generationLease) Generation() uint64 { return l.serial }
func (l *generationLease) Execute(ctx context.Context, req capability.Request) (any, error) {
	return l.generation.runtime.Execute(ctx, req)
}
func (l *generationLease) Release() {
	l.once.Do(func() { h := l.holder; h.mu.Lock(); l.generation.users--; h.drain(l.generation); h.mu.Unlock() })
}
func (h *gatewayRuntime) acquire() (*generationLease, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, capability.NewFault("RUNTIME_CLOSED", "gateway is shutting down", "Restart the gateway.", nil)
	}
	g := h.current
	g.users++
	serial := h.serial
	h.mu.Unlock()
	return &generationLease{holder: h, generation: g, serial: serial}, nil
}
func (h *gatewayRuntime) replace(r *capability.Runtime) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		r.Close()
		return 0, errors.New("gateway is shutting down")
	}
	old := h.current
	old.retired = true
	h.drain(old)
	g := &runtimeGeneration{runtime: r, done: make(chan struct{})}
	h.current = g
	h.serial++
	pending := h.generations[:0]
	for _, item := range h.generations {
		select {
		case <-item.done:
		default:
			pending = append(pending, item)
		}
	}
	h.generations = append(pending, g)
	return h.serial, nil
}
func (h *gatewayRuntime) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.close(ctx)
}
func (h *gatewayRuntime) close(ctx context.Context) {
	if h.tasks != nil {
		h.tasks.Close()
	}
	h.mu.Lock()
	h.closed = true
	generations := append([]*runtimeGeneration(nil), h.generations...)
	for _, g := range generations {
		g.retired = true
		if !g.closing {
			g.closing = true
			go func(g *runtimeGeneration) { g.runtime.Close(); close(g.done) }(g)
		}
	}
	h.mu.Unlock()
	for _, g := range generations {
		select {
		case <-g.done:
		case <-ctx.Done():
			return
		}
	}
	if h.tasks != nil {
		_ = h.tasks.WaitStopped(ctx)
	}
}

func reloadableGatewayHandler(h *gatewayRuntime, o *options, token, adminToken, host, source string) http.Handler {
	invoke := invocationHandler(h.Execute, o, token, host)
	tasks := taskHTTPHandler(h.tasks, o, token, host)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/tasks" {
			tasks.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/v1/admin/reload" {
			invoke.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		send := func(status int, data any, err error) {
			w.WriteHeader(status)
			_, _ = w.Write(capability.Encode(data, err))
		}
		fail := func(status int, code, message string) {
			send(status, nil, capability.NewFault(code, message, "Use the separate administrator token and the configured reload endpoint.", nil))
		}
		if adminToken == "" {
			fail(404, "NOT_FOUND", "reload is disabled")
			return
		}
		if r.Host != host || r.Header.Get("Origin") != "" {
			fail(403, "PERMISSION_DENIED", "unexpected Host or browser Origin")
			return
		}
		if r.Method != "POST" {
			fail(405, "INVALID_ARGUMENT", "POST required")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+adminToken)) != 1 {
			fail(401, "AUTH_FAILED", "invalid administrator token")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		dec := json.NewDecoder(r.Body)
		var body map[string]any
		if dec.Decode(&body) != nil || body == nil || len(body) != 0 || dec.Decode(new(any)) != io.EOF {
			fail(400, "INVALID_ARGUMENT", "reload accepts only an empty JSON object; source overrides are forbidden")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), o.timeout)
		defer cancel()
		// Serialize load + swap. The source is captured at startup; neither the
		// request nor changed client settings can select a new source.
		h.reload.Lock()
		defer h.reload.Unlock()
		var cfg capability.Config
		var err error
		selectedCtx := hostutil.WithSourceAccess(ctx, o.sourceAccess)
		if o.configExplicit {
			cfg, err = capability.LoadConfigContext(selectedCtx, source)
		} else {
			cfg, err = loadSelectedConfig(selectedCtx, o)
		}
		if err != nil {
			send(422, nil, capability.NewFault("CONFIG_ERROR", "configuration reload failed; previous runtime retained", "Check the gateway host configuration. No candidate was activated.", nil))
			return
		}
		generation, err := h.replace(newRuntime(cfg, o))
		if err != nil {
			send(503, nil, capability.NewFault("RUNTIME_CLOSED", "gateway is shutting down", "Restart the gateway.", nil))
			return
		}
		send(200, map[string]any{"reloaded": true, "generation": generation, "providers": len(cfg.Providers)}, nil)
	})
}

func gatewayCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "gateway", Short: "Manage a running local gateway"}
	var tokenEnv string
	reload := &cobra.Command{Use: "reload", Short: "Reload the gateway's existing configuration using a separate admin token", Args: cobra.NoArgs}
	reload.Flags().StringVar(&tokenEnv, "admin-token-env", "SKILL_CLI_GATEWAY_ADMIN_TOKEN", "Environment variable holding the separate administrator token")
	reload.RunE = func(c *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		if o.gateway == "" || o.catalogURL != "" {
			return capability.InvalidArgument("gateway reload requires --gateway and cannot use --catalog")
		}
		if err := gatewayURL(o.gateway); err != nil {
			return err
		}
		token := os.Getenv(tokenEnv)
		if len(token) < 24 {
			return capability.InvalidArgument("administrator token must contain at least 24 characters")
		}
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(o.gateway, "/")+"/v1/admin/reload", bytes.NewBufferString("{}"))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Transport: hostutil.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("gateway redirect refused") }}
		resp, err := client.Do(req)
		if err != nil {
			return printResult(c, o, nil, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, o.maxBytes+1))
		if err != nil {
			return err
		}
		if int64(len(raw)) > o.maxBytes {
			return errors.New("gateway response exceeds max-bytes")
		}
		var envelope capability.Envelope
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&envelope) != nil || dec.Decode(new(any)) != io.EOF {
			return errors.New("gateway returned invalid JSON")
		}
		if !envelope.OK {
			err = capability.NewFault(envelope.Code, envelope.Error, envelope.Hint, nil)
		} else if resp.StatusCode != 200 {
			err = errors.New("unexpected gateway HTTP status")
		}
		return printResult(c, o, envelope.Data, err)
	}
	root.AddCommand(reload)
	return root
}
