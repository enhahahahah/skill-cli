package cli

import (
	"context"
	"reflect"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

func setConfigSelection(o *options, config string, explicit bool) error {
	o.config, o.configExplicit, o.bundleName = config, explicit, ""
	if !explicit {
		return nil
	}
	if strings.TrimSpace(config) == "" {
		return capability.InvalidArgument("configuration selector is empty")
	}
	if !strings.ContainsAny(config, "/\\:") && !strings.HasSuffix(strings.ToLower(config), ".json") && config != "." && config != ".." {
		o.bundleName = config
	}
	return nil
}

func loadSelectedConfig(ctx context.Context, o *options) (capability.Config, error) {
	if o.bundleName != "" {
		return loadNamedBundle(ctx, o, o.bundleName)
	}
	if o.configExplicit {
		return capability.LoadConfigContext(ctx, o.config)
	}
	cfg, _, err := loadRegistrySnapshot(o)
	return cfg, err
}
func loadRegistrySnapshot(o *options) (capability.Config, map[string]installedProvider, error) {
	records, err := readRegistry(o)
	cfg := capability.Config{SchemaVersion: 1, Providers: map[string]capability.ProviderConfig{}}
	if err != nil {
		return cfg, nil, err
	}
	for _, rec := range records {
		cfg.Providers[rec.Name] = rec.Config.Providers[rec.Name]
		if err := mergeRegistryPolicy(&cfg, rec.Config); err != nil {
			return cfg, nil, err
		}
	}
	return cfg, records, capability.ValidateSearchAliases(cfg.SearchAliases)
}

func mergeRegistryPolicy(dst *capability.Config, src capability.Config) error {
	if len(src.Credentials) > 0 && dst.Credentials == nil {
		dst.Credentials = map[string]credentials.Definition{}
	}
	for name, def := range src.Credentials {
		if old, ok := dst.Credentials[name]; ok && !reflect.DeepEqual(old, def) {
			return capability.InvalidArgument("conflicting installed credential definitions")
		}
		dst.Credentials[name] = def
	}
	if len(src.SearchAliases) > 0 && dst.SearchAliases == nil {
		dst.SearchAliases = map[string][]string{}
	}
	for name, targets := range src.SearchAliases {
		if old, ok := dst.SearchAliases[name]; ok && !reflect.DeepEqual(old, targets) {
			return capability.InvalidArgument("conflicting installed search aliases")
		}
		dst.SearchAliases[name] = targets
	}
	return nil
}
func loadInvocationConfig(ctx context.Context, o *options, req capability.Request) (capability.Config, error) {
	return loadSelectedConfig(ctx, o)
}
