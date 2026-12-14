package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

const (
	// catalogURLEnv names the environment variable that holds the address of
	// the catalog a platform fronts skill-cli with. No address is built in:
	// when the variable is unset, skill-cli has no default service address.
	catalogURLEnv = "SKILL_CLI_CATALOG_URL"
	// catalogTokenEnv names the environment variable that holds the token for
	// the catalog at catalogURLEnv. A platform sets both variables before it
	// starts an agent, so every request made by that agent is attributed to one
	// user. No token is compiled into the binary.
	catalogTokenEnv = "SKILL_CLI_CATALOG_TOKEN"
)

// catalogURLFromEnv returns the address in catalogURLEnv, without a trailing
// slash, or "" when the variable is unset.
func catalogURLFromEnv() string {
	return strings.TrimRight(os.Getenv(catalogURLEnv), "/")
}

// sameCatalogURL reports whether a catalog address selects the one configured
// in catalogURLEnv.
func sameCatalogURL(raw string) bool {
	configured := catalogURLFromEnv()
	return configured != "" && strings.TrimRight(raw, "/") == configured
}

// withCatalogBinding adds one source binding for the catalog at catalogURLEnv:
// its origin receives the token in catalogTokenEnv. A binding in settings.json
// for that origin has priority. Without catalogURLEnv the bindings are returned
// unchanged and no token is attached.
func withCatalogBinding(bindings map[string]hostutil.SourceBinding) (map[string]hostutil.SourceBinding, error) {
	raw := os.Getenv(catalogURLEnv)
	if raw == "" {
		return bindings, nil
	}
	origin, err := hostutil.SourceOrigin(raw)
	if err != nil {
		return nil, capability.InvalidArgument(catalogURLEnv + " must be an HTTP(S) address")
	}
	merged := make(map[string]hostutil.SourceBinding, len(bindings)+1)
	for key, binding := range bindings {
		normalized, err := hostutil.SourceOrigin(key)
		if err == nil {
			key = normalized
		}
		merged[key] = binding
	}
	if _, explicit := merged[origin]; !explicit {
		merged[origin] = hostutil.SourceBinding{Header: "Authorization", Env: catalogTokenEnv}
	}
	return merged, nil
}

func catalogCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "catalog", Short: "Configure an authenticated advanced skill invocation service"}
	var credential, tokenEnv, oauthFile string
	use := &cobra.Command{Use: "use <collection-url>", Args: cobra.ExactArgs(1), Short: "Save the remote catalog without fetching plugins", RunE: func(c *cobra.Command, a []string) error {
		if _, err := catalog.New(catalog.Options{BaseURL: a[0], Token: "configuration-validation", MaxBytes: o.maxBytes}); err != nil {
			return err
		}
		if tokenEnv != "" && (!credentials.ValidEnv(tokenEnv) || credential != "") {
			return capability.InvalidArgument("choose exactly one credential alias or token-env variable")
		}
		if credential != "" && !credentials.ValidName(credential) {
			return capability.InvalidArgument("invalid catalog credential alias")
		}
		oauthConfig, err := readCatalogOAuth(a[0], oauthFile)
		if err != nil {
			return err
		}
		err = o.editSettings(func(s *settings) error {
			s.CatalogSource = a[0]
			s.CatalogCredential = credential
			s.CatalogTokenEnv = tokenEnv
			s.CatalogOAuth = oauthConfig
			return nil
		})
		return printResult(c, o, map[string]any{"catalog_source": a[0], "credential": credential, "token_env": tokenEnv, "oauth": oauthConfig != nil, "state": "saved"}, err)
	}}
	use.Flags().StringVar(&credential, "credential", "", "Secret store alias; token values are never accepted")
	use.Flags().StringVar(&tokenEnv, "token-env", "", "Environment variable name supplied by a trusted credential broker")
	use.Flags().StringVar(&oauthFile, "oauth-config", "", "Trusted local OAuth JSON configuration; tokens are stored only in the secret store")
	use.MarkFlagsMutuallyExclusive("credential", "token-env", "oauth-config")
	root.AddCommand(use, catalogAuthCommand(o))
	root.AddCommand(&cobra.Command{Use: "status", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		s, e := o.readSettings()
		return printResult(c, o, map[string]any{"catalog_source": s.CatalogSource, "credential": s.CatalogCredential, "token_env": s.CatalogTokenEnv, "oauth": s.CatalogOAuth != nil}, e)
	}})
	root.AddCommand(&cobra.Command{Use: "clear", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		e := o.editSettings(func(s *settings) error {
			s.CatalogSource = ""
			s.CatalogCredential = ""
			s.CatalogTokenEnv = ""
			s.CatalogOAuth = nil
			return nil
		})
		return printResult(c, o, map[string]string{"state": "removed"}, e)
	}})
	return root
}

func catalogClient(ctx context.Context, o *options) (*catalog.Client, error) {
	token := ""
	var transport http.RoundTripper = hostutil.Transport()
	if o.catalogOAuth != nil {
		if o.catalogCredential != "" || o.catalogTokenEnv != "" {
			return nil, capability.InvalidArgument("choose exactly one catalog authentication source")
		}
		manager, err := catalogOAuthManager(o)
		if err != nil {
			return nil, err
		}
		token, err = manager.Token(ctx)
		if err != nil {
			return nil, catalogOAuthFault(err)
		}
		transport, err = oauthclient.NewResourceTransport(o.catalogURL, o.catalogOAuth.Network)
		if err != nil {
			return nil, catalogOAuthFault(err)
		}
	}

	if o.catalogTokenEnv != "" {
		if o.catalogCredential != "" || !credentials.ValidEnv(o.catalogTokenEnv) {
			return nil, capability.InvalidArgument("choose exactly one catalog credential source")
		}
		value, err := credentials.Normalize(os.Getenv(o.catalogTokenEnv))
		if err != nil {
			return nil, capability.CredentialFault(err)
		}
		token = value
	}
	if o.catalogCredential != "" {
		resolver := credentials.New(map[string]credentials.Definition{o.catalogCredential: {Source: "keyring"}}, o.credentialStore)
		value, err := resolver.Resolve(ctx, o.catalogCredential)
		if err != nil {
			return nil, capability.CredentialFault(err)
		}
		token = value
	}
	return catalog.New(catalog.Options{BaseURL: o.catalogURL, Token: token, MaxBytes: o.maxBytes, Client: &http.Client{Transport: transport}})
}

func executeCatalog(ctx context.Context, o *options, req capability.Request) (any, error) {
	if req.ReadOnly {
		return nil, capability.InvalidArgument("--read-only requires trusted local configuration; remote catalogs do not support it")
	}
	if req.Paginate {
		return nil, capability.InvalidArgument("HTTP/OpenAPI pagination applies to native config or local runtime gateway, not remote catalog invocation")
	}
	if req.Refresh {
		return nil, capability.InvalidArgument("remote catalog metadata is revalidated on every use; --refresh is native-mode only")
	}
	if req.Match != "" && req.Match != "ranked" && req.Match != "substring" {
		return nil, capability.InvalidArgument("match must be ranked or substring")
	}
	if req.Limit < 0 {
		return nil, capability.InvalidArgument("limit must not be negative")
	}
	if req.BestEffort || req.AllTools {
		return nil, capability.InvalidArgument("remote catalogs do not support --best-effort or --tools; select one skill instead")
	}
	client, err := catalogClient(ctx, o)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	if (req.Action == "search" && req.Target == "") || (req.Action == "list" && req.Target == "") {
		if req.Match != "" && req.Match != "ranked" {
			return nil, capability.InvalidArgument("global catalog search uses server ranking; omit --match substring")
		}
		limit := req.Limit
		if limit == 0 {
			limit = 5
		}
		if limit > 50 {
			return nil, capability.InvalidArgument("catalog search limit must be 1-50")
		}
		return client.Search(ctx, req.Query, limit, o.catalogCursor)
	}
	if o.catalogCursor != "" {
		return nil, capability.InvalidArgument("--cursor applies to remote skill search/browse only")
	}
	if req.ProvidersOnly {
		return nil, capability.InvalidArgument("--providers cannot combine with a selected remote skill")
	}
	if req.Action == "list" || req.Action == "search" {
		skill, err := client.Get(ctx, req.Target)
		if err != nil {
			return nil, err
		}
		caps := catalogCapabilities(skill)
		if req.Action == "search" {
			if req.Match == "substring" {
				selected := []capability.Capability{}
				for _, v := range caps {
					if strings.Contains(strings.ToLower(v.ID+" "+v.Description), strings.ToLower(req.Query)) {
						selected = append(selected, v)
					}
				}
				caps = selected
			} else {
				caps = capability.NewSearchIndex(caps, nil).Search(req.Query)
			}
		}
		if req.Limit > 0 && len(caps) > req.Limit {
			caps = caps[:req.Limit]
		}
		for i := range caps {
			caps[i].InputSchema = nil
			caps[i].OutputSchema = nil
			if !req.Full {
				caps[i].Annotations = nil
			}
		}
		return caps, nil
	}
	if req.Action != "describe" && req.Action != "call" && req.Action != "validate" && req.Action != "plan" {
		return nil, capability.InvalidArgument("remote catalogs support list/search/describe/call; raw HTTP is not exposed")
	}
	if req.Action == "describe" && !strings.Contains(req.Target, ".") {
		skill, err := client.Get(ctx, req.Target)
		if err != nil {
			return nil, err
		}
		imports := []map[string]any{}
		for i, source := range skill.Sources {
			name := skill.ID
			if len(skill.Sources) > 1 {
				name = fmt.Sprintf("%s-%d", skill.ID, i+1)
			}
			imports = append(imports, map[string]any{"type": source.Type, "url": source.URL, "argv": []string{"skill-cli", "import", source.URL, "--name", name, "--type", source.Type}})
		}
		return map[string]any{"id": skill.ID, "name": skill.Name, "description": skill.Description, "revision": skill.Revision, "sources": skill.Sources, "suggested_imports": imports, "imported": false}, nil
	}
	skillID, opID, ok := strings.Cut(req.Target, ".")
	if !ok || skillID == "" || opID == "" {
		return nil, capability.InvalidArgument("use skill.operation as target")
	}
	skill, err := client.Get(ctx, skillID)
	if err != nil {
		return nil, err
	}
	var op *catalog.Operation
	for i := range skill.Operations {
		if skill.Operations[i].ID == opID {
			op = &skill.Operations[i]
			break
		}
	}
	if op == nil {
		return nil, capability.NewFault("NOT_FOUND", "operation is not available in this skill", "List the selected skill and use an exact operation ID.", nil)
	}
	cap := capability.Capability{ID: skill.ID + "." + op.ID, Description: op.Description, Protocol: "gateway", InputSchema: op.InputSchema, OutputSchema: op.OutputSchema, Annotations: op.Annotations}
	if req.Action == "describe" {
		return cap, nil
	}
	if err := validateCatalogArgs(op.InputSchema, req.Args); err != nil {
		return nil, err
	}
	contract := struct {
		BaseURL, Identity, VisibilityID, Revision string
		Capability                                capability.Capability
	}{o.catalogURL, client.Identity(), skill.VisibilityID, skill.Revision, cap}
	raw, err := json.Marshal(contract)
	if err != nil {
		return nil, capability.InvalidArgument("operation contract is not JSON")
	}
	sum := sha256.Sum256(raw)
	hash := "sha256:" + hex.EncodeToString(sum[:])
	if req.Action == "plan" || req.Action == "validate" {
		return map[string]any{"target": req.Target, "args": req.Args, "valid": true, "invoked": false, "revision": skill.Revision, "contractHash": hash, "contract": cap}, nil
	}
	if req.ExpectedContract != "" && req.ExpectedContract != hash {
		return nil, capability.NewFault("CONTRACT_CHANGED", "remote operation contract changed", "Run call --dry-run again and review the new contract before invoking.", nil)
	}
	approval := ""
	if o.approvalCredential != "" {
		resolver := credentials.New(map[string]credentials.Definition{o.approvalCredential: {Source: "keyring"}}, o.credentialStore)
		approval, err = resolver.Resolve(ctx, o.approvalCredential)
		if err != nil {
			return nil, capability.CredentialFault(err)
		}
	}
	result, err := client.InvokeDetailed(ctx, skill.ID, op.ID, skill.Revision, req.Args, catalog.InvocationOptions{ID: o.invocationID, ApprovalToken: approval})
	code, _ := capability.ErrorDetails(err)
	if code == "REVISION_CHANGED" {
		fresh, reloadErr := client.GetWithSecrets(ctx, skill.ID, approval)
		info := map[string]any{"invoked": false, "previous_revision": skill.Revision}
		if reloadErr == nil {
			info["current_revision"] = fresh.Revision
		} else {
			reloadCode, _ := capability.ErrorDetails(reloadErr)
			info["reload_error"] = reloadCode
		}
		if wrapped, ok := result.(capability.WithMetadata); ok {
			result = capability.WithMetadata{Data: info, Meta: wrapped.Meta}
		} else {
			result = info
		}
		return result, capability.NewFault("REVISION_CHANGED", "skill revision changed; operation was not replayed", "Inspect the current definition and validate arguments again before a new call.", nil)
	}
	return result, err
}

func catalogCapabilities(skill catalog.Skill) []capability.Capability {
	out := make([]capability.Capability, 0, len(skill.Operations))
	for _, op := range skill.Operations {
		out = append(out, capability.Capability{ID: skill.ID + "." + op.ID, Description: op.Description, Protocol: "gateway", InputSchema: op.InputSchema, OutputSchema: op.OutputSchema, Annotations: op.Annotations})
	}
	return out
}

func validateCatalogArgs(schema any, args map[string]any) error {
	raw, err := json.Marshal(schema)
	if err != nil || len(raw) > 1<<20 {
		return capability.NewFault("SCHEMA_UNSUPPORTED", "invalid or oversized operation schema", "Inspect describe; no invocation was sent.", nil)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return capability.InvalidArgument("invalid operation schema")
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	const resource = "https://skill-cli.invalid/catalog-input.json"
	if err = compiler.AddResource(resource, doc); err != nil {
		return capability.NewFault("SCHEMA_UNSUPPORTED", "operation schema cannot be loaded", "No invocation was sent.", nil)
	}
	compiled, err := compiler.Compile(resource)
	if err != nil {
		return capability.NewFault("SCHEMA_UNSUPPORTED", "operation schema has invalid or unsupported references", "Remote schema fetching is disabled; no invocation was sent.", nil)
	}
	if args == nil {
		args = map[string]any{}
	}
	if err = compiled.Validate(args); err != nil {
		return capability.NewFault("INVALID_ARGUMENT", fmt.Sprint(err), "Correct arguments against describe; no invocation was sent.", nil)
	}
	return nil
}
