package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func openAPIImportCommand(o *options) *cobra.Command {
	var spec, endpoint, out string
	var replace, reference, clearURL bool
	cmd := &cobra.Command{Use: "import-openapi <name>", Short: "Validate and import or update an OpenAPI provider", Args: cobra.ExactArgs(1)}
	cmd.RunE = func(c *cobra.Command, a []string) error {
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		c.SetContext(ctx)
		cached, nested := ctx.Value(importSourceKey{}).(importSource)
		if out == "" {
			return capability.InvalidArgument("import requires --out FILE")
		}
		cfg, e := loadDestination(out)
		if e != nil {
			return e
		}
		p, exists := cfg.Providers[a[0]]
		if exists && p.Type != "openapi" {
			return capability.InvalidArgument("replacement must keep the provider type")
		}
		newSpec := c.Flags().Changed("spec")
		if (!exists || newSpec) && spec == "" {
			return capability.InvalidArgument("--spec is required on first import and cannot be empty")
		}
		if exists && newSpec && !replace {
			return capability.InvalidArgument("replacing the specification requires --replace; URL-only updates do not")
		}
		if reference && !newSpec {
			return capability.InvalidArgument("--reference requires --spec")
		}
		if !newSpec && !c.Flags().Changed("url") && !clearURL {
			return capability.InvalidArgument("supply --spec, --url or --clear-url")
		}
		if c.Flags().Changed("url") {
			if endpoint == "" {
				return capability.InvalidArgument("--url cannot be empty; use --clear-url to follow servers")
			}
			p.URL = endpoint
		}
		if clearURL {
			p.URL = ""
		}
		p.Type = "openapi"
		var data []byte
		var source, snapshot, finalSpec string
		if newSpec {
			source, e = absoluteSource(spec)
			if e != nil {
				return e
			}
			if nested && cached.source == source {
				data = cached.data
			} else if strings.Contains(source, "://") {
				data, e = hostutil.Fetch(c.Context(), source, o.maxBytes)
			} else {
				var f *os.File
				f, e = os.Open(source)
				if e == nil {
					data, e = io.ReadAll(io.LimitReader(f, o.maxBytes+1))
					_ = f.Close()
				}
				e = localConfigFailure("cannot read OpenAPI specification", configReadHint, e)
			}
			if e != nil {
				return e
			}
			if int64(len(data)) > o.maxBytes {
				return capability.InvalidArgument("spec exceeds max-bytes")
			}
			p.SpecBaseURL = ""
			if strings.Contains(source, "://") {
				p.SpecBaseURL = source
			}
			finalSpec = source
			if !reference {
				sum := sha256.Sum256(data)
				snapshot = filepath.Join(filepath.Dir(out), ".skill-cli-specs", fmt.Sprintf("%x.json", sum))
				finalSpec, e = filepath.Abs(snapshot)
				if e != nil {
					return e
				}
			}
			// Validate exactly the bytes read, even for a live reference. No second
			// download can change the definition between validation and publication.
			temp, e := os.MkdirTemp("", "skill-cli-spec-*")
			if e != nil {
				return localConfigFailure("cannot create temporary specification directory", configTempHint, e)
			}
			defer os.RemoveAll(temp)
			p.Spec = filepath.Join(temp, "spec.json")
			if e = os.WriteFile(p.Spec, data, 0600); e != nil {
				return localConfigFailure("cannot stage OpenAPI specification", configTempHint, e)
			}
		}
		cfg.Providers[a[0]] = p
		if e = os.MkdirAll(filepath.Dir(out), 0700); e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		f, e := os.CreateTemp(filepath.Dir(out), ".skill-cli-import-*.json")
		if e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		encoded, e := json.Marshal(cfg)
		if e == nil {
			_, e = f.Write(encoded)
		}
		ce := f.Close()
		if e == nil {
			e = ce
		}
		if e != nil {
			return localConfigFailure("cannot export configuration", configExportHint, e)
		}
		validated, e := capability.LoadConfigContext(c.Context(), tmp)
		privateError := func(err error) error {
			if code, _ := capability.ErrorDetails(err); code == "OPENAPI_URL_REQUIRED" {
				return err
			}
			if err != nil && hostutil.HasSourceBinding(c.Context(), source) {
				return capability.InvalidArgument("private specification validation failed; response details are omitted")
			}
			return err
		}
		if e != nil {
			if nested {
				return privateError(e)
			}
			return printResult(c, o, nil, privateError(e))
		}
		vp := validated.Providers[a[0]]
		vp.OAuthProfile = p.OAuthProfile
		validated.Providers[a[0]] = vp
		runtime := newRuntime(validated, o)
		defer runtime.Close()
		ops, e := runtime.Execute(ctx, capability.Request{Action: "list", Target: a[0]})
		if e != nil {
			if nested {
				return privateError(e)
			}
			return printResult(c, o, nil, privateError(e))
		}
		if newSpec {
			if !reference {
				if e = hostutil.AtomicWrite(snapshot, data, 0600); e != nil {
					return localConfigFailure("cannot export specification", configExportHint, e)
				}
			}
			p.Spec = finalSpec
			if reference {
				p.SpecBaseURL = ""
			}
		}
		cfg.Providers[a[0]] = p
		b, e := json.MarshalIndent(snapshotConfig(cfg), "", "  ")
		if e != nil {
			return e
		}
		e = localConfigFailure("cannot export configuration", configExportHint, hostutil.AtomicWrite(out, b, 0600))
		if nested {
			return e
		}
		caps, _ := ops.([]capability.Capability)
		receipt := importReceipt(a[0], "openapi", len(caps), "exported", caps)
		withExportDestination(receipt, out)
		return printResult(c, o, receipt, e)
	}
	cmd.Flags().StringVar(&endpoint, "url", "", "Optional business URL override; omission preserves the existing override")
	cmd.Flags().StringVar(&spec, "spec", "", "Local/HTTP(S) spec; required on first import")
	cmd.Flags().StringVar(&out, "out", "", "Local configuration file to create/update")
	cmd.Flags().BoolVar(&replace, "replace", false, "Confirm replacing the existing spec reference or snapshot")
	cmd.Flags().BoolVar(&reference, "reference", false, "Keep the original live spec reference instead of a snapshot")
	cmd.Flags().BoolVar(&clearURL, "clear-url", false, "Remove the business URL override and follow spec servers")
	cmd.MarkFlagsMutuallyExclusive("url", "clear-url")
	return cmd
}
