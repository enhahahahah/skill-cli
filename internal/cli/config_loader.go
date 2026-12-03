package cli

import (
	"context"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
	"reflect"
)

func loadSelectedConfig(ctx context.Context, o *options) (capability.Config, error) {
	if o.configExplicit {
		return capability.LoadConfigContext(ctx, o.config)
	}
	cfg, _, err := loadRegistrySnapshot(o)
	return cfg, err
}
func loadRegistrySnapshot(o *options) (capability.Config, map[string]installedProvider, error) {
	records, err := readRegistry(o)
	cfg := capability.Config{SchemaVersion: 1, Providers: map[string]capability.ProviderConfig{}, Credentials: map[string]credentials.Definition{}}
	if err != nil {
		return cfg, nil, err
	}
	for _, rec := range records {
		cfg.Providers[rec.Name] = rec.Config.Providers[rec.Name]
		for name, def := range rec.Config.Credentials {
			if old, ok := cfg.Credentials[name]; ok && !reflect.DeepEqual(old, def) {
				return cfg, nil, capability.InvalidArgument("conflicting installed credential definitions")
			}
			cfg.Credentials[name] = def
		}
	}
	return cfg, records, nil
}
func loadInvocationConfig(ctx context.Context, o *options, req capability.Request) (capability.Config, error) {
	return loadSelectedConfig(ctx, o)
}
