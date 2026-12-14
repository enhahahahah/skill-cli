package capability

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

type CallPlan struct {
	Pagination   *PaginationLimits `json:"pagination,omitempty"`
	Target       string            `json:"target"`
	Args         map[string]any    `json:"args"`
	ContractHash string            `json:"contractHash"`
	Contract     Capability        `json:"contract"`
	Valid        bool              `json:"valid"`
	Invoked      bool              `json:"invoked"`
}

func validContractHash(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != 71 {
		return false
	}
	_, err := hex.DecodeString(value[7:])
	return err == nil
}
func (r *Runtime) contractHash(name string, cap Capability, providers ...Provider) (string, error) {
	cfg := r.config.Providers[name]
	if cfg.Type == "openapi" && cfg.URL == "" && len(providers) > 0 {
		raw, release, err := providerLease(providers[0])
		if err != nil {
			return "", err
		}
		defer release()
		if api, ok := raw.(*openAPIProvider); ok {
			_, operationID, err := splitID(cap.ID)
			if err != nil {
				return "", err
			}
			cfg.URL = api.ops[operationID].serverURL
		}
	}
	// Normalize nested structs/maps through JSON so field order on a cached
	// representation cannot change a digest. No remote resource is loaded.
	raw, err := json.Marshal(struct {
		Provider ProviderConfig `json:"provider"`
		Contract Capability     `json:"contract"`
	}{cfg, cap})
	if err != nil {
		return "", NewFault("SCHEMA_UNSUPPORTED", "operation contract cannot be serialized", "Inspect the provider metadata.", nil)
	}
	var normalized any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&normalized) != nil {
		return "", NewFault("SCHEMA_UNSUPPORTED", "operation contract is not JSON", "Inspect the provider metadata.", nil)
	}
	if root, ok := normalized.(map[string]any); ok {
		if contract, ok := root["contract"].(map[string]any); ok {
			for _, key := range []string{"annotations", "inputSchema", "outputSchema"} {
				if contract[key] == nil {
					delete(contract, key)
				}
			}
		}
	}
	canonical, _ := json.Marshal(normalized)
	sum := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
func (r *Runtime) inspectOperation(ctx context.Context, name, op string, refresh bool) (Provider, Capability, error) {
	var session Provider
	if r.config.Providers[name].Type == "mcp" {
		var err error
		session, err = r.provider(ctx, name)
		if err != nil {
			return nil, Capability{}, err
		}
	}
	caps, err := r.catalog(ctx, name, refresh)
	if err != nil {
		return nil, Capability{}, err
	}
	p, err := r.provider(ctx, name)
	if err != nil {
		return nil, Capability{}, err
	}
	if session != nil && session != p {
		return nil, Capability{}, NewFault("CONTRACT_CHANGED", "MCP session changed during inspection", "Inspect or plan again before invoking. No business operation was sent.", nil)
	}
	underlying, release, err := providerLease(p)
	if err != nil {
		return nil, Capability{}, err
	}
	defer release()
	if describe, ok := underlying.(interface {
		Describe(context.Context, string) (Capability, error)
	}); ok {
		cap, err := describe.Describe(ctx, op)
		cap.ID = name + "." + op
		return p, cap, err
	}
	for _, cap := range caps {
		if cap.ID == op {
			cap.ID = name + "." + op
			return p, cap, nil
		}
	}
	return nil, Capability{}, NewFault("NOT_FOUND", "unknown operation", "List the provider and use an exact operation ID.", ErrOperationNotFound)
}
func validateContract(ctx context.Context, p Provider, op string, cap Capability, args map[string]any) error {
	underlying, release, err := providerLease(p)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := underlying.(*mcpProvider); ok {
		return validateMCPSchema(cap.InputSchema, args)
	}
	if validator, ok := underlying.(interface {
		Validate(context.Context, string, map[string]any) error
	}); ok {
		return validator.Validate(ctx, op, args)
	}
	return NewFault("SCHEMA_UNSUPPORTED", "provider has no argument validator", "Inspect describe; no operation was sent.", nil)
}
func (r *Runtime) plan(name string, cap Capability, args map[string]any, provider Provider) (any, error) {
	digest, err := r.contractHash(name, cap, provider)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return CallPlan{Target: cap.ID, Args: args, ContractHash: digest, Contract: cap, Valid: true, Invoked: false}, nil
}
