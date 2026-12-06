package capability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// ExecuteUpload keeps opened files in the native process. The gateway Request
// format cannot represent files or ask the runtime host to open local paths.
func (r *Runtime) ExecuteUpload(ctx context.Context, target string, args map[string]any, options UploadOptions, dryRun bool, expected string) (any, error) {
	notInvoked := map[string]any{"target": target, "invoked": false}
	name, op, err := splitID(target)
	if err != nil {
		return notInvoked, err
	}
	cfg, exists := r.config.Providers[name]
	if !exists {
		return notInvoked, NewFault("PROVIDER_NOT_FOUND", "provider is not configured", "Use list to find the exact provider name.", nil)
	}
	if cfg.Type != "openapi" {
		return notInvoked, InvalidArgument("file bindings and media selection require an OpenAPI operation")
	}
	if !permitted(cfg, op) {
		return notInvoked, NewFault("PERMISSION_DENIED", "operation denied by provider allowlist", "Use an allowed operation or have the operator update the provider policy.", nil)
	}
	if expected != "" && !validContractHash(expected) {
		return notInvoked, InvalidArgument("expect-contract requires the SHA-256 returned by call --dry-run")
	}
	provider, err := r.provider(ctx, name)
	if err != nil {
		return notInvoked, err
	}
	raw, release, err := providerLease(provider)
	if err != nil {
		return notInvoked, err
	}
	api, ok := raw.(*openAPIProvider)
	if !ok {
		release()
		return notInvoked, InvalidArgument("file bindings require an OpenAPI transport")
	}
	var hash string
	if dryRun || expected != "" {
		contract, err := api.Describe(ctx, op)
		if err != nil {
			release()
			return notInvoked, err
		}
		contract.ID = target
		release()
		digest, err := r.contractHash(name, contract, provider)
		if err != nil {
			return notInvoked, err
		}
		hash = uploadContractHash(digest, options)
		if expected != "" && hash != expected {
			return notInvoked, NewFault("CONTRACT_CHANGED", "upload contract changed since planning", "Run call --dry-run again and review the upload options.", nil)
		}
		raw, release, err = providerLease(provider)
		if err != nil {
			return notInvoked, err
		}
		if raw != api {
			release()
			return notInvoked, NewFault("CONTRACT_CHANGED", "OpenAPI definition changed during inspection", "Run call --dry-run again.", nil)
		}
	}
	defer release()
	data, err := api.Upload(ctx, op, args, options, dryRun)
	if dryRun && err == nil {
		return uploadPlan{Target: target, ContractHash: hash, Upload: data, Valid: true}, nil
	}
	if dryRun && err != nil {
		notInvoked["upload"] = data
		return notInvoked, err
	}
	return data, err
}

type uploadPlan struct {
	Target       string `json:"target"`
	ContractHash string `json:"contractHash"`
	Upload       any    `json:"upload"`
	Valid        bool   `json:"valid"`
	Invoked      bool   `json:"invoked"`
}

func uploadContractHash(digest string, options UploadOptions) string {
	type binding struct {
		Pointer  string
		Encoding string
	}
	files := make([]binding, 0, len(options.Files))
	for _, file := range options.Files {
		files = append(files, binding{file.Pointer, file.Encoding})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Pointer < files[j].Pointer })
	encoded, _ := json.Marshal(struct {
		Contract    string
		ContentType string
		Files       []binding
	}{digest, options.ContentType, files})
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:])
}
