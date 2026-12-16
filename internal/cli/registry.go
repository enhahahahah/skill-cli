package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/gofrs/flock"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

// Increase when an OpenAPI catalog must be rebuilt from its saved spec.
const openAPIRouteCatalogVersion = 1

type installedProvider struct {
	SchemaVersion       int                     `json:"schema_version"`
	Name                string                  `json:"name"`
	Source              string                  `json:"source"`
	SourceETag          string                  `json:"source_etag,omitempty"`
	Config              capability.Config       `json:"config"`
	Capabilities        []capability.Capability `json:"capabilities"`
	OpenAPIRouteVersion int                     `json:"openapi_route_version,omitempty"`
	bundle              string
}

func registryDir(o *options) (string, error) {
	p, err := settingsPath()
	if err != nil {
		return "", settingsReadError(err)
	}
	id := o.profileID
	if id == "" {
		id = "default"
	}
	return filepath.Join(filepath.Dir(p), "profiles", id), nil
}
func readRegistry(o *options) (map[string]installedProvider, error) {
	records, err := readSingleProviders(o)
	if err != nil {
		return nil, err
	}
	bundles, err := readBundles(o)
	if err != nil {
		return nil, err
	}
	ctx := hostutil.WithSourceAccess(context.Background(), o.sourceAccess)
	for alias, b := range bundles {
		cfg, err := loadBundleConfig(ctx, o, b)
		if err != nil {
			return nil, err
		}
		for name := range cfg.Providers {
			if _, ok := records[name]; ok {
				return nil, capability.NewFault("NAME_CONFLICT", "conflicting installed provider name", "Select an installation explicitly to inspect its providers.", nil)
			}
			caps := b.Capabilities[name]
			if cfg.Providers[name].Type == "openapi" && b.OpenAPIRouteVersion != openAPIRouteCatalogVersion {
				caps = nil
			}
			records[name] = installedProvider{Name: name, Source: b.Source, Config: cfg, Capabilities: caps, bundle: alias}
		}
	}
	return records, nil
}

func readSingleProviders(o *options) (map[string]installedProvider, error) {
	dir, err := registryDir(o)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "providers"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]installedProvider{}, nil
	}
	if err != nil {
		return nil, localConfigFailure("cannot list installed providers", configReadHint, err)
	}
	records := map[string]installedProvider{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		file, err := os.Open(filepath.Join(dir, "providers", entry.Name()))
		if err != nil {
			return nil, localConfigFailure("cannot read installed provider", configReadHint, err)
		}
		data, err := io.ReadAll(io.LimitReader(file, (64<<20)+1))
		file.Close()
		if err != nil {
			return nil, localConfigFailure("cannot read installed provider", configReadHint, err)
		}
		if len(data) > 64<<20 {
			return nil, capability.InvalidArgument("installed catalog exceeds limit")
		}
		var rec installedProvider
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&rec); err != nil || decoder.Decode(new(any)) != io.EOF {
			return nil, capability.NewFault("CONFIG_ERROR", "installed provider record is invalid", "Re-import the affected provider.", nil)
		}
		if rec.SchemaVersion != 1 || rec.Name+".json" != entry.Name() || !installedName.MatchString(rec.Name) || len(rec.Config.Providers) != 1 || rec.Config.Providers[rec.Name].Type == "" {
			return nil, capability.InvalidArgument("invalid installed provider record")
		}
		configBytes, err := json.Marshal(rec.Config)
		if err != nil {
			return nil, err
		}
		ctx := hostutil.WithSourceAccess(context.Background(), o.sourceAccess)
		rec.Config, err = capability.ParseConfigContext(ctx, configBytes, filepath.Join(dir, "providers", entry.Name()))
		if err != nil {
			return nil, err
		}
		if rec.Config.Providers[rec.Name].Type == "openapi" && rec.OpenAPIRouteVersion != openAPIRouteCatalogVersion {
			rec.Capabilities = nil
		}
		records[rec.Name] = rec
	}
	return records, nil
}

func executeLocal(ctx context.Context, o *options, req capability.Request) (any, error) {
	if o.configExplicit || o.bundleName != "" {
		cfg, err := loadSelectedConfig(ctx, o)
		if err != nil {
			return nil, err
		}
		return executeConfiguredRequest(ctx, o, cfg, req)
	}
	cfg, records, err := loadRegistrySnapshot(o)
	if err != nil {
		return nil, err
	}
	if provider, _, named := strings.Cut(req.Target, "."); req.Action == "describe" &&
		o.describeCompact && named && cfg.Providers[provider].Type == "openapi" {
		return executeConfiguredRequest(ctx, o, cfg, req)
	}
	if req.Match != "" && req.Match != "ranked" && req.Match != "substring" {
		return nil, capability.InvalidArgument("match must be ranked or substring")
	}
	if req.ReadOnly && (req.Action != "search" || req.ProvidersOnly) {
		return nil, capability.InvalidArgument("readOnly requires a search for operations")
	}
	for n, rec := range records {
		if !publicInstalledCatalog(cfg.Providers[n], o) {
			rec.Capabilities = nil
			records[n] = rec
		}
	}
	if req.Target != "" {
		name := strings.SplitN(req.Target, ".", 2)[0]
		if _, ok := records[name]; !ok {
			return missingTarget(records, req.Target, false)
		}
	}
	if req.Action != "list" && req.Action != "search" && req.Action != "describe" {
		return executeConfiguredRequest(ctx, o, cfg, req)
	}
	name, op, hasOp := strings.Cut(req.Target, ".")
	if req.Target != "" {
		if _, ok := records[name]; !ok {
			return missingTarget(records, req.Target, false)
		}
	}
	names := []string{}
	for n := range records {
		if name == "" || n == name {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if req.Action == "list" && req.Target == "" && !req.AllTools || req.Action == "search" && req.ProvidersOnly {
		items := []map[string]string{}
		for _, n := range names {
			p := cfg.Providers[n]
			if req.Action == "search" && !strings.Contains(strings.ToLower(n+" "+p.Description+" "+strings.Join(p.Keywords, " ")), strings.ToLower(req.Query)) {
				continue
			}
			items = append(items, map[string]string{"name": n, "type": p.Type, "description": p.Description})
		}
		if req.Limit > 0 && len(items) > req.Limit {
			items = items[:req.Limit]
		}
		return items, nil
	}
	all := []capability.Capability{}
	failures := []capability.DiscoveryFailure{}
	for _, n := range names {
		provider := cfg.Providers[n]
		if req.ReadOnly && (provider.CatalogSource != "" || len(provider.ReadOnly) == 0) {
			continue
		}
		rec := records[n]
		caps := rec.Capabilities
		if req.Refresh || caps == nil {
			r := newRuntime(cfg, o)
			caps, err = r.ExportCatalog(ctx, n)
			r.Close()
			if err != nil {
				if req.BestEffort && (req.Action == "list" || req.Action == "search") {
					code, hint := capability.ErrorDetails(err)
					failures = append(failures, capability.DiscoveryFailure{Provider: n, Code: code, Hint: hint})
					continue
				}
				return nil, err
			}
			rec.Capabilities = caps
			if (rec.bundle == "" || provider.Type == "openapi") && publicInstalledCatalog(provider, o) {
				if err = refreshInstalledCatalog(ctx, o, rec); err != nil {
					return nil, err
				}
			}
		}
		for _, c := range caps {
			if !allowedInstalled(provider, c.ID) || req.ReadOnly && !provider.TrustedReadOnly(c.ID) {
				continue
			}
			if req.Action == "search" && c.UnavailableCode != "" {
				continue
			}
			c.ID = n + "." + c.ID
			all = append(all, c)
		}
	}
	if req.Action == "describe" {
		if !hasOp {
			return map[string]any{"name": name, "type": cfg.Providers[name].Type, "description": cfg.Providers[name].Description, "operations": summaryCapabilities(all, false)}, nil
		}
		for _, c := range all {
			if c.ID == name+"."+op {
				return describeOperation(cfg, name, c), nil
			}
		}
		return missingTarget(records, req.Target, true)
	}
	if req.Action == "search" {
		if req.Match == "substring" {
			matched := []capability.Capability{}
			for _, c := range all {
				if strings.Contains(strings.ToLower(c.ID+" "+c.Description), strings.ToLower(req.Query)) {
					matched = append(matched, c)
				}
			}
			all = matched
		} else {
			index, err := capability.NewSearchIndexWithAliases(all, cfg.Providers, cfg.SearchAliases)
			if err != nil {
				return nil, err
			}
			all = index.Search(req.Query)
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if req.Action == "search" {
			return false
		}
		return all[i].ID < all[j].ID
	})
	if req.Limit > 0 && len(all) > req.Limit {
		all = all[:req.Limit]
	}
	if req.BestEffort {
		return map[string]any{"items": summaryCapabilities(all, req.Full), "complete": len(failures) == 0, "failures": failures}, nil
	}
	return summaryCapabilities(all, req.Full), nil
}
func summaryCapabilities(caps []capability.Capability, full bool) []capability.Capability {
	out := make([]capability.Capability, len(caps))
	copy(out, caps)
	for i := range out {
		out[i].InputSchema = nil
		out[i].OutputSchema = nil
		out[i].RequestBodyOptions = nil
		out[i].ResponseStreams = nil
		if !full {
			out[i].Annotations = nil
		}
	}
	return out
}
func publicInstalledCatalog(p capability.ProviderConfig, o *options) bool {
	ctx := hostutil.WithSourceAccess(context.Background(), o.sourceAccess)
	for _, source := range []string{p.Spec, p.SpecBaseURL, p.CatalogSource} {
		if source != "" && hostutil.HasSourceBinding(ctx, source) {
			return false
		}
	}
	u, _ := url.Parse(p.URL)
	if u != nil && u.RawQuery != "" {
		return false
	}
	if strings.HasPrefix(p.Spec, "http://") || strings.HasPrefix(p.Spec, "https://") {
		return false
	}
	return p.OAuth == nil && len(p.AuthBindings) == 0 && p.BearerCredential == "" && len(p.Headers) == 0 && len(p.HeaderCredentials) == 0 && len(p.Env) == 0 && len(p.EnvCredentials) == 0 && p.Transport != "stdio"
}
func saveInstalled(o *options, rec installedProvider) error {
	dir, err := registryDir(o)
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "providers")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return localConfigFailure("cannot create provider directory", configWriteHint, err)
	}
	if rec.Config.Providers[rec.Name].Type == "openapi" && rec.Capabilities != nil {
		rec.OpenAPIRouteVersion = openAPIRouteCatalogVersion
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return localConfigFailure("cannot save installed provider", configWriteHint, hostutil.AtomicWrite(filepath.Join(dir, rec.Name+".json"), b, 0600))
}

func missingTarget(records map[string]installedProvider, target string, operation bool, scope ...string) (any, error) {
	type candidate struct {
		Target string   `json:"target"`
		Next   string   `json:"next,omitempty"`
		Argv   []string `json:"argv,omitempty"`
	}
	makeCandidate := func(id string) candidate {
		safe := true
		for _, part := range strings.Split(id, ".") {
			if !capability.ValidConfigName(part) || strings.HasPrefix(part, "-") {
				safe = false
				break
			}
		}
		if len(scope) == 0 && safe {
			return candidate{Target: id, Next: "skill-cli describe " + id}
		}
		argv := append([]string{"skill-cli"}, scope...)
		argv = append(argv, "describe", "--", id)
		return candidate{Target: id, Argv: argv}
	}
	type scored struct {
		c        candidate
		distance int
	}
	choices := []scored{}
	for n, rec := range records {
		if operation {
			if !strings.HasPrefix(target, n+".") {
				continue
			}
			for _, c := range rec.Capabilities {
				if !allowedInstalled(rec.Config.Providers[n], c.ID) || c.UnavailableCode != "" {
					continue
				}
				id := n + "." + c.ID
				choices = append(choices, scored{makeCandidate(id), editDistance(target, id)})
			}
		} else {
			choices = append(choices, scored{makeCandidate(n), editDistance(strings.SplitN(target, ".", 2)[0], n)})
		}
	}
	sort.Slice(choices, func(i, j int) bool {
		if choices[i].distance == choices[j].distance {
			return choices[i].c.Target < choices[j].c.Target
		}
		return choices[i].distance < choices[j].distance
	})
	out := []candidate{}
	for _, c := range choices {
		if len(out) == 3 {
			break
		}
		if c.distance <= max(2, len([]rune(target))/3) {
			out = append(out, c.c)
		}
	}
	code := "PROVIDER_NOT_FOUND"
	if operation {
		code = "OPERATION_NOT_FOUND"
	}
	return map[string]any{"invoked": false, "target": target, "candidates": out}, capability.NewFault(code, "target is not installed or not found", "Use a candidate's exact name, search installed tools, or import its spec/MCP source.", nil)
}
func editDistance(a, b string) int {
	aa, bb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	row := make([]int, len(bb)+1)
	for i := range row {
		row[i] = i
	}
	for i, x := range aa {
		prev := row[0]
		row[0] = i + 1
		for j, y := range bb {
			old := row[j+1]
			cost := 0
			if x != y {
				cost = 1
			}
			row[j+1] = min(row[j+1]+1, row[j]+1, prev+cost)
			prev = old
		}
	}
	return row[len(bb)]
}

func allowedInstalled(p capability.ProviderConfig, op string) bool {
	if len(p.Allow) == 0 {
		return true
	}
	for _, a := range p.Allow {
		if a == op {
			return true
		}
	}
	return false
}
func refreshInstalledCatalog(ctx context.Context, o *options, rec installedProvider) error {
	dir, err := registryDir(o)
	if err != nil {
		return err
	}
	lock := flock.New(filepath.Join(dir, "install.lock"))
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return localConfigFailure("cannot lock installation registry", configWriteHint, err)
	}
	if !ok {
		return capability.InvalidArgument("registry is busy")
	}
	defer lock.Close()
	current, err := readRegistry(o)
	if err != nil {
		return err
	}
	live, exists := current[rec.Name]
	if !exists {
		return nil
	}
	a, _ := json.Marshal(live.Config)
	b, _ := json.Marshal(rec.Config)
	if live.Source != rec.Source || live.bundle != rec.bundle || !bytes.Equal(a, b) {
		return nil
	}
	live.Capabilities = rec.Capabilities
	if live.bundle != "" {
		return refreshBundleOpenAPICatalog(o, dir, live)
	}
	return saveInstalled(o, live)
}
