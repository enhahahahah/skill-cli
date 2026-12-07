package cli

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

// Description output is a projection, not a raw configuration export. Business
// secrets are never resolved here and routing/files/process arguments are omitted.
type providerBrief struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Transport      string `json:"transport,omitempty"`
	Description    string `json:"description,omitempty"`
	HasURL         bool   `json:"has_url"`
	HasSpec        bool   `json:"has_spec"`
	LocalProcess   bool   `json:"local_process"`
	AuthConfigured bool   `json:"auth_configured"`
	AllowlistCount int    `json:"allowlist_count"`
}

func configurationRedactor(cfg capability.Config) func(string) string {
	known := map[string]bool{}
	total := 0
	overflow := false
	add := func(value string) {
		if value == "" || known[value] || overflow {
			return
		}
		if len(known) >= 256 || len(value) > 65536-total {
			overflow = true
			return
		}
		known[value] = true
		total += len(value)
	}
	arguments := func(args []string) {
		for _, value := range args {
			add(value)
			if _, tail, ok := strings.Cut(value, "="); ok {
				add(tail)
			}
		}
	}
	for _, definition := range cfg.Credentials {
		arguments(definition.Command)
	}
	for _, p := range cfg.Providers {
		arguments(p.Command)
		for _, value := range p.Headers {
			add(value)
			fields := strings.Fields(value)
			if len(fields) > 1 && (strings.EqualFold(fields[0], "Bearer") || strings.EqualFold(fields[0], "Basic")) {
				for _, credential := range fields[1:] {
					add(credential)
				}
			}
		}
		for _, value := range p.Env {
			add(value)
		}
		for _, raw := range []string{p.URL, p.Spec, p.SpecBaseURL, p.CatalogSource} {
			u, err := url.Parse(raw)
			if err == nil {
				if u.User != nil {
					add(u.User.Username())
					password, _ := u.User.Password()
					add(password)
				}
				for _, values := range u.Query() {
					for _, value := range values {
						add(value)
					}
				}
			}
		}
	}
	if overflow {
		return func(text string) string {
			if text == "" {
				return ""
			}
			return "[REDACTED]"
		}
	}
	values := []string{}
	for value := range known {
		values = append(values, value)
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	pairs := []string{}
	for _, value := range values {
		pairs = append(pairs, value, "[REDACTED]")
	}
	replacer := strings.NewReplacer(pairs...)
	return func(text string) string {
		text = replacer.Replace(text)
		index := 0
		for count := 0; index < len(text); count++ {
			if count == 4096 {
				return text[:index] + "…"
			}
			_, size := utf8.DecodeRuneInString(text[index:])
			index += size
		}
		return text
	}
}

func safeProviderBrief(name string, p capability.ProviderConfig, redact func(string) string) providerBrief {
	auth := p.OAuth != nil || len(p.AuthBindings) > 0 || p.BearerCredential != "" || len(p.Headers) > 0 || len(p.HeaderCredentials) > 0 || len(p.Env) > 0 || len(p.EnvCredentials) > 0
	return providerBrief{Name: name, Type: p.Type, Transport: p.Transport, Description: redact(p.Description), HasURL: p.URL != "", HasSpec: p.Spec != "", LocalProcess: len(p.Command) > 0, AuthConfigured: auth, AllowlistCount: len(p.Allow)}
}
func describeConfiguration(c *cobra.Command, o *options, target string, refresh bool) error {
	ctx, cancel := context.WithTimeout(c.Context(), o.timeout)
	defer cancel()
	cfg, err := loadSelectedConfig(ctx, o)
	if err != nil {
		return printResult(c, o, configurationSelectionCandidates(o, err), err)
	}
	redact := configurationRedactor(cfg)
	if target != "" {
		p, ok := cfg.Providers[target]
		if !ok {
			if o.configExplicit {
				result, err := describeUnqualified(ctx, o, cfg, target, refresh)
				return printResult(c, o, result, err)
			}
			result, err := missingTarget(configurationRecords(cfg), target, false, candidateScope(o)...)
			return printResult(c, o, result, err)
		}
		if refresh {
			return capability.InvalidArgument("refresh applies to operation schema discovery")
		}
		return printResult(c, o, safeProviderBrief(target, p, redact), nil)
	}
	if refresh {
		return capability.InvalidArgument("refresh applies to operation schema discovery")
	}
	result := map[string]any{"providers": map[string]providerBrief{}}
	// Plain provider configurations and the installed registry have no artificial
	// bundle identity/version: only include optional metadata actually supplied.
	if cfg.Name != "" {
		result["name"] = cfg.Name
	}
	if cfg.Revision > 0 {
		result["revision"] = cfg.Revision
	}
	if cfg.Description != "" {
		result["description"] = redact(cfg.Description)
	}
	providers := result["providers"].(map[string]providerBrief)
	for name, p := range cfg.Providers {
		providers[name] = safeProviderBrief(name, p, redact)
	}
	return printResult(c, o, result, nil)
}
