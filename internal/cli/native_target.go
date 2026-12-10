package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type operationDescription struct {
	capability.Capability
	Provider providerBrief `json:"provider"`
}

func describeOperation(cfg capability.Config, name string, op capability.Capability) operationDescription {
	return operationDescription{Capability: op, Provider: safeProviderBrief(name, cfg.Providers[name], configurationRedactor(cfg))}
}

func executeConfiguredRequest(ctx context.Context, o *options, cfg capability.Config, req capability.Request) (any, error) {
	r := newRuntime(cfg, o)
	defer r.Close()
	provider, operation, qualified := strings.Cut(req.Target, ".")
	named := qualified && provider != "" && operation != "" &&
		(req.Action == "describe" || req.Action == "call" || req.Action == "plan")
	if !named {
		return r.Execute(ctx, req)
	}
	p, ok := cfg.Providers[provider]
	if !ok {
		return missingTarget(configurationRecords(cfg), req.Target, false, candidateScope(o)...)
	}
	if req.Action == "call" {
		if _, managed := p.Execution[operation]; managed {
			if !capability.HasArtifactDirectory(ctx) {
				base := os.Getenv("SKILL_CLI_HOME")
				var err error
				if base == "" {
					base, err = hostutil.CacheRoot()
				}
				if err != nil {
					return nil, capability.InvalidArgument("cannot resolve managed operation output directory")
				}
				dir, err := filepath.Abs(filepath.Join(base, "artifacts", o.profileID))
				if err != nil {
					return nil, capability.InvalidArgument("cannot resolve managed operation output directory")
				}
				ctx = capability.WithArtifactDirectory(ctx, dir)
			}
		} else if _, bounded := ctx.Deadline(); !bounded {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, o.timeout)
			defer cancel()
		}
	}
	// Discovery validates an MCP name before tools/call. The actual call still
	// runs once and its errors are not interpreted as local lookup failures.
	if req.Action == "call" && p.Type == "mcp" && req.ExpectedContract == "" && allowedInstalled(p, operation) {
		caps, err := listOperationCandidates(ctx, r, provider)
		if err != nil {
			return nil, err
		}
		found := false
		for _, cap := range caps {
			if cap.ID == req.Target {
				found = true
				break
			}
		}
		if !found {
			return missingConfiguredOperation(o, cfg, provider, req.Target, caps)
		}
	}
	result, err := r.Execute(ctx, req)
	if errors.Is(err, capability.ErrOperationNotFound) {
		caps, _ := listOperationCandidates(ctx, r, provider)
		return missingConfiguredOperation(o, cfg, provider, req.Target, caps)
	}
	if op, ok := result.(capability.Capability); ok && err == nil && req.Action == "describe" {
		return describeOperation(cfg, provider, op), nil
	}
	return result, err
}

func configurationRecords(cfg capability.Config) map[string]installedProvider {
	records := make(map[string]installedProvider, len(cfg.Providers))
	redact := configurationRedactor(cfg)
	for name, provider := range cfg.Providers {
		provider.Description = redact(provider.Description)
		records[name] = installedProvider{Config: capability.Config{
			Providers: map[string]capability.ProviderConfig{name: provider},
		}}
	}
	return records
}

func listOperationCandidates(ctx context.Context, r *capability.Runtime, provider string) ([]capability.Capability, error) {
	result, err := r.Execute(ctx, capability.Request{Action: "list", Target: provider})
	caps, _ := result.([]capability.Capability)
	return caps, err
}

func candidateScope(o *options) []string {
	var args []string
	if o.profileExplicit {
		args = append(args, "--profile", o.profile)
	}
	if o.configExplicit {
		args = append(args, "--conf", o.config)
	}
	return args
}

func configurationSelectionCandidates(o *options, err error) any {
	code, _ := capability.ErrorDetails(err)
	if o.bundleName == "" || code != "SKILL_CONFIG_NOT_FOUND" {
		return nil
	}
	names, readErr := listBundleNames(o)
	if readErr != nil {
		return nil
	}
	sort.SliceStable(names, func(i, j int) bool {
		return editDistance(o.bundleName, names[i]) < editDistance(o.bundleName, names[j])
	})
	candidates := []map[string]any{}
	for _, name := range names {
		if len(candidates) == 3 || editDistance(o.bundleName, name) > max(2, len([]rune(o.bundleName))/3) {
			break
		}
		args := []string{"skill-cli"}
		if o.profileExplicit {
			args = append(args, "--profile", o.profile)
		}
		args = append(args, "--conf", name, "describe")
		candidates = append(candidates, map[string]any{"target": name, "argv": args})
	}
	return map[string]any{"target": o.bundleName, "invoked": false, "candidates": candidates}
}

func missingConfiguredOperation(o *options, cfg capability.Config, provider, target string, caps []capability.Capability) (any, error) {
	records := configurationRecords(cfg)
	rec := records[provider]
	redact := configurationRedactor(cfg)
	for _, op := range caps {
		op.ID = strings.TrimPrefix(op.ID, provider+".")
		op.Description = redact(op.Description)
		rec.Capabilities = append(rec.Capabilities, op)
	}
	records[provider] = rec
	return missingTarget(records, target, true, candidateScope(o)...)
}

func describeUnqualified(ctx context.Context, o *options, cfg capability.Config, target string, refresh bool) (any, error) {
	r := newRuntime(cfg, o)
	defer r.Close()
	result, err := r.Execute(ctx, capability.Request{Action: "list", AllTools: true, BestEffort: true, Refresh: refresh})
	discovery, ok := result.(capability.DiscoveryResult)
	if !ok {
		return result, err
	}
	type candidate struct {
		Target string   `json:"target"`
		Argv   []string `json:"argv"`
	}
	matches := []candidate{}
	for _, op := range discovery.Items {
		if _, name, _ := strings.Cut(op.ID, "."); name == target {
			args := append([]string{"skill-cli"}, candidateScope(o)...)
			matches = append(matches, candidate{op.ID, append(args, "describe", "--", op.ID)})
		}
	}
	if !discovery.Complete {
		return map[string]any{"target": target, "invoked": false, "candidates": matches[:min(5, len(matches))], "failures": discovery.Failures},
			capability.NewFault("DISCOVERY_INCOMPLETE", "some providers could not be checked for the operation name", "Use an exact provider.operation from data.candidates or check the failed providers.", nil)
	}
	switch len(matches) {
	case 1:
		id := matches[0].Target
		result, err := r.Execute(ctx, capability.Request{Action: "describe", Target: id})
		if op, ok := result.(capability.Capability); ok && err == nil {
			provider, _, _ := strings.Cut(id, ".")
			return describeOperation(cfg, provider, op), nil
		}
		return result, err
	case 0:
		return missingTarget(configurationRecords(cfg), target, false, candidateScope(o)...)
	default:
		return map[string]any{"target": target, "invoked": false, "candidates": matches[:min(5, len(matches))]},
			capability.NewFault("AMBIGUOUS_TARGET", "operation name matches more than one provider", "Keep the same configuration selected and describe an exact provider.operation from data.candidates.", nil)
	}
}
