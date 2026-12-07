package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type cachedCatalog struct {
	raw        []byte
	expires    time.Time
	generation uint64
}
type catalogResult struct {
	caps []Capability
	err  error
}

// Cache only anonymous remote metadata. Dynamic/private credentials and stdio's
// inherited environment can change principal without changing config aliases.
// Those catalogs deliberately stay live instead of crossing identity contexts.
func cacheEligible(c ProviderConfig) bool {
	sourceCtx := hostutil.WithSourceAccess(context.Background(), c.sourceAccess)
	if hostutil.HasSourceBinding(sourceCtx, c.Spec) || hostutil.HasSourceBinding(sourceCtx, c.CatalogSource) {
		return false
	}
	if OAuthConfig(c) != nil || len(c.AuthBindings) > 0 || c.BearerCredential != "" || len(c.Headers) > 0 || len(c.HeaderCredentials) > 0 || len(c.Env) > 0 || len(c.EnvCredentials) > 0 || c.Transport == "stdio" {
		return false
	}
	parsed, _ := url.Parse(c.URL)
	if parsed != nil && parsed.RawQuery != "" {
		return false
	}
	return c.Type == "openapi" || (c.Type == "mcp" && (c.Transport == "http" || c.Transport == "sse"))
}
func (r *Runtime) invalidateCatalog(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.generations[name]++
	r.removeCached(name)
}

// Caller holds r.mu. The budget bounds serialized cache storage, not total RSS.
func (r *Runtime) removeCached(name string) {
	if entry, ok := r.catalogs[name]; ok {
		r.cacheBytes -= int64(len(entry.raw))
		delete(r.catalogs, name)
	}
}
func (r *Runtime) storeCached(name string, entry cachedCatalog) {
	r.removeCached(name)
	size := int64(len(entry.raw))
	if size > r.options.CatalogMaxBytes {
		return
	}
	for r.cacheBytes+size > r.options.CatalogMaxBytes {
		oldest := ""
		var expires time.Time
		for key, value := range r.catalogs {
			if oldest == "" || value.expires.Before(expires) || (value.expires.Equal(expires) && key < oldest) {
				oldest, expires = key, value.expires
			}
		}
		if oldest == "" {
			return
		}
		r.removeCached(oldest)
	}
	r.catalogs[name] = entry
	r.cacheBytes += size
}
func decodeCatalog(raw []byte) ([]Capability, error) {
	var caps []Capability
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	err := dec.Decode(&caps)
	return caps, err
}
func (r *Runtime) cached(name string, refresh bool) ([]Capability, bool) {
	if refresh || r.options.CatalogTTL <= 0 || !cacheEligible(r.config.Providers[name]) {
		r.recordCache("bypassed")
		return nil, false
	}
	r.mu.Lock()
	entry, ok := r.catalogs[name]
	valid := ok && time.Now().Before(entry.expires) && entry.generation == r.generations[name] && !r.closed
	if ok && !valid {
		r.removeCached(name)
	}
	r.mu.Unlock()
	if !valid {
		r.recordCache("miss")
		return nil, false
	}
	caps, err := decodeCatalog(entry.raw)
	if err == nil {
		r.recordCache("hit")
	} else {
		r.recordCache("miss")
	}
	return caps, err == nil
}
func (r *Runtime) catalog(ctx context.Context, name string, refresh bool) ([]Capability, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := r.config.Providers[name]; !ok {
		return nil, NewFault("NOT_FOUND", "unknown provider", "Run list to discover configured provider names.", nil)
	}
	if caps, ok := r.cached(name, refresh); ok {
		return caps, nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, runtimeClosed()
	}
	gate := r.catalogGates[name]
	if gate == nil {
		gate = make(chan struct{}, 1)
		r.catalogGates[name] = gate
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
	if refresh {
		r.invalidateCatalog(name)
	}
	if caps, ok := r.cached(name, refresh); ok {
		return caps, nil
	}
	select {
	case r.discoverySlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.lifetime.Done():
		return nil, runtimeClosed()
	}
	defer func() { <-r.discoverySlots }()
	child, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.lifetime, cancel)
	defer func() { stop(); cancel() }()
	ctx = child
	p, err := r.loadProvider(ctx, name, refresh || (r.options.CatalogTTL > 0 && r.config.Providers[name].Type == "openapi"))
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	generation := r.generations[name]
	r.mu.Unlock()
	caps, err := p.Discover(ctx)
	if err != nil && r.config.Providers[name].Type == "mcp" && brokenSession(err) && ctx.Err() == nil {
		r.retireProvider(name, p)
		p, err = r.provider(ctx, name)
		if err == nil {
			r.mu.Lock()
			generation = r.generations[name]
			r.mu.Unlock()
			caps, err = p.Discover(ctx)
			if err != nil && brokenSession(err) {
				r.retireProvider(name, p)
				if ctx.Err() == nil {
					err = NewFault("CONNECTION_LOST", "MCP metadata connection lost after one recovery attempt", "Check the provider connection. Recovery was bounded to one replacement; no business operation was sent.", err)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if r.options.CatalogTTL > 0 && cacheEligible(r.config.Providers[name]) {
		raw, err := json.Marshal(caps)
		if err == nil && int64(len(raw)) <= r.maxBytes {
			r.mu.Lock()
			if !r.closed && generation == r.generations[name] {
				r.storeCached(name, cachedCatalog{raw: raw, expires: time.Now().Add(r.options.CatalogTTL), generation: generation})
			}
			r.mu.Unlock()
			// Return the same JSON representation on misses and hits. A caller cannot
			// mutate a cached map through a returned capability.
			if result, err := decodeCatalog(raw); err == nil {
				return result, nil
			}
		}
	}
	return caps, nil
}
func (r *Runtime) discoverProviders(ctx context.Context, names []string, refresh bool) []catalogResult {
	results := make([]catalogResult, len(names))
	jobs := make(chan int, len(names))
	for i := range names {
		jobs <- i
	}
	close(jobs)
	workers := r.options.DiscoveryConcurrency
	if workers > len(names) {
		workers = len(names)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				child := ctx
				cancel := func() {}
				if r.options.ProviderTimeout > 0 {
					child, cancel = context.WithTimeout(ctx, r.options.ProviderTimeout)
				}
				results[i].caps, results[i].err = r.catalog(child, names[i], refresh)
				cancel()
			}
		}()
	}
	wg.Wait()
	return results
}

type ProviderSummary struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

func (r *Runtime) searchProviders(req Request) (any, error) {
	names := []string{}
	for name := range r.config.Providers {
		if req.Target == "" || req.Target == name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if req.Target != "" && len(names) == 0 {
		return nil, NewFault("NOT_FOUND", "unknown provider", "Run list to discover configured provider names.", nil)
	}
	caps := []Capability{}
	for _, name := range names {
		cfg := r.config.Providers[name]
		text := strings.Join([]string{cfg.Description, strings.Join(cfg.Keywords, " "), strings.Join(cfg.SkillDescriptions, " ")}, " ")
		caps = append(caps, Capability{ID: name + "._provider", Description: text})
	}
	if req.Match == "substring" {
		matches := []Capability{}
		for _, c := range caps {
			if strings.Contains(strings.ToLower(c.ID+" "+c.Description), strings.ToLower(req.Query)) {
				matches = append(matches, c)
			}
		}
		caps = matches
	} else {
		index, err := NewSearchIndexWithAliases(caps, nil, r.config.SearchAliases)
		if err != nil {
			return nil, err
		}
		caps = index.Search(req.Query)
	}
	if req.Limit > 0 && len(caps) > req.Limit {
		caps = caps[:req.Limit]
	}
	out := []ProviderSummary{}
	for _, c := range caps {
		name, _, _ := strings.Cut(c.ID, ".")
		cfg := r.config.Providers[name]
		desc := cfg.Description
		if desc == "" && len(cfg.SkillDescriptions) > 0 {
			desc = cfg.SkillDescriptions[0]
		}
		if !req.Full {
			desc = compactDescription(desc, 180)
		}
		out = append(out, ProviderSummary{name, cfg.Type, desc})
	}
	return out, nil
}
