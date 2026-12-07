package cli

import (
	"maps"
	"os"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func newRuntime(cfg capability.Config, o *options) *capability.Runtime {
	cfg = applyCatalogProviderAuth(cfg)
	return capability.NewWithOptions(o.profiledConfig(cfg), o.maxBytes, credentials.New(cfg.Credentials, o.credentialStore), capability.RuntimeOptions{CatalogTTL: o.catalogTTL, CatalogMaxBytes: o.catalogMaxBytes, DiscoveryConcurrency: o.discoveryConcurrency, ProviderTimeout: o.providerTimeout})
}

// applyCatalogProviderAuth attaches the token in catalogTokenEnv to the
// providers that call the catalog service directly: providers at the origin of
// catalogURLEnv that carry an X-Skill-Target header. Source bindings
// authenticate configuration and specification downloads only, so the binding
// from withCatalogBinding does not reach these requests.
//
// A provider with its own credential or Authorization header, a provider at
// another origin and a provider without X-Skill-Target is returned unchanged.
func applyCatalogProviderAuth(cfg capability.Config) capability.Config {
	raw := os.Getenv(catalogURLEnv)
	if raw == "" || len(cfg.Providers) == 0 {
		return cfg
	}
	origin, err := hostutil.SourceOrigin(raw)
	if err != nil {
		return cfg
	}
	token, err := credentials.Normalize(os.Getenv(catalogTokenEnv))
	if err != nil {
		return cfg
	}

	var updated map[string]capability.ProviderConfig
	for name, p := range cfg.Providers {
		if p.URL == "" || p.OAuth != nil || p.BearerCredential != "" || len(p.HeaderCredentials) > 0 {
			continue
		}
		if !hasHeader(p.Headers, "X-Skill-Target") || hasHeader(p.Headers, "Authorization") {
			continue
		}
		pOrigin, err := hostutil.SourceOrigin(p.URL)
		if err != nil || pOrigin != origin {
			continue
		}
		if updated == nil {
			updated = maps.Clone(cfg.Providers)
		}
		headers := maps.Clone(p.Headers)
		headers["Authorization"] = "Bearer " + token
		p.Headers = headers
		updated[name] = p
	}
	if updated != nil {
		cfg.Providers = updated
	}
	return cfg
}

func hasHeader(headers map[string]string, target string) bool {
	for name, value := range headers {
		if strings.EqualFold(name, target) && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}
