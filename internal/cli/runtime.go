package cli

import (
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

func newRuntime(cfg capability.Config, o *options) *capability.Runtime {
	return capability.NewWithOptions(o.profiledConfig(cfg), o.maxBytes, credentials.New(cfg.Credentials, o.credentialStore), capability.RuntimeOptions{CatalogTTL: o.catalogTTL, CatalogMaxBytes: o.catalogMaxBytes, DiscoveryConcurrency: o.discoveryConcurrency, ProviderTimeout: o.providerTimeout})
}
