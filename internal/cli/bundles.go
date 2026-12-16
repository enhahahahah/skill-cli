package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/outputs"
)

const maxBundleBytes = 64 << 20

type bundleSpec struct {
	Digest string `json:"sha256"`
	ETag   string `json:"etag,omitempty"`
}

type installedBundle struct {
	SchemaVersion       int                                `json:"schema_version"`
	Name                string                             `json:"name"`
	Source              string                             `json:"source"`
	ETag                string                             `json:"etag,omitempty"`
	Config              json.RawMessage                    `json:"config"`
	Specs               map[string]bundleSpec              `json:"specs"`
	Capabilities        map[string][]capability.Capability `json:"capabilities,omitempty"`
	Reference           bool                               `json:"reference,omitempty"`
	OpenAPIRouteVersion int                                `json:"openapi_route_version,omitempty"`
}

func bundleDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func bundleFilename(name string) string {
	return bundleDigest([]byte(name)) + ".json"
}

func bundleSpecPath(dir, digest string) string {
	return filepath.Join(dir, "specs", digest+".json")
}

func validBundleDigest(digest string) bool {
	raw, err := hex.DecodeString(digest)
	return err == nil && len(raw) == sha256.Size
}

func readBundleFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, capability.InvalidArgument("installed configuration exceeds byte limit")
	}
	return data, nil
}

func readBundles(o *options) (map[string]installedBundle, error) {
	dir, err := registryDir(o)
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "bundles")
	bundles := map[string]installedBundle{}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return bundles, nil
	}
	if err != nil {
		return nil, localConfigFailure("cannot list installed bundles", configReadHint, err)
	}
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := readBundleFile(filepath.Join(dir, file.Name()), maxBundleBytes)
		if err != nil {
			return nil, localConfigFailure("cannot read installed bundle", configReadHint, err)
		}
		var b installedBundle
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&b) != nil || decoder.Decode(new(any)) != io.EOF ||
			b.SchemaVersion != 1 || !capability.ValidConfigName(b.Name) ||
			file.Name() != bundleFilename(b.Name) || len(b.Config) == 0 {
			return nil, capability.NewFault("CONFIG_ERROR", "installed bundle record is invalid", "Re-import the affected configuration.", nil)
		}
		bundles[b.Name] = b
	}
	return bundles, nil
}

func parseBundleConfig(ctx context.Context, raw []byte, source string) (capability.Config, error) {
	cfg, err := capability.ParseConfigContext(ctx, raw, source)
	if err != nil {
		if hostutil.HasSourceBinding(ctx, source) {
			return cfg, capability.NewFault("CONFIG_ERROR", "private configuration validation failed", "Check the configuration fields; private response details are omitted.", nil)
		}
		return cfg, err
	}
	if len(cfg.Providers) == 0 {
		return cfg, capability.InvalidArgument("configuration must contain at least one provider")
	}
	return cfg, nil
}

func loadBundleConfig(ctx context.Context, o *options, b installedBundle) (capability.Config, error) {
	dir, err := registryDir(o)
	if err != nil {
		return capability.Config{}, err
	}
	cfg, err := parseBundleConfig(ctx, b.Config, b.Source)
	if err != nil {
		return cfg, err
	}
	for name, p := range cfg.Providers {
		if p.Type != "openapi" || b.Reference {
			continue
		}
		snapshot := b.Specs[p.Spec]
		if !validBundleDigest(snapshot.Digest) {
			return cfg, capability.NewFault("CONFIG_ERROR", "installed spec snapshot is missing", "Re-import or update the configuration.", nil)
		}
		cfg.Providers[name] = bundleSnapshotProvider(p, dir, snapshot)
	}
	return cfg, nil
}

func listBundleNames(o *options) ([]string, error) {
	bundles, err := readBundles(o)
	if err != nil {
		return nil, err
	}
	providers, err := readSingleProviders(o)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(bundles)+len(providers))
	for name := range bundles {
		names = append(names, name)
	}
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func loadNamedBundle(ctx context.Context, o *options, name string) (capability.Config, error) {
	bundles, err := readBundles(o)
	if err != nil {
		return capability.Config{}, err
	}
	if b, ok := bundles[name]; ok {
		return loadBundleConfig(ctx, o, b)
	}
	singles, err := readSingleProviders(o)
	if err != nil {
		return capability.Config{}, err
	}
	if rec, ok := singles[name]; ok {
		return rec.Config, nil
	}
	return capability.Config{}, capability.NewFault("SKILL_CONFIG_NOT_FOUND", "installed configuration not found", "Use list to inspect installed providers, or import the configuration first.", nil)
}

func sortedProviderNames(providers map[string]capability.ProviderConfig) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func prepareBundle(ctx context.Context, o *options, b installedBundle, prior installedBundle, force bool) (installedBundle, capability.Config, error) {
	cfg, err := parseBundleConfig(ctx, b.Config, b.Source)
	if err != nil {
		return b, cfg, err
	}
	dir, err := registryDir(o)
	if err != nil {
		return b, cfg, err
	}
	stage, err := os.MkdirTemp("", "skill-cli-bundle-stage-")
	if err != nil {
		return b, cfg, localConfigFailure("cannot create temporary specification directory", configTempHint, err)
	}
	defer os.RemoveAll(stage)
	if b.Reference {
		prior.Specs = nil
	}
	remaining := int64(maxBundleBytes)
	b.Specs = map[string]bundleSpec{}
	b.Capabilities = map[string][]capability.Capability{}
	staged := cfg
	staged.Providers = make(map[string]capability.ProviderConfig, len(cfg.Providers))
	for _, name := range sortedProviderNames(cfg.Providers) {
		p := cfg.Providers[name]
		if p.Type != "openapi" {
			staged.Providers[name] = p
			continue
		}
		if snap, ok := b.Specs[p.Spec]; ok {
			staged.Providers[name] = bundleSnapshotProvider(p, stage, snap)
			continue
		}
		snap, size, err := fetchBundleSpec(ctx, min(o.maxBytes, remaining), name, p, dir, stage, prior.Specs[p.Spec], force)
		if err != nil {
			return b, cfg, err
		}
		remaining -= size
		b.Specs[p.Spec] = snap
		staged.Providers[name] = bundleSnapshotProvider(p, stage, snap)
	}
	r := newRuntime(staged, o)
	defer r.Close()
	for _, name := range sortedProviderNames(staged.Providers) {
		p := staged.Providers[name]
		if p.Type == "http" {
			if err := hostutil.RemoteURL(p.URL); err != nil {
				return b, cfg, bundleProviderFailure("invalid HTTP provider URL", name, err)
			}
			continue
		}
		caps, err := r.ExportCatalog(ctx, name)
		if err != nil {
			return b, cfg, bundleProviderFailure("provider validation or discovery failed", name, err)
		}
		if !b.Reference && publicInstalledCatalog(p, o) {
			b.Capabilities[name] = caps
			if p.Type == "openapi" {
				b.OpenAPIRouteVersion = openAPIRouteCatalogVersion
			}
		}
	}
	if b.Reference {
		b.Specs = nil
		return b, cfg, nil
	}
	for _, name := range sortedProviderNames(cfg.Providers) {
		p := cfg.Providers[name]
		if p.Type != "openapi" {
			continue
		}
		snap := b.Specs[p.Spec]
		if err := promoteBundleSpec(dir, stage, snap, o.maxBytes); err != nil {
			return b, cfg, localConfigFailure("could not save validated specification for provider "+name, configWriteHint, err)
		}
		staged.Providers[name] = bundleSnapshotProvider(p, dir, snap)
	}
	return b, staged, nil
}

func bundleProviderFailure(message, name string, err error) error {
	code, hint := capability.ErrorDetails(err)
	if code == "" {
		code = "CONFIG_ERROR"
	}
	return capability.NewFault(code, fmt.Sprintf("%s for provider %s", message, name), hint, nil)
}

func bundleSnapshotProvider(p capability.ProviderConfig, dir string, snap bundleSpec) capability.ProviderConfig {
	if strings.HasPrefix(p.Spec, "http://") || strings.HasPrefix(p.Spec, "https://") {
		p.SpecBaseURL = p.Spec
	}
	p.Spec = bundleSpecPath(dir, snap.Digest)
	return p
}

func fetchBundleSpec(ctx context.Context, limit int64, name string, p capability.ProviderConfig, cacheDir, stageDir string, old bundleSpec, force bool) (bundleSpec, int64, error) {
	if limit <= 0 {
		return bundleSpec{}, 0, capability.InvalidArgument("configuration specifications exceed aggregate byte limit")
	}
	var data []byte
	var tag string
	if strings.HasPrefix(p.Spec, "http://") || strings.HasPrefix(p.Spec, "https://") {
		if !force && validBundleDigest(old.Digest) {
			data, _ = readBundleFile(bundleSpecPath(cacheDir, old.Digest), limit)
			if data != nil && bundleDigest(data) == old.Digest {
				tag = old.ETag
			}
		}
		got, err := hostutil.FetchVersionedSource(ctx, p.Spec, limit, p.CatalogSource, tag)
		if err != nil {
			return bundleSpec{}, 0, bundleProviderFailure("spec download or verification failed", name, err)
		}
		if !got.NotModified {
			data, tag = got.Data, got.ETag
		}
	} else {
		var err error
		data, err = readBundleFile(p.Spec, limit)
		if err != nil {
			return bundleSpec{}, 0, localConfigFailure("cannot read specification for provider "+name, configReadHint, err)
		}
	}
	digest := bundleDigest(data)
	if err := writeBundleSpec(stageDir, digest, data); err != nil {
		return bundleSpec{}, 0, localConfigFailure("cannot stage specification for provider "+name, configTempHint, err)
	}
	return bundleSpec{Digest: digest, ETag: tag}, int64(len(data)), nil
}

func writeBundleSpec(dir, digest string, data []byte) error {
	path := bundleSpecPath(dir, digest)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return hostutil.AtomicWrite(path, data, 0600)
}

func promoteBundleSpec(dir, stage string, spec bundleSpec, limit int64) error {
	if old, err := readBundleFile(bundleSpecPath(dir, spec.Digest), limit); err == nil && bundleDigest(old) == spec.Digest {
		return nil
	}
	data, err := readBundleFile(bundleSpecPath(stage, spec.Digest), limit)
	if err != nil {
		return err
	}
	if bundleDigest(data) != spec.Digest {
		return capability.InvalidArgument("staged specification digest does not match")
	}
	return writeBundleSpec(dir, spec.Digest, data)
}

func commitBundle(ctx context.Context, o *options, b installedBundle, prior *installedBundle, cfg capability.Config) error {
	dir, err := registryDir(o)
	if err != nil {
		return err
	}
	metaDir := filepath.Join(dir, "bundles")
	if err = os.MkdirAll(metaDir, 0700); err != nil {
		return localConfigFailure("cannot create bundle directory", configWriteHint, err)
	}
	lock := flock.New(filepath.Join(dir, "install.lock"))
	locked, err := lock.TryLockContext(ctx, 20*time.Millisecond)
	if err != nil {
		return localConfigFailure("cannot lock installation registry", configWriteHint, err)
	}
	if !locked {
		return capability.InvalidArgument("registry installation is busy")
	}
	defer lock.Close()
	current, err := readBundles(o)
	if err != nil {
		return err
	}
	atName, exists := current[b.Name]
	if prior == nil && exists || prior != nil && (!exists || !reflect.DeepEqual(atName, *prior)) {
		return capability.NewFault("CONFIG_CHANGED", "configuration changed during installation", "Inspect the current installation and retry.", nil)
	}
	singles, err := readSingleProviders(o)
	if err != nil {
		return err
	}
	names := make(map[string]bool, len(singles))
	policy := capability.Config{}
	for name, single := range singles {
		if strings.EqualFold(name, b.Name) {
			return capability.NewFault("NAME_CONFLICT", "installation name already belongs to a provider", "Supply another --name.", nil)
		}
		names[strings.ToLower(name)] = true
		if err := mergeRegistryPolicy(&policy, single.Config); err != nil {
			return err
		}
	}
	for name, installed := range current {
		if name == b.Name {
			continue
		}
		if strings.EqualFold(name, b.Name) {
			return capability.NewFault("NAME_CONFLICT", "installation names conflict", "Supply another --name.", nil)
		}
		other, err := parseBundleConfig(ctx, installed.Config, installed.Source)
		if err != nil {
			return err
		}
		for provider := range other.Providers {
			names[strings.ToLower(provider)] = true
		}
		if err := mergeRegistryPolicy(&policy, other); err != nil {
			return err
		}
	}
	for _, name := range sortedProviderNames(cfg.Providers) {
		key := strings.ToLower(name)
		if names[key] {
			return capability.NewFault("NAME_CONFLICT", "provider name already exists: "+name, "Use a configuration with distinct provider names.", nil)
		}
		names[key] = true
	}
	if err := mergeRegistryPolicy(&policy, cfg); err != nil {
		return err
	}
	if err := capability.ValidateSearchAliases(policy.SearchAliases); err != nil {
		return err
	}
	return saveBundleRecord(metaDir, b)
}

func saveBundleRecord(dir string, b installedBundle) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(data) > maxBundleBytes {
		return capability.InvalidArgument("installed configuration exceeds byte limit")
	}
	return localConfigFailure("cannot save installed bundle", configWriteHint, hostutil.AtomicWrite(filepath.Join(dir, bundleFilename(b.Name)), data, 0600))
}

// The caller holds the same registry lock used for bundle installation.
func refreshBundleOpenAPICatalog(o *options, dir string, rec installedProvider) error {
	bundles, err := readBundles(o)
	if err != nil {
		return err
	}
	b, ok := bundles[rec.bundle]
	if !ok || b.Reference {
		return nil
	}
	if b.OpenAPIRouteVersion != openAPIRouteCatalogVersion {
		for name, p := range rec.Config.Providers {
			if p.Type == "openapi" {
				delete(b.Capabilities, name)
			}
		}
		b.OpenAPIRouteVersion = openAPIRouteCatalogVersion
	}
	if b.Capabilities == nil {
		b.Capabilities = map[string][]capability.Capability{}
	}
	b.Capabilities[rec.Name] = rec.Capabilities
	return saveBundleRecord(filepath.Join(dir, "bundles"), b)
}

func installBundle(c *cobra.Command, ctx context.Context, o *options, source string, got hostutil.SourceVersion, name, out string, replace, reference bool) error {
	cfg, err := parseBundleConfig(ctx, got.Data, source)
	if err != nil {
		return err
	}
	if name == "" {
		name = cfg.Name
		if name == "" {
			name = inferredName("", source)
		}
	}
	if !capability.ValidConfigName(name) {
		return capability.InvalidArgument("configuration installation requires a valid name; supply --name")
	}
	if out != "" && !replace {
		if _, err := os.Lstat(out); err == nil {
			return capability.InvalidArgument("configuration output already exists; use --replace")
		} else if !errors.Is(err, os.ErrNotExist) {
			return localConfigFailure("cannot export configuration", configExportHint, err)
		}
	}
	bundles, err := readBundles(o)
	if err != nil {
		return err
	}
	old, exists := bundles[name]
	if out == "" && exists && old.Source != source {
		return capability.NewFault("NAME_CONFLICT", "configuration name is installed from another source", "Supply another --name.", nil)
	}
	if out == "" && exists && !replace {
		oldCfg, err := parseBundleConfig(ctx, old.Config, old.Source)
		if err != nil {
			return err
		}
		return printResult(c, o, bundleReceipt(old, oldCfg, "installed"), nil)
	}
	b := installedBundle{SchemaVersion: 1, Name: name, Source: source, Config: got.Data, ETag: got.ETag, Reference: reference}
	b, staged, err := prepareBundle(ctx, o, b, installedBundle{}, true)
	if err != nil {
		return err
	}
	if out != "" {
		if reference {
			staged = cfg
		}
		if err = exportBundleConfig(o, out, staged, b, replace); err != nil {
			return err
		}
		receipt := bundleReceipt(b, cfg, "exported")
		receipt["path"] = out
		receipt["next"] = []map[string]any{{"argv": []string{"skill-cli", "--conf", out, "list"}}}
		return printResult(c, o, receipt, nil)
	}
	var prior *installedBundle
	if exists {
		prior = &old
	}
	if err = commitBundle(ctx, o, b, prior, cfg); err != nil {
		return err
	}
	return printResult(c, o, bundleReceipt(b, cfg, "installed"), nil)
}

func bundleReceipt(b installedBundle, cfg capability.Config, state string) map[string]any {
	receipt := map[string]any{"name": b.Name, "type": "config", "state": state, "providers": sortedProviderNames(cfg.Providers)}
	if cfg.Revision > 0 {
		receipt["revision"] = cfg.Revision
	}
	receipt["next"] = []map[string]any{{"argv": []string{"skill-cli", "--conf", b.Name, "list"}}}
	return receipt
}

func exportBundleConfig(o *options, out string, cfg capability.Config, b installedBundle, replace bool) error {
	if err := localOutput(out); err != nil {
		return err
	}
	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return localConfigFailure("cannot export configuration", configExportHint, err)
	}
	if !b.Reference {
		for name, p := range cfg.Providers {
			if p.Type != "openapi" {
				continue
			}
			raw, err := readBundleFile(p.Spec, o.maxBytes)
			if err != nil {
				return localConfigFailure("cannot read specification for export", configReadHint, err)
			}
			rel := filepath.Join(".skill-cli-specs", bundleDigest(raw)+".json")
			path := filepath.Join(dir, rel)
			if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return localConfigFailure("cannot create specification directory", configExportHint, err)
			}
			if err = hostutil.AtomicWrite(path, raw, 0600); err != nil {
				return localConfigFailure("cannot export specification", configExportHint, err)
			}
			p.Spec = rel
			cfg.Providers[name] = p
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return localConfigFailure("cannot export configuration", configExportHint, outputs.WriteFile(out, data, replace))
}
