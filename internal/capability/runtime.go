package capability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wolvever/skill-cli/internal/credentials"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type Capability struct {
	RequestBodyOptions []uploadMediaDescription `json:"requestBodyOptions,omitempty"`
	ResponseStreams    []ResponseStream         `json:"responseStreams,omitempty"`
	Security           *OpenAPISecurity         `json:"security,omitempty"`
	ID                 string                   `json:"id"`
	Description        string                   `json:"description,omitempty"`
	Protocol           string                   `json:"protocol"`
	InputSchema        any                      `json:"inputSchema,omitempty"`
	OutputSchema       any                      `json:"outputSchema,omitempty"`
	Annotations        any                      `json:"annotations,omitempty"`
	UnavailableCode    string                   `json:"unavailableCode,omitempty"`
}
type Provider interface {
	Discover(context.Context) ([]Capability, error)
	Invoke(context.Context, string, map[string]any) (any, error)
	Close() error
}
type Runtime struct {
	metrics        runtimeMetrics
	config         Config
	mu             sync.Mutex
	providers      map[string]Provider
	maxBytes       int64
	credentials    *credentials.Resolver
	options        RuntimeOptions
	providerGates  map[string]chan struct{}
	catalogGates   map[string]chan struct{}
	catalogs       map[string]cachedCatalog
	generations    map[string]uint64
	discoverySlots chan struct{}
	lifetime       context.Context
	cancel         context.CancelFunc
	initializing   sync.WaitGroup
	closed         bool
	cacheBytes     int64
	closedDone     chan struct{}
	retired        []*managedProvider
}

func New(c Config, maxBytes int64) *Runtime {
	return NewWithCredentials(c, maxBytes, credentials.New(c.Credentials, nil))
}
func NewWithCredentials(c Config, maxBytes int64, resolver *credentials.Resolver) *Runtime {
	return NewWithOptions(c, maxBytes, resolver, RuntimeOptions{})
}

// RuntimeOptions belongs to one immutable config and one security principal.
// A zero TTL preserves live discovery; concurrency defaults to four providers.
type RuntimeOptions struct {
	CatalogTTL           time.Duration
	DiscoveryConcurrency int
	ProviderTimeout      time.Duration
	CatalogMaxBytes      int64
}

func NewWithOptions(c Config, maxBytes int64, resolver *credentials.Resolver, opts RuntimeOptions) *Runtime {
	if resolver == nil {
		resolver = credentials.New(c.Credentials, nil)
	}
	if opts.DiscoveryConcurrency <= 0 {
		opts.DiscoveryConcurrency = 4
	}
	if opts.DiscoveryConcurrency > 32 {
		opts.DiscoveryConcurrency = 32
	}
	if opts.CatalogMaxBytes <= 0 {
		opts.CatalogMaxBytes = maxBytes
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &Runtime{config: c, providers: map[string]Provider{}, maxBytes: maxBytes, credentials: resolver, options: opts, providerGates: map[string]chan struct{}{}, catalogGates: map[string]chan struct{}{}, catalogs: map[string]cachedCatalog{}, generations: map[string]uint64{}, discoverySlots: make(chan struct{}, opts.DiscoveryConcurrency), lifetime: lifetime, cancel: cancel, closedDone: make(chan struct{})}
}
func (r *Runtime) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.closedDone
		return
	}
	r.closed = true
	r.cancel()
	providers := make([]Provider, 0, len(r.providers))
	for _, p := range r.providers {
		providers = append(providers, p)
	}
	for _, p := range r.retired {
		providers = append(providers, p)
	}
	r.catalogs = map[string]cachedCatalog{}
	r.cacheBytes = 0
	r.mu.Unlock()
	for _, p := range providers {
		_ = p.Close()
	}
	r.initializing.Wait()
	close(r.closedDone)
}
func (r *Runtime) provider(ctx context.Context, name string) (Provider, error) {
	return r.loadProvider(ctx, name, false)
}
func (r *Runtime) loadProvider(ctx context.Context, name string, refresh bool) (Provider, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, runtimeClosed()
	}
	c, ok := r.config.Providers[name]
	if !ok {
		r.mu.Unlock()
		return nil, NewFault("NOT_FOUND", fmt.Sprintf("unknown provider %q; run skill-cli list", name), "Run skill-cli list to discover configured providers.", nil)
	}
	refresh = refresh && c.Type == "openapi"
	if p, ok := r.providers[name]; ok && !refresh {
		r.mu.Unlock()
		return p, nil
	}
	gate := r.providerGates[name]
	if gate == nil {
		gate = make(chan struct{}, 1)
		r.providerGates[name] = gate
	}
	r.mu.Unlock()
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.lifetime.Done():
		return nil, runtimeClosed()
	}
	defer func() { <-gate }()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, runtimeClosed()
	}
	if p, ok := r.providers[name]; ok && !refresh {
		r.mu.Unlock()
		return p, nil
	}
	r.initializing.Add(1)
	r.mu.Unlock()
	defer r.initializing.Done()
	// Legacy SSE owns a long-lived GET using the connect context. Limit startup
	// by the caller, then detach cancellation after initialization succeeds.
	connectCtx, cancel := context.WithCancel(r.lifetime)
	stop := context.AfterFunc(ctx, cancel)
	keep := false
	defer func() {
		stop()
		if !keep {
			cancel()
		}
	}()
	c.resolver = r.credentials
	var err error
	c.onToolsChanged = func() { r.invalidateCatalog(name) }
	if err := validateAuthBindings(c, r.config.Credentials); err != nil {
		return nil, err
	}
	if OAuthConfig(c) != nil {
		c.oauthManager, err = OAuthManager(name, c, r.credentials.StoreBackend())
		if err != nil {
			return nil, err
		}
	}
	var p Provider
	switch c.Type {
	case "mcp":
		p, err = newMCP(connectCtx, c, r.maxBytes)
	case "openapi":
		p, err = newOpenAPI(connectCtx, c, r.maxBytes)
	case "http":
		p = &rawProvider{}
	default:
		err = errors.New("unsupported provider")
	}
	if err == nil {
		stop()
		if ctx.Err() != nil {
			_ = p.Close()
			return nil, ctx.Err()
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			_ = p.Close()
			return nil, runtimeClosed()
		}
		p = manageProvider(p)
		old := r.providers[name]
		r.providers[name] = p
		if refresh {
			r.generations[name]++
			r.removeCached(name)
		}
		managedOld := refresh && old != nil && r.retireManagedLocked(old)
		r.mu.Unlock()
		if refresh && old != nil && !managedOld {
			_ = old.Close()
		}
		keep = c.Type == "mcp"
	} else if c.Type == "openapi" {
		if refresh {
			r.mu.Lock()
			old := r.providers[name]
			delete(r.providers, name)
			r.generations[name]++
			r.removeCached(name)
			managedOld := old != nil && r.retireManagedLocked(old)
			r.mu.Unlock()
			if old != nil && !managedOld {
				_ = old.Close()
			}
		}
		var fault *Fault
		code, _ := ErrorDetails(err)
		if !errors.As(err, &fault) && code == "UPSTREAM_ERROR" {
			err = NewFault("CONFIG_ERROR", err.Error(), "Check the OpenAPI spec and its supported version and provider URL.", err)
		}
	}
	return p, err
}
func runtimeClosed() error {
	return NewFault("RUNTIME_CLOSED", "runtime is closed", "Create a new runtime or restart the gateway.", nil)
}
func splitID(id string) (string, string, error) {
	a, b, ok := strings.Cut(id, ".")
	if !ok || a == "" || b == "" {
		return "", "", InvalidArgument("expected provider.operation; run skill-cli list <provider>")
	}
	return a, b, nil
}

type Request struct {
	Action           string              `json:"action"`
	Paginate         bool                `json:"paginate,omitempty"`
	Pagination       PaginationLimits    `json:"pagination,omitempty"`
	Target           string              `json:"target,omitempty"`
	Query            string              `json:"query,omitempty"`
	Args             map[string]any      `json:"args,omitempty"`
	Method           string              `json:"method,omitempty"`
	Path             string              `json:"path,omitempty"`
	Limit            int                 `json:"limit,omitempty"`
	Match            string              `json:"match,omitempty"`
	Full             bool                `json:"full,omitempty"`
	BestEffort       bool                `json:"bestEffort,omitempty"`
	Refresh          bool                `json:"refresh,omitempty"`
	ProvidersOnly    bool                `json:"providersOnly,omitempty"`
	ReadOnly         bool                `json:"readOnly,omitempty"`
	AllTools         bool                `json:"allTools,omitempty"`
	ExpectedContract string              `json:"expectedContract,omitempty"`
	HTTPQuery        map[string][]string `json:"httpQuery,omitempty"`
	Headers          map[string]string   `json:"headers,omitempty"`
	Body             json.RawMessage     `json:"body,omitempty"`
}

func (r *Runtime) Execute(ctx context.Context, req Request) (data any, err error) {
	finish := r.metrics.begin(req.Action)
	defer func() { finish(err) }()
	// Runtime shutdown cancels in-flight work even when an embedding caller
	// supplied context.Background. Reload drains before calling Close.
	child, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.lifetime, cancel)
	defer func() { stop(); cancel() }()
	ctx = child
	if r.lifetime.Err() != nil {
		return nil, runtimeClosed()
	}
	if req.Paginate {
		if req.Action != "call" && req.Action != "request" && req.Action != "validate" && req.Action != "plan" {
			return nil, InvalidArgument("pagination only applies to GET call/request/plan/validate")
		}
		var err error
		req.Pagination, err = paginationLimits(req.Pagination)
		if err != nil {
			return nil, err
		}
	} else if req.Pagination.MaxPages != 0 || req.Pagination.MaxItems != 0 {
		return nil, InvalidArgument("pagination budgets require paginate")
	}
	if req.Limit < 0 {
		return nil, InvalidArgument("limit must be nonnegative")
	}
	if req.ExpectedContract != "" && (req.Action != "call" || !validContractHash(req.ExpectedContract)) {
		return nil, InvalidArgument("expectedContract requires call and a sha256: digest returned by plan")
	}
	if req.AllTools && (req.Action != "list" || req.Target != "") {
		return nil, InvalidArgument("allTools requires list without a provider target")
	}
	if req.BestEffort && req.Action != "search" && !(req.Action == "list" && req.AllTools) {
		return nil, InvalidArgument("bestEffort requires search or list --tools")
	}
	if req.ProvidersOnly && (req.Action != "search" || req.BestEffort || req.Refresh) {
		return nil, InvalidArgument("providersOnly requires search and cannot combine with bestEffort or refresh")
	}
	if req.ReadOnly && (req.Action != "search" || req.ProvidersOnly) {
		return nil, InvalidArgument("readOnly requires a search for operations")
	}
	if req.Refresh && req.Action != "list" && req.Action != "search" && req.Action != "describe" && req.Action != "validate" && req.Action != "plan" {
		return nil, InvalidArgument("refresh applies to metadata discovery only")
	}
	switch req.Action {
	case "stats":
		return map[string]any{"actions": r.Stats(), "catalog_cache": r.CatalogStats(), "latency_bucket_upper_ms": []any{1, 5, 20, 100, 500, 2000, 10000, "+Inf"}}, nil
	case "list", "search":
		if req.Match != "" && req.Match != "ranked" && req.Match != "substring" {
			return nil, InvalidArgument("match must be ranked or substring")
		}
		if req.ProvidersOnly {
			return r.searchProviders(req)
		}
		if req.Action == "list" && req.Target == "" && !req.AllTools {
			names := []map[string]string{}
			keys := []string{}
			for k := range r.config.Providers {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				cfg := r.config.Providers[k]
				item := map[string]string{"name": k, "type": cfg.Type}
				description := cfg.Description
				if description == "" && len(cfg.SkillDescriptions) > 0 {
					description = cfg.SkillDescriptions[0]
				}
				if description != "" {
					if !req.Full {
						description = compactDescription(description, 180)
					}
					item["description"] = description
				}
				names = append(names, item)
			}
			if req.Limit > 0 && len(names) > req.Limit {
				names = names[:req.Limit]
			}
			return names, nil
		}
		names := []string{}
		if req.Target != "" {
			names = append(names, req.Target)
		} else {
			for k := range r.config.Providers {
				names = append(names, k)
			}
			sort.Strings(names)
		}
		if req.ReadOnly {
			names = slices.DeleteFunc(names, func(name string) bool {
				provider, ok := r.config.Providers[name]
				return ok && (provider.CatalogSource != "" || len(provider.ReadOnly) == 0)
			})
		}
		out := []Capability{}
		failures := []DiscoveryFailure{}
		for i, result := range r.discoverProviders(ctx, names, req.Refresh) {
			name := names[i]
			provider := r.config.Providers[name]
			caps, err := result.caps, result.err
			if err != nil {
				if req.BestEffort {
					code, hint := ErrorDetails(err)
					failures = append(failures, DiscoveryFailure{name, code, hint})
					continue
				}
				return nil, fmt.Errorf("%s discovery failed: %w", name, err)
			}
			for _, c := range caps {
				if !permitted(provider, c.ID) || req.ReadOnly && !provider.TrustedReadOnly(c.ID) {
					continue
				}
				if req.Action == "search" && c.UnavailableCode != "" {
					continue
				}
				c.ID = name + "." + c.ID
				out = append(out, c)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		if req.Action == "search" {
			if req.Match == "substring" {
				matches := []Capability{}
				for _, c := range out {
					if strings.Contains(strings.ToLower(c.ID+" "+c.Description), strings.ToLower(req.Query)) {
						matches = append(matches, c)
					}
				}
				out = matches
			} else {
				index, err := NewSearchIndexWithAliases(out, r.config.Providers, r.config.SearchAliases)
				if err != nil {
					return nil, err
				}
				out = index.Search(req.Query)
			}
		}
		if req.Limit > 0 && len(out) > req.Limit {
			out = out[:req.Limit]
		}
		for i := range out {
			out[i] = compactCapability(out[i], req.Full)
		}
		if req.BestEffort {
			result := DiscoveryResult{Items: out, Complete: len(failures) == 0, Failures: failures}
			if len(failures) == len(names) && len(names) > 0 {
				return result, NewFault("PROVIDER_UNAVAILABLE", "all selected providers failed discovery", "Inspect data.failures; do not interpret an incomplete search as proof that an operation is unavailable.", nil)
			}
			return result, nil
		}
		return out, nil
	case "describe", "call", "validate", "plan":
		if req.Action == "describe" && !strings.Contains(req.Target, ".") {
			cfg, ok := r.config.Providers[req.Target]
			if !ok {
				return nil, NewFault("NOT_FOUND", "unknown provider", "Run list to discover configured providers.", nil)
			}
			ops, err := r.Execute(ctx, Request{Action: "list", Target: req.Target, Limit: req.Limit, Full: req.Full, Refresh: req.Refresh})
			if err != nil {
				return nil, err
			}
			return map[string]any{"name": req.Target, "type": cfg.Type, "description": cfg.Description, "operations": ops}, nil
		}
		name, op, err := splitID(req.Target)
		if err != nil {
			return nil, err
		}
		cfg, ok := r.config.Providers[name]
		if !ok {
			return nil, NewFault("NOT_FOUND", fmt.Sprintf("unknown provider %q", name), "Run skill-cli list to discover configured providers.", nil)
		}
		if !permitted(cfg, op) {
			return nil, NewFault("PERMISSION_DENIED", "operation denied by provider allowlist", "Use an allowed operation or have the operator update the provider policy.", nil)
		}
		if req.Paginate && cfg.Type != "openapi" {
			return nil, InvalidArgument("paginated call requires an OpenAPI GET operation; MCP is unsupported")
		}
		if _, managed := cfg.Execution[op]; req.Paginate && managed {
			return nil, InvalidArgument("pagination cannot be combined with managed OpenAPI execution")
		}
		if req.Action == "call" && req.ExpectedContract == "" {
			p, err := r.provider(ctx, name)
			if err != nil {
				return nil, err
			}
			if req.Paginate {
				return r.invokePaginated(ctx, name, p, op, req.Args, req.Pagination)
			}
			return r.invokeProvider(ctx, name, p, op, req.Args)
		}
		metadataCtx := ctx
		cancel := func() {}
		if (req.Action != "call" || req.ExpectedContract != "") && r.options.ProviderTimeout > 0 {
			metadataCtx, cancel = context.WithTimeout(ctx, r.options.ProviderTimeout)
		}
		defer cancel()
		p, cap, err := r.inspectOperation(metadataCtx, name, op, req.Refresh || req.Action == "plan" || req.Action == "validate" || req.ExpectedContract != "")
		if err != nil {
			return nil, err
		}
		if req.Paginate {
			raw, release, err := providerLease(p)
			if err != nil {
				return nil, err
			}
			provider, ok := raw.(*openAPIProvider)
			if !ok {
				release()
				return nil, InvalidArgument("pagination requires OpenAPI")
			}
			_, _, _, err = provider.paginationSetup(metadataCtx, op, req.Args)
			release()
			if err != nil {
				return nil, err
			}
		}
		if req.Action == "call" {
			if req.ExpectedContract != "" {
				digest, err := r.contractHash(name, cap, p)
				if err != nil {
					return nil, err
				}
				if digest != req.ExpectedContract {
					return nil, NewFault("CONTRACT_CHANGED", "operation contract changed since planning", "Run call --dry-run again and review the new operation contract before invoking. No operation was sent.", nil)
				}
				if err := validateContract(metadataCtx, p, op, cap, req.Args); err != nil {
					return nil, err
				}
			}
			if req.Paginate {
				return r.invokePaginated(ctx, name, p, op, req.Args, req.Pagination)
			}
			return r.invokeProvider(ctx, name, p, op, req.Args)
		}
		if req.Action == "plan" {
			if err := validateContract(metadataCtx, p, op, cap, req.Args); err != nil {
				return nil, err
			}
			data, err := r.plan(name, cap, req.Args, p)
			if req.Paginate && err == nil {
				plan := data.(CallPlan)
				plan.Pagination = &req.Pagination
				data = plan
			}
			return data, err
		}
		if req.Action == "validate" {
			if err := validateContract(metadataCtx, p, op, cap, req.Args); err != nil {
				return nil, err
			}
			return map[string]any{"id": req.Target, "valid": true, "invoked": false}, nil
		}
		return cap, nil
	case "request":
		cfg, ok := r.config.Providers[req.Target]
		cfg.resolver = r.credentials
		if err := validateAuthBindings(cfg, r.config.Credentials); err != nil {
			return nil, err
		}
		if !ok || !(cfg.Type == "http" || cfg.Type == "openapi") {
			return nil, InvalidArgument("request requires an http or openapi provider")
		}
		if err := requireNamedOpenAPIOperation(cfg); err != nil {
			return nil, err
		}
		if len(cfg.Allow) > 0 {
			return nil, NewFault("PERMISSION_DENIED", "raw requests disabled when provider has an operation allowlist", "Use call with an explicitly allowed operation.", nil)
		}
		if cfg.URL == "" {
			if cfg.Type != "openapi" {
				return nil, errors.New("raw requests require a provider url")
			}
			var err error
			cfg, err = r.resolvedOpenAPIConfig(ctx, req.Target)
			if err != nil {
				return nil, err
			}
		}
		if req.Body != nil && req.Args != nil {
			return nil, InvalidArgument("request body and args cannot be combined")
		}
		body := req.Body
		if req.Args != nil {
			var err error
			body, err = json.Marshal(req.Args)
			if err != nil {
				return nil, InvalidArgument("request args are not valid JSON")
			}
		}
		if req.Paginate {
			if strings.ToUpper(req.Method) != "GET" || body != nil {
				return nil, InvalidArgument("pagination requires GET without a body")
			}
			rule, err := rawPaginationRule(cfg, req.Path)
			if err != nil {
				return nil, err
			}
			initial, err := buildHTTPRequest(ctx, cfg, req.Method, req.Path, nil, req.Headers, req.HTTPQuery, r.maxBytes)
			if err != nil {
				return nil, err
			}
			return paginateHTTPRequest(initial, cfg, rule, req.Pagination, r.maxBytes, nil)
		}
		return requestWithOptions(ctx, cfg, req.Method, req.Path, body, req.Headers, req.HTTPQuery, r.maxBytes)
	default:
		return nil, InvalidArgument("unknown action")
	}
}

type DiscoveryFailure struct {
	Provider string `json:"provider"`
	Code     string `json:"code"`
	Hint     string `json:"hint"`
}
type DiscoveryResult struct {
	Items    []Capability       `json:"items"`
	Complete bool               `json:"complete"`
	Failures []DiscoveryFailure `json:"failures"`
}

type rawProvider struct{}

func (*rawProvider) Discover(context.Context) ([]Capability, error) { return []Capability{}, nil }
func (*rawProvider) Invoke(context.Context, string, map[string]any) (any, error) {
	return nil, errors.New("use request for an HTTP provider")
}
func (*rawProvider) Close() error { return nil }

// WithMetadata carries execution metadata without changing the business data shape.
type WithMetadata struct {
	Data any
	Meta map[string]any
}

type Envelope struct {
	Meta  map[string]any `json:"meta,omitempty"`
	OK    bool           `json:"ok"`
	Data  any            `json:"data,omitempty"`
	Error string         `json:"error,omitempty"`
	Code  string         `json:"code,omitempty"`
	Hint  string         `json:"hint,omitempty"`
}

func Encode(data any, err error) []byte {
	e := Envelope{OK: err == nil, Data: data}
	if wrapped, ok := data.(WithMetadata); ok {
		e.Data, e.Meta = wrapped.Data, wrapped.Meta
	}
	if err != nil {
		e.Error = err.Error()
		e.Code, e.Hint = ErrorDetails(err)
	}
	b, encodeErr := json.Marshal(e)
	if encodeErr != nil {
		return []byte(`{"ok":false,"error":"result is not JSON serializable","code":"INTERNAL_ERROR","hint":"Report the failing operation and response type."}`)
	}
	return b
}
