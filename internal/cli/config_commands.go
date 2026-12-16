package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func absoluteSource(s string) (string, error) {
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		if e := hostutil.RemoteURL(s); e != nil {
			return "", e
		}
		return s, nil
	}
	return filepath.Abs(s)
}
func configCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "config", Short: "Manage settings and configuration exports", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return c.Help() }}
	root.AddCommand(sourceAuthCommand(o))
	root.AddCommand(profilesCommand(o))
	root.AddCommand(secretStoreCommand(o))
	root.AddCommand(&cobra.Command{Use: "get <property>", Aliases: []string{"get-value"}, Short: "Read one saved client setting", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		s, e := o.readSettings()
		if e != nil {
			return e
		}
		var value string
		switch a[0] {
		case "config_source":
			value = s.ConfigSource
		case "proxy":
			value = s.Proxy
		case "no_proxy":
			value = s.NoProxy
		default:
			return capability.InvalidArgument("unknown setting")
		}
		return printResult(c, o, map[string]string{"property": a[0], "value": value}, nil)
	}})
	root.AddCommand(&cobra.Command{Use: "list", Short: "Show client settings (not provider credentials)", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { s, e := o.readSettings(); return printResult(c, o, s, e) }})
	root.AddCommand(&cobra.Command{Use: "set <property> <value>", Short: "Set proxy or no_proxy", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, a []string) error {
		e := o.editSettings(func(s *settings) error {
			switch a[0] {
			case "config_source":
				return capability.InvalidArgument("config_source no longer selects default providers; import a source or use explicit --config")
			case "proxy":
				if e := hostutil.ValidateProxy(a[1]); e != nil {
					return e
				}
				s.Proxy = a[1]
			case "no_proxy":
				s.NoProxy = a[1]
			default:
				return capability.InvalidArgument("unknown property; use proxy or no_proxy")
			}
			return nil
		})
		return printResult(c, o, map[string]string{"property": a[0], "state": "saved"}, e)
	}})
	root.AddCommand(&cobra.Command{Use: "unset <property>", Short: "Remove one client setting", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		e := o.editSettings(func(s *settings) error {
			switch a[0] {
			case "config_source":
				s.ConfigSource = ""
			case "proxy":
				s.Proxy = ""
			case "no_proxy":
				s.NoProxy = ""
			default:
				return capability.InvalidArgument("unknown setting")
			}
			return nil
		})
		return printResult(c, o, map[string]string{"property": a[0], "state": "removed"}, e)
	}})
	root.AddCommand(&cobra.Command{Use: "validate [source]", Short: "Parse a local/HTTP(S) configuration without calling providers", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
		source := o.config
		if len(a) > 0 {
			source = a[0]
		}
		var cfg capability.Config
		var e error
		if len(a) > 0 {
			cfg, e = capability.LoadConfigContext(c.Context(), source)
		} else {
			cfg, e = loadSelectedConfig(c.Context(), o)
		}
		return printResult(c, o, map[string]any{"valid": e == nil, "providers": len(cfg.Providers)}, e)
	}})

	oldMCP, oldAPI := importCommand(o, false), importCommand(o, true)
	oldMCP.Hidden = true
	oldAPI.Hidden = true
	root.AddCommand(unifiedImportCommand(o), oldMCP, oldAPI)
	return root
}

// configSnapshot exports the selected configuration, without loading provider specs.
func configSnapshot(o *options, out, digest *string) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, _ []string) error {
		if *out == "" && *digest == "" {
			return c.Help()
		}
		if o.catalogURL != "" || o.gateway != "" {
			return capability.InvalidArgument("configuration export requires native --config, not --catalog or --gateway")
		}
		if *out == "" {
			return capability.InvalidArgument("--sha256 requires --out FILE")
		}
		cfg, e := loadSelectedConfig(c.Context(), o)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		// The pin refers to the normalized snapshot, so it is stable across source whitespace.
		b, e := json.MarshalIndent(snapshotConfig(cfg), "", "  ")
		if e != nil {
			return e
		}
		sum := sha256.Sum256(b)
		actual := hex.EncodeToString(sum[:])
		if *digest != "" && !strings.EqualFold(*digest, actual) {
			return printResult(c, o, nil, capability.NewFault("CHECKSUM_MISMATCH", "normalized config digest differs", "Validate the publisher's expected snapshot checksum; the destination was not modified.", nil))
		}
		if e = localOutput(*out); e != nil {
			return e
		}
		e = localConfigFailure("cannot export configuration", configExportHint, hostutil.AtomicWrite(*out, b, 0600))
		return printResult(c, o, map[string]any{"path": *out, "sha256": actual, "providers": len(cfg.Providers), "state": "saved"}, e)
	}
}

func legacyUnifiedImportCommand(o *options) *cobra.Command {
	var kind, spec, endpoint, transport, out string
	var replace, reference, clearURL bool
	cmd := &cobra.Command{Use: "import <name> --type=mcp|openapi", Short: "Inspect an MCP/OpenAPI provider and save its configuration", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		// pflag consumes the tail of a single-dash string shorthand as its value:
		// -type=mcp is -t with value ype=mcp. Support this requested spelling too.
		typeName := strings.TrimPrefix(kind, "ype=")
		if typeName != "mcp" && typeName != "openapi" {
			return capability.InvalidArgument("import requires -type=mcp or -type=openapi (also accepts --type)")
		}
		if typeName == "mcp" && (c.Flags().Changed("spec") || reference || clearURL) {
			return capability.InvalidArgument("--spec, --reference and --clear-url require type=openapi")
		}
		if typeName == "openapi" && c.Flags().Changed("transport") {
			return capability.InvalidArgument("--transport requires type=mcp")
		}
		inner := importCommand(o, typeName == "openapi")
		inner.SilenceErrors = true
		inner.SilenceUsage = true
		inner.SetContext(c.Context())
		inner.SetOut(c.OutOrStdout())
		inner.SetErr(c.ErrOrStderr())
		args := []string{a[0], "--out", out}
		if c.Flags().Changed("url") {
			args = append(args, "--url", endpoint)
		}
		if typeName == "openapi" {
			if c.Flags().Changed("spec") {
				args = append(args, "--spec", spec)
			}
			if reference {
				args = append(args, "--reference")
			}
			if clearURL {
				args = append(args, "--clear-url")
			}
		} else {
			args = append(args, "--transport", transport)
		}
		if replace {
			args = append(args, "--replace")
		}
		inner.SetArgs(args)
		return inner.Execute()
	}}
	cmd.Flags().StringVarP(&kind, "type", "t", "", "mcp or openapi; accepts -type=mcp, --type=mcp or -t mcp")
	cmd.Flags().StringVar(&endpoint, "url", "", "MCP endpoint or optional OpenAPI business URL override")
	cmd.Flags().StringVar(&spec, "spec", "", "Local/HTTP(S) OpenAPI or Swagger spec; required on first import")
	cmd.Flags().StringVar(&transport, "transport", "http", "MCP transport: http or sse")
	cmd.Flags().StringVar(&out, "out", "", "Local configuration file to create/update")
	cmd.Flags().BoolVar(&replace, "replace", false, "Confirm replacement of an existing definition; URL-only updates do not require it")
	cmd.Flags().BoolVar(&reference, "reference", false, "Store the original spec reference instead of an immutable snapshot")
	cmd.Flags().BoolVar(&clearURL, "clear-url", false, "Remove the OpenAPI business URL override and follow spec servers")
	cmd.MarkFlagsMutuallyExclusive("url", "clear-url")
	return cmd
}
func localOutput(path string) error {
	if strings.Contains(path, "://") {
		return capability.InvalidArgument("destination must be a local file")
	}
	return nil
}
func loadDestination(path string) (capability.Config, error) {
	if e := localOutput(path); e != nil {
		return capability.Config{}, e
	}
	if _, e := os.Stat(path); errors.Is(e, os.ErrNotExist) {
		return capability.Config{SchemaVersion: 1, Providers: map[string]capability.ProviderConfig{}}, nil
	}
	return capability.LoadConfig(path)
}
func importCommand(o *options, openapi bool) *cobra.Command {
	if openapi {
		return openAPIImportCommand(o)
	}
	var endpoint, transport, out string
	var replace bool
	name := "import-mcp"
	cmd := &cobra.Command{Use: name + " <name>", Short: "Inspect a provider and write its configuration without invoking operations", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		if out == "" {
			return capability.InvalidArgument("import requires --out FILE")
		}
		cfg, e := loadDestination(out)
		if e != nil {
			return e
		}
		p, exists := cfg.Providers[a[0]]
		if exists && !replace {
			return capability.InvalidArgument("provider already exists; use --replace for intentional replacement")
		}
		if exists && p.Type != "mcp" {
			return capability.InvalidArgument("replacement must keep the provider type")
		}
		if endpoint != "" {
			p.URL = endpoint
		}
		if p.URL == "" {
			return capability.InvalidArgument("--url is required for a new provider")
		}
		p.Type = "mcp"
		p.Transport = transport
		p.Command = nil
		cfg.Providers[a[0]] = p
		// Validate names/bindings before connection, using exactly the output identity.
		if e = os.MkdirAll(filepath.Dir(out), 0700); e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		tempCfg, e := os.CreateTemp(filepath.Dir(out), ".skill-cli-import-*.json")
		if e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		tmp := tempCfg.Name()
		defer os.Remove(tmp)
		encoded, _ := json.Marshal(cfg)
		_, e = tempCfg.Write(encoded)
		ce := tempCfg.Close()
		if e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		if ce != nil {
			return localConfigFailure("cannot export configuration", configExportHint, ce)
		}
		validated, e := capability.LoadConfigContext(c.Context(), tmp)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		vp := validated.Providers[a[0]]
		vp.OAuthProfile = p.OAuthProfile
		validated.Providers[a[0]] = vp
		runtime := newRuntime(validated, o)
		defer runtime.Close()
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		ops, e := runtime.Execute(ctx, capability.Request{Action: "list", Target: a[0]})
		if e != nil {
			return printResult(c, o, nil, e)
		}
		b, e := json.MarshalIndent(snapshotConfig(cfg), "", "  ")
		if e != nil {
			return e
		}
		e = localConfigFailure("cannot export configuration", configExportHint, hostutil.AtomicWrite(out, b, 0600))
		caps, _ := ops.([]capability.Capability)
		receipt := importReceipt(a[0], "mcp", len(caps), "exported", caps)
		withExportDestination(receipt, out)
		return printResult(c, o, receipt, e)
	}}
	cmd.Flags().StringVar(&endpoint, "url", "", "Pinned MCP/API endpoint")
	cmd.Flags().StringVar(&out, "out", "", "Local configuration file to create/update")
	cmd.Flags().BoolVar(&replace, "replace", false, "Intentionally replace this provider, preserving credential bindings")
	cmd.Flags().StringVar(&transport, "transport", "http", "http or sse")
	return cmd
}

// Freeze already-expanded skill metadata rather than re-appending it each time
// a normalized snapshot is loaded and exported again.
func snapshotConfig(c capability.Config) capability.Config {
	copy := c
	copy.Providers = map[string]capability.ProviderConfig{}
	for name, p := range c.Providers {
		p.SkillFiles = nil
		copy.Providers[name] = p
	}
	return copy
}
func proxyCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "proxy", Short: "Configure an HTTP(S) proxy for config, API and upgrade traffic"}
	root.AddCommand(&cobra.Command{Use: "show", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		s, e := o.readSettings()
		return printResult(c, o, map[string]string{"proxy": s.Proxy, "no_proxy": s.NoProxy}, e)
	}})
	root.AddCommand(&cobra.Command{Use: "set <url>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		if e := hostutil.ValidateProxy(a[0]); e != nil {
			return e
		}
		e := o.editSettings(func(s *settings) error { s.Proxy = a[0]; return nil })
		return printResult(c, o, map[string]string{"state": "saved"}, e)
	}})
	root.AddCommand(&cobra.Command{Use: "clear", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		e := o.editSettings(func(s *settings) error { s.Proxy = ""; s.NoProxy = ""; return nil })
		return printResult(c, o, map[string]string{"state": "removed"}, e)
	}})
	return root
}
