package capability

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

type OpenAPIAuthBinding struct {
	Credential string              `json:"credential,omitempty"`
	OAuth      *oauthclient.Config `json:"oauth,omitempty"`
}

type OpenAPISecurity struct {
	Requirements openapi3.SecurityRequirements `json:"requirements"`
	Managed      bool                          `json:"managed"`
}

func openAPIOAuthBinding(p ProviderConfig) (string, *oauthclient.Config) {
	for name, binding := range p.AuthBindings {
		if binding.OAuth != nil {
			return name, binding.OAuth
		}
	}
	return "", nil
}

// OAuthConfig returns the provider's single interactive OAuth configuration.
func OAuthConfig(p ProviderConfig) *oauthclient.Config {
	if p.OAuth != nil {
		return p.OAuth
	}
	_, cfg := openAPIOAuthBinding(p)
	return cfg
}

// CheckOpenAPIOAuth validates the configured auth scheme against the source
// contract before the CLI starts interactive OAuth consent.
func CheckOpenAPIOAuth(ctx context.Context, p ProviderConfig, maxBytes int64) error {
	if p.Type != "openapi" || OAuthConfig(p) == nil {
		return nil
	}
	provider, err := newOpenAPI(ctx, p, maxBytes)
	if err != nil {
		return err
	}
	return provider.Close()
}

func validateOpenAPIBindings(p ProviderConfig, defs map[string]credentials.Definition) error {
	if len(p.AuthBindings) == 0 && len(p.AuthPreference) == 0 {
		return nil
	}
	bad := func(message string) error {
		return NewFault("CONFIG_ERROR", message, "Use a trusted local OpenAPI configuration with named security scheme bindings.", nil)
	}
	u, err := url.Parse(p.URL)
	if p.Type != "openapi" || p.CatalogSource != "" || err != nil || validateURL(p.URL) != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Scheme != "https" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return bad("OpenAPI auth bindings require an explicit HTTPS provider URL in local configuration")
	}
	if p.OAuth != nil || p.BearerCredential != "" || len(p.HeaderCredentials) > 0 || headersUseEnvironment(p.Headers) {
		return bad("OpenAPI auth bindings cannot be combined with provider-wide credentials")
	}
	for header := range p.Headers {
		if strings.EqualFold(header, "Authorization") || strings.EqualFold(header, "Cookie") {
			return bad("provide Authorization or Cookie credentials through OpenAPI auth bindings")
		}
	}
	seen := map[string]bool{}
	for _, scheme := range p.AuthPreference {
		if _, ok := p.AuthBindings[scheme]; !ok || seen[scheme] {
			return bad("auth_preference must name a distinct set of configured schemes")
		}
		seen[scheme] = true
	}
	oauths := 0
	for scheme, binding := range p.AuthBindings {
		if scheme == "" || len(scheme) > 256 || (binding.Credential == "") == (binding.OAuth == nil) {
			return bad("each OpenAPI scheme must bind one named credential or one OAuth configuration")
		}
		if binding.OAuth == nil {
			if _, ok := defs[binding.Credential]; !ok {
				return bad("OpenAPI scheme references an unknown credential")
			}
			continue
		}
		oauths++
		if oauths > 1 {
			return bad("configure at most one OpenAPI OAuth scheme with an explicit issuer and registered client")
		}
		if err := oauthclient.ValidateOpenAPI(p.URL, *binding.OAuth); err != nil {
			return CredentialFault(err)
		}
	}
	return nil
}

type openAPIAuthStep struct {
	header     string
	credential string
	bearer     bool
}

type openAPIAuthPlan []openAPIAuthStep
type openAPIAuthKey struct{}

func openAPIAuthHeader(s string) bool {
	switch strings.ToLower(s) {
	case "host", "content-length", "transfer-encoding", "connection", "proxy-connection",
		"upgrade", "te", "trailer", "proxy-authorization", "cookie", "accept", "accept-encoding", "content-type":
		return false
	default:
		return httpToken(s)
	}
}

func (p *openAPIProvider) validateAuthSchemes() error {
	for name, b := range p.cfg.AuthBindings {
		ref := p.securitySchemes[name]
		if ref == nil || ref.Value == nil {
			return NewFault("CONFIG_ERROR", "OpenAPI auth binding references an unknown security scheme", "Match the binding name to components.securitySchemes.", nil)
		}
		s := ref.Value
		var supported bool
		switch s.Type {
		case "apiKey":
			supported = b.OAuth == nil && s.In == "header" && openAPIAuthHeader(s.Name)
		case "http":
			supported = strings.EqualFold(s.Scheme, "bearer") && b.OAuth == nil
		case "oauth2":
			supported = b.OAuth == nil || s.Flows != nil && s.Flows.AuthorizationCode != nil
		case "openIdConnect":
			supported = true
		}
		if !supported {
			return NewFault("CONFIG_ERROR", "unsupported OpenAPI auth scheme or credential binding", "Configure a header API key, bearer token, or authorization-code OAuth binding.", nil)
		}
		if s.Type == "apiKey" && s.In == "header" {
			for header := range p.cfg.Headers {
				if strings.EqualFold(header, s.Name) {
					return InvalidArgument("OpenAPI API key header conflicts with a configured header")
				}
			}
		}
	}
	return nil
}

func (p *openAPIProvider) authPlan(requirements openapi3.SecurityRequirements) (openAPIAuthPlan, error) {
	if len(requirements) == 0 {
		return nil, nil
	}
	var plans []openAPIAuthPlan
	var preferred openAPIAuthPlan
	var hasPreferred bool
	preference := slices.Clone(p.cfg.AuthPreference)
	sort.Strings(preference)
	seen := map[string]bool{}
	for _, requirement := range requirements {
		names := make([]string, 0, len(requirement))
		for name := range requirement {
			names = append(names, name)
		}
		sort.Strings(names)
		if len(names) == 0 && len(preference) == 0 {
			return nil, nil
		}
		plan, ok := p.authAlternative(requirement, names)
		if !ok {
			continue
		}
		if len(preference) > 0 && slices.Equal(preference, names) {
			preferred, hasPreferred = plan, true
		}
		key := strings.Join(names, "\x00")
		if !seen[key] {
			seen[key] = true
			plans = append(plans, plan)
		}
	}
	if hasPreferred {
		return preferred, nil
	}
	if seen[""] {
		return nil, nil
	}
	if len(plans) == 1 {
		return plans[0], nil
	}
	if len(plans) > 1 {
		return nil, NewFault("AUTH_AMBIGUOUS", "multiple OpenAPI auth alternatives are configured", "Select the operation's schemes using auth_preference.", nil)
	}
	return nil, NewFault("AUTH_REQUIRED", "OpenAPI operation has no matching configured credentials", "Run describe and bind a complete security requirement in local configuration. No business request was sent.", nil)
}

func (p *openAPIProvider) authRequirements(o operation) openapi3.SecurityRequirements {
	if o.op.Security != nil {
		return *o.op.Security
	}
	return p.security
}

func (p *openAPIProvider) authAlternative(req openapi3.SecurityRequirement, names []string) (openAPIAuthPlan, bool) {
	var plan openAPIAuthPlan
	seen := map[string]bool{}
	for _, name := range names {
		binding, ok := p.cfg.AuthBindings[name]
		if !ok {
			return nil, false
		}
		ref := p.securitySchemes[name]
		if ref == nil || ref.Value == nil {
			return nil, false
		}
		step := openAPIAuthStep{header: "Authorization", credential: binding.Credential, bearer: true}
		if s := ref.Value; s.Type == "apiKey" {
			step = openAPIAuthStep{header: s.Name, credential: binding.Credential}
		}
		if binding.OAuth != nil {
			for _, scope := range req[name] {
				if !slices.Contains(binding.OAuth.Scopes, scope) {
					return nil, false
				}
			}
		}
		key := strings.ToLower(step.header)
		if seen[key] {
			return nil, false
		}
		seen[key] = true
		plan = append(plan, step)
	}
	return plan, true
}

func applyOpenAPIAuth(r *http.Request, cfg ProviderConfig) error {
	if len(cfg.AuthBindings) == 0 {
		return nil
	}
	plan, ok := r.Context().Value(openAPIAuthKey{}).(openAPIAuthPlan)
	if !ok {
		return requireNamedOpenAPIOperation(cfg)
	}
	for _, step := range plan {
		if _, exists := r.Header[http.CanonicalHeaderKey(step.header)]; exists {
			return InvalidArgument("request header conflicts with OpenAPI authorization")
		}
	}
	for _, step := range plan {
		var value string
		var err error
		if step.credential != "" {
			value, err = resolveCredential(r.Context(), cfg, step.credential)
		} else if cfg.oauthManager != nil {
			value, err = cfg.oauthManager.Token(r.Context())
			err = CredentialFault(err)
		} else {
			return NewFault("CONFIG_ERROR", "OpenAPI OAuth session manager is unavailable", "Reload the provider configuration.", nil)
		}
		if err != nil {
			return err
		}
		if step.bearer {
			value = "Bearer " + value
		}
		r.Header.Set(step.header, value)
	}
	return nil
}

func requireNamedOpenAPIOperation(cfg ProviderConfig) error {
	if len(cfg.AuthBindings) == 0 {
		return nil
	}
	return NewFault("AUTH_REQUIRED", "request has no OpenAPI operation security selection", "Use a named OpenAPI operation for this provider. No business request was sent.", nil)
}

func withOpenAPIAuth(req *http.Request, plan openAPIAuthPlan) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), openAPIAuthKey{}, plan))
}
