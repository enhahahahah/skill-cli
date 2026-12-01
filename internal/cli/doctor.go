package cli

import (
	"context"
	"net/url"
	"os/exec"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type doctorCheck struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
}

func doctorCommand(o *options) *cobra.Command {
	var connect bool
	c := &cobra.Command{Use: "doctor [provider-or-skill]", Short: "Check setup; --connect explicitly probes metadata, never a business operation", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
		defer cancel()
		target := ""
		if len(args) > 0 {
			target = args[0]
		}
		checks := []doctorCheck{{Name: "settings", State: "ready"}}
		mode := "config"
		ready := true
		var final error
		add := func(name string, err error) {
			v := doctorCheck{Name: name, State: "ready"}
			if err != nil {
				ready = false
				final = err
				v.State = "failed"
				v.Code, _ = capability.ErrorDetails(err)
			}
			checks = append(checks, v)
		}
		if o.catalogURL != "" {
			mode = "catalog"
			_, addressErr := catalog.New(catalog.Options{BaseURL: o.catalogURL, Token: "validation-placeholder", MaxBytes: o.maxBytes})
			add("catalog_address", addressErr)
			if addressErr != nil {
				return printResult(c, o, map[string]any{"mode": mode, "ready": false, "checks": checks}, addressErr)
			}
			if !connect {
				checks = append(checks, doctorCheck{Name: "gateway_identity_and_metadata", State: "not_checked"})
			} else {
				client, e := catalogClient(ctx, o)
				if e == nil {
					if target == "" {
						_, e = client.Search(ctx, "", 1, "")
					} else {
						_, e = client.Get(ctx, target)
					}
				}
				add("gateway_identity_and_metadata", e)
				final = e
			}
		} else if o.gateway != "" {
			mode = "gateway"
			if !connect {
				add("gateway_address", gatewayURL(o.gateway))
				checks = append(checks, doctorCheck{Name: "runtime_connectivity", State: "not_checked"})
			} else {
				_, e := remote(ctx, o, capability.Request{Action: "list", Target: target, Limit: 1})
				add("runtime_metadata", e)
				final = e
			}
		} else {
			u, _ := url.Parse(o.config)
			if u != nil && (u.Scheme == "https" || u.Scheme == "http") && !connect {
				addressErr := hostutil.RemoteURL(o.config)
				add("configuration_address", addressErr)
				if addressErr == nil {
					checks = append(checks, doctorCheck{Name: "remote_configuration", State: "not_checked"})
				}
			} else {
				cfg, e := capability.LoadConfigContext(ctx, o.config)
				add("configuration", e)
				final = e
				if e == nil {
					names := []string{}
					for name := range cfg.Providers {
						if target == "" || target == name {
							names = append(names, name)
						}
					}
					sort.Strings(names)
					if target != "" && len(names) == 0 {
						final = capability.NewFault("NOT_FOUND", "provider is not configured", "Run list to find configured providers.", nil)
						add("provider", final)
					}
					var runtime *capability.Runtime
					if connect {
						runtime = newRuntime(cfg, o)
						defer runtime.Close()
					}
					for _, name := range names {
						p := cfg.Providers[name]
						if p.Type == "mcp" && p.Transport == "stdio" {
							_, e := exec.LookPath(p.Command[0])
							if e != nil {
								e = capability.NewFault("COMMAND_NOT_FOUND", "MCP program is unavailable", "Install the configured executable or fix PATH.", nil)
							}
							add(name+":executable", e)
							if e != nil {
								final = e
								continue
							}
						}
						if !connect {
							checks = append(checks, doctorCheck{Name: name + ":identity_and_metadata", State: "not_checked"})
							continue
						}
						if p.Type == "http" {
							checks = append(checks, doctorCheck{Name: name + ":business_api", State: "not_checked"})
							continue
						}
						_, e := runtime.Execute(ctx, capability.Request{Action: "list", Target: name, Limit: 1})
						add(name+":metadata", e)
						if e != nil {
							final = e
						}
					}
				}
			}
		}
		return printResult(c, o, map[string]any{"mode": mode, "profile": o.profile, "ready": ready, "connect_probes_requested": connect, "checks": checks, "meaning": "ready covers completed checks only; it does not prove business permissions"}, final)
	}}
	c.Flags().BoolVar(&connect, "connect", false, "Allow configuration downloads, credential resolution and MCP/OpenAPI metadata probes; stdio starts its configured process")
	return c
}

// Request correlation is diagnostic only and never an authorization token.
func inboundRequestContext(ctx context.Context, id string) context.Context {
	// Shared helper is introduced by the explicit task lifecycle implementation.
	if len(id) == 32 && strings.Trim(id, "0123456789abcdefABCDEF") == "" {
		return hostutil.WithRequestID(ctx, id)
	}
	return hostutil.WithRequestID(ctx, hostutil.NewRequestID())
}
