package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type importSourceKey struct{}
type importSource struct {
	source string
	data   []byte
}

var installedName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var nameSeparators = regexp.MustCompile(`[^a-z0-9]+`)

func inferredName(title, source string) string {
	name := strings.Trim(nameSeparators.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if name != "" {
		return name
	}
	if u, e := url.Parse(source); e == nil && u.Host != "" {
		name = u.Hostname()
	} else {
		name = strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	}
	return strings.Trim(nameSeparators.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

func unifiedImportCommand(o *options) *cobra.Command {
	var name, kind, out, spec, endpoint, transport, entry string
	var replace, reference, clearURL bool
	cmd := &cobra.Command{Use: "import <source>", Short: "Install a configuration, OpenAPI spec or service endpoint into the selected profile", Args: cobra.ExactArgs(1)}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		selectedEntry := c.Flags().Changed("entry")
		if selectedEntry && (spec != "" || endpoint != "" || clearURL || reference || c.Flags().Changed("transport") || kind != "" && strings.TrimPrefix(kind, "ype=") != "mcp") {
			return capability.InvalidArgument("--entry selects an MCP endpoint from a file; omit spec, URL, transport and reference overrides")
		}
		// Existing explicit imports remain usable, but are not the normal installation path.
		legacyNamed := false
		if out != "" && (endpoint != "" || clearURL) {
			if cfg, e := loadDestination(out); e == nil {
				_, legacyNamed = cfg.Providers[args[0]]
			}
		}
		if spec != "" || legacyNamed {
			legacy := legacyUnifiedImportCommand(o)
			legacy.SetContext(c.Context())
			legacy.SetOut(c.OutOrStdout())
			legacy.SetErr(c.ErrOrStderr())
			a := []string{args[0], "--type", strings.TrimPrefix(kind, "ype="), "--out", out}
			if spec != "" {
				a = append(a, "--spec", spec)
			}
			if endpoint != "" {
				a = append(a, "--url", endpoint)
			}
			if replace {
				a = append(a, "--replace")
			}
			if reference {
				a = append(a, "--reference")
			}
			if clearURL {
				a = append(a, "--clear-url")
			}
			legacy.SetArgs(a)
			return legacy.Execute()
		}
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		source, err := absoluteSource(args[0])
		if err != nil {
			return err
		}
		if selectedEntry {
			if strings.HasPrefix(filepath.ToSlash(out), "//") {
				return capability.InvalidArgument("MCP configuration export requires a local file")
			}
			source, transport, err = readMCPConfigEntry(source, entry, o.maxBytes)
			if err != nil {
				return err
			}
			kind = "mcp"
			if name == "" {
				name = entry
			}
		}
		kind = strings.TrimPrefix(kind, "ype=")
		var data []byte
		var sourceETag string
		var meta capability.OpenAPIMetadata
		remote := strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://")

		if kind == "" || kind == "openapi" || kind == "config" {
			if remote {
				var got hostutil.SourceVersion
				got, err = hostutil.FetchVersionedSource(ctx, source, o.maxBytes, "", "")
				data, sourceETag = got.Data, got.ETag
			} else {
				var f *os.File
				f, err = os.Open(source)
				if err == nil {
					data, err = io.ReadAll(io.LimitReader(f, o.maxBytes+1))
					f.Close()
				}
				err = localConfigFailure("cannot read import source", configReadHint, err)
			}
			if err != nil {
				var httpErr *hostutil.SourceHTTPError
				if kind == "config" {
					return bundleSourceError(err)
				}
				if kind != "" || !remote || !errors.As(err, &httpErr) || (httpErr.Status != 400 && httpErr.Status != 404 && httpErr.Status != 405) {
					return err
				}
			}
			if err == nil && int64(len(data)) > o.maxBytes {
				return capability.InvalidArgument("spec exceeds max-bytes")
			}
			if err == nil {
				if kind == "" || kind == "config" {
					var object map[string]json.RawMessage
					configured := json.Unmarshal(data, &object) == nil && object["providers"] != nil && object["openapi"] == nil && object["swagger"] == nil
					if configured || kind == "config" {
						if endpoint != "" || clearURL {
							return capability.InvalidArgument("configure business URLs in the configuration providers")
						}
						return installBundle(c, ctx, o, source, hostutil.SourceVersion{Data: data, ETag: sourceETag}, name, out, replace, reference)
					}
				}
				meta, err = capability.InspectOpenAPI(data)
				if err != nil {
					if hostutil.HasSourceBinding(ctx, source) {
						err = capability.NewFault("OPENAPI_PARSE_ERROR", "private source document could not be parsed", "Check the source binding and definition. Private response details are omitted.", nil)
					}
					return printResult(c, o, nil, err)
				}
			}
			if kind == "openapi" && (err != nil || meta.OpenAPI == "" && meta.Swagger == "") {
				return capability.InvalidArgument("source is not an OpenAPI/Swagger document")
			}
			if meta.OpenAPI != "" || meta.Swagger != "" {
				kind = "openapi"
			} else if remote {
				kind = "mcp"
			} else {
				return capability.InvalidArgument("cannot detect source format; supply an OpenAPI/Swagger spec or --type")
			}
		}
		if kind != "openapi" && kind != "mcp" && kind != "http" {
			return capability.InvalidArgument("type must be openapi, mcp or http")
		}
		if !remote && kind != "openapi" {
			return capability.InvalidArgument("MCP/HTTP imports require an HTTP(S) endpoint")
		}
		title := meta.Info.Title
		if name == "" {
			name = inferredName(title, source)
		}
		if name == "" || len(name) > 128 || !installedName.MatchString(name) {
			return capability.InvalidArgument("cannot infer a valid name; supply --name")
		}
		records, err := readRegistry(o)
		if err != nil {
			return err
		}
		hasSourceName := false
		if !c.Flags().Changed("name") && !selectedEntry {
			for n, rec := range records {
				if rec.Source == source {
					if hasSourceName {
						return capability.NewFault("NAME_CONFLICT", "source is installed under multiple names", "Supply --name to select the installation explicitly.", nil)
					}
					name = n
					hasSourceName = true
				}
			}
		}

		if rec, exists := records[name]; out == "" && exists && !replace {
			if rec.bundle != "" {
				return capability.NewFault("NAME_CONFLICT", "provider already belongs to an installed configuration", "Supply another --name.", nil)
			}
			if rec.Source == source {
				if selectedEntry {
					if err := checkMCPEntryReplacement(rec.Config.Providers[name], source, transport); err != nil {
						return err
					}
					return printResult(c, o, mcpEntryReceipt(name, "installed", ""), nil)
				}
				return printResult(c, o, importReceipt(name, kind, len(rec.Capabilities), "installed", rec.Capabilities), nil)
			}
			return capability.NewFault("NAME_CONFLICT", "provider name is already installed from another source", "Supply --name with a distinct name; no installation was changed.", nil)
		}
		base, err := registryDir(o)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(base, 0700); err != nil {
			return localConfigFailure("cannot create profile directory", configWriteHint, err)
		}
		lock := flock.New(filepath.Join(base, "install.lock"))
		locked, err := lock.TryLockContext(ctx, 10*time.Millisecond)
		if err != nil {
			return localConfigFailure("cannot lock installation registry", configWriteHint, err)
		}
		if !locked {
			return capability.InvalidArgument("registry installation is busy")
		}
		defer lock.Close()
		stage, err := os.MkdirTemp(base, ".install-")
		if err != nil {
			return localConfigFailure("cannot create installation directory", configWriteHint, err)
		}
		defer os.RemoveAll(stage)
		cfg := capability.Config{SchemaVersion: 1, Providers: map[string]capability.ProviderConfig{}}
		var caps []capability.Capability
		if kind == "openapi" {
			dest := filepath.Join(stage, "providers.json")
			if old, ok := records[name]; ok && out == "" {
				b, _ := json.Marshal(old.Config)
				if e := os.WriteFile(dest, b, 0600); e != nil {
					return localConfigFailure("cannot write temporary configuration", configWriteHint, e)
				}
			}
			if out != "" {
				dest = out
			}
			inner := openAPIImportCommand(o)
			inner.SetContext(context.WithValue(ctx, importSourceKey{}, importSource{source, data}))
			inner.SilenceErrors = true
			inner.SilenceUsage = true
			a := []string{name, "--spec", source, "--out", dest}
			if replace {
				a = append(a, "--replace")
			}
			if reference {
				a = append(a, "--reference")
			}
			if endpoint != "" {
				a = append(a, "--url", endpoint)
			}
			if clearURL {
				a = append(a, "--clear-url")
			}
			inner.SetArgs(a)
			if err = inner.Execute(); err != nil {
				return printResult(c, o, nil, err)
			}
			cfg, err = capability.LoadConfigContext(ctx, dest)
			if err != nil {
				return err
			}
			r := newRuntime(cfg, o)
			caps, err = r.ExportCatalog(ctx, name)
			r.Close()
			if err != nil {
				return err
			}
			if out == "" && !reference {
				p := cfg.Providers[name]
				content, err := os.ReadFile(p.Spec)
				if err != nil {
					return localConfigFailure("cannot read staged specification", configReadHint, err)
				}
				digest := bundleDigest(content)
				if err = writeBundleSpec(base, digest, content); err != nil {
					return localConfigFailure("could not save validated specification for provider "+name, configWriteHint, err)
				}
				p.Spec = bundleSpecPath(base, digest)
				cfg.Providers[name] = p
			}
		} else {
			p := capability.ProviderConfig{Type: kind, URL: source, Description: title}
			if kind == "mcp" {
				p.Transport = transport
				if p.Transport == "" {
					p.Transport = "http"
				}
			}
			cfg.Providers[name] = p
			if kind == "mcp" && !selectedEntry {
				r := newRuntime(cfg, o)
				caps, err = r.ExportCatalog(ctx, name)
				serverName := r.ServerName(ctx, name)
				r.Close()
				if err != nil {
					return err
				}
				if !c.Flags().Changed("name") && !hasSourceName && serverName != "" {
					newName := inferredName(serverName, source)
					if newName != "" {
						delete(cfg.Providers, name)
						name = newName
						cfg.Providers[name] = p
					}
				}
			}
			if kind == "http" {
				caps = []capability.Capability{}
			}
			if out != "" {
				existing, err := loadDestination(out)
				if err != nil {
					return err
				}
				if prior, ok := existing.Providers[name]; ok {
					if !replace {
						return capability.InvalidArgument("provider already exists; use --replace")
					}
					if selectedEntry {
						if err := checkMCPEntryReplacement(prior, source, transport); err != nil {
							return err
						}
						cfg.Providers[name] = prior
					}
				}
				existing.Providers[name] = cfg.Providers[name]
				b, err := json.MarshalIndent(snapshotConfig(existing), "", "  ")
				if err != nil {
					return err
				}
				if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
					return localConfigFailure("cannot export configuration", configExportHint, err)
				}
				if err = hostutil.AtomicWrite(out, b, 0600); err != nil {
					return localConfigFailure("cannot export configuration", configExportHint, err)
				}
			}
		}
		if out == "" {
			bundles, err := readBundles(o)
			if err != nil {
				return err
			}
			for alias := range bundles {
				if strings.EqualFold(alias, name) {
					return capability.NewFault("NAME_CONFLICT", "name already belongs to an installed configuration", "Supply another --name.", nil)
				}
			}
			latest, err := readRegistry(o)
			if err != nil {
				return err
			}
			for existing := range latest {
				if existing != name && strings.EqualFold(existing, name) {
					return capability.NewFault("NAME_CONFLICT", "provider name differs only by case from an installed provider", "Supply another --name.", nil)
				}
			}
			if old, ok := latest[name]; ok && old.Source != source {
				return capability.NewFault("NAME_CONFLICT", "provider name is already installed from another source", "Supply --name; no installation was changed.", nil)
			}
			if old, ok := latest[name]; ok {
				if old.bundle != "" {
					return capability.NewFault("NAME_CONFLICT", "provider already belongs to an installed configuration", "Supply another --name.", nil)
				}
				if selectedEntry {
					if err := checkMCPEntryReplacement(old.Config.Providers[name], source, transport); err != nil {
						return err
					}
				}
				if !replace {
					if selectedEntry {
						return printResult(c, o, mcpEntryReceipt(name, "installed", ""), nil)
					}
					return printResult(c, o, importReceipt(name, kind, len(old.Capabilities), "installed", old.Capabilities), nil)
				}
				previous := old.Config.Providers[name]
				p := cfg.Providers[name]
				previous.Type = p.Type
				previous.Spec = p.Spec
				previous.SpecBaseURL = p.SpecBaseURL
				previous.Transport = p.Transport
				if endpoint != "" || clearURL || previous.URL == "" {
					previous.URL = p.URL
				}
				cfg.Providers[name] = previous
				cfg.Credentials = old.Config.Credentials
			}
			if !selectedEntry {
				filtered := []capability.Capability{}
				for _, cap := range caps {
					if allowedInstalled(cfg.Providers[name], cap.ID) {
						filtered = append(filtered, cap)
					}
				}
				caps = filtered
			}
			if cfg.Name == "" {
				cfg.Name, cfg.Revision = name, 1
			}
			finalBytes, err := json.Marshal(cfg)
			if err != nil {
				return err
			}
			finalPath := filepath.Join(stage, "final.json")
			if err = os.WriteFile(finalPath, finalBytes, 0600); err != nil {
				return localConfigFailure("cannot write temporary configuration", configWriteHint, err)
			}
			cfg, err = capability.LoadConfigContext(ctx, finalPath)
			if err != nil {
				return err
			}
			record := installedProvider{SchemaVersion: 1, Name: name, Source: source, Config: cfg, Capabilities: caps, SourceETag: sourceETag}
			if !publicInstalledCatalog(cfg.Providers[name], o) {
				record.Capabilities = nil
			}
			if reference {
				record.Capabilities = nil
			}
			if err = saveInstalled(o, record); err != nil {
				return err
			}
		}
		state := "installed"
		if out != "" {
			state = "exported"
		}
		if selectedEntry {
			return printResult(c, o, mcpEntryReceipt(name, state, out), nil)
		}
		receipt := importReceipt(name, kind, len(caps), state, caps)
		if out != "" {
			withExportDestination(receipt, out)
		}
		return printResult(c, o, receipt, nil)
	}
	cmd.Flags().StringVar(&name, "name", "", "Override the inferred provider name")
	cmd.Flags().StringVar(&entry, "entry", "", "Select one remote MCP server from a local mcpServers JSON file")
	cmd.Flags().StringVarP(&kind, "type", "t", "", "Optional type override: config, openapi, mcp or http")
	cmd.Flags().StringVar(&out, "out", "", "Export configuration instead of installing into the profile")
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace the installed definition after validation")
	cmd.Flags().BoolVar(&reference, "reference", false, "Keep a live spec reference rather than a snapshot")
	cmd.Flags().StringVar(&transport, "transport", "http", "MCP transport: http or sse")
	cmd.Flags().StringVar(&spec, "spec", "", "Explicit OpenAPI source (legacy named import)")
	cmd.Flags().StringVar(&endpoint, "url", "", "Explicit endpoint (legacy named import)")
	cmd.Flags().BoolVar(&clearURL, "clear-url", false, "Clear a saved business URL override")
	return cmd
}
func importReceipt(name, kind string, count int, state string, caps []capability.Capability) map[string]any {
	next := []string{"skill-cli list " + name, "skill-cli search \"task description\" --provider " + name}
	describe := name
	unavailable := 0
	for _, cap := range caps {
		if cap.UnavailableCode != "" {
			unavailable++
		} else if id := strings.TrimPrefix(cap.ID, name+"."); describe == name && capability.ValidConfigName(id) {
			describe = name + "." + id
		}
	}
	receipt := map[string]any{"provider": name, "type": kind, "operation_count": count, "state": state, "next": append(next, "skill-cli describe "+describe)}
	if unavailable > 0 {
		receipt["unavailable_operation_count"] = unavailable
	}
	return receipt
}

// Export paths are data, not shell fragments: argv works for every shell and
// cannot turn a filename containing substitutions into a suggested command.
func withExportDestination(receipt map[string]any, path string) {
	name, _ := receipt["provider"].(string)
	receipt["path"] = path
	receipt["next"] = []map[string]any{
		{"argv": []string{"skill-cli", "--config", path, "list", name}},
		{"argv": []string{"skill-cli", "--config", path, "search", "task description", "--provider", name}},
		{"argv": []string{"skill-cli", "--config", path, "describe", name}},
	}
}
