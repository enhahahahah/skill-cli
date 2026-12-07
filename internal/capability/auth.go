package capability

import (
	"context"
	"errors"
	"strings"

	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

// CredentialFault converts a deliberately redacted credential error into the
// common machine-readable envelope. Backend stderr never becomes a cause.
func CredentialFault(err error) error {
	if err == nil {
		return nil
	}
	var fault *credentials.Error
	if errors.As(err, &fault) {
		return NewFault(fault.Code, fault.Message, fault.Hint, nil)
	}
	return err
}
func validateAuthBindings(c ProviderConfig, defs map[string]credentials.Definition) error {
	bad := func(message string) error {
		return NewFault("CONFIG_ERROR", message, "Correct credential references and destination bindings in the provider config.", nil)
	}
	if err := validateOpenAPIBindings(c, defs); err != nil {
		return err
	}
	if c.OAuth != nil {
		if c.CatalogSource != "" && (c.OAuth.Network != nil || c.OAuth.ClientSecretCredential != "") {
			return bad("catalog providers cannot select host OAuth secrets or network policy")
		}
		if c.Type != "mcp" || (c.Transport != "http" && c.Transport != "sse") {
			return bad("OAuth requires a remote HTTP/SSE MCP provider")
		}
		if c.BearerCredential != "" || len(c.HeaderCredentials) > 0 || len(c.Env) > 0 || len(c.EnvCredentials) > 0 {
			return bad("OAuth cannot be combined with other provider credential bindings")
		}
		if err := oauthclient.Validate(c.URL, *c.OAuth); err != nil {
			return CredentialFault(err)
		}
	}
	refs := []string{}
	if c.BearerCredential != "" {
		refs = append(refs, c.BearerCredential)
	}
	seen := map[string]bool{}
	if c.BearerCredential != "" {
		seen["authorization"] = true
	}
	checkHeader := func(name string) error {
		canonical := strings.ToLower(name)
		if seen[canonical] {
			return bad("duplicate authentication header binding")
		}
		seen[canonical] = true
		if !httpToken(name) {
			return bad("invalid authentication header name")
		}
		switch canonical {
		case "mcp-session-id", "mcp-protocol-version", "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "upgrade", "te", "trailer", "proxy-authorization":
			return bad("authentication cannot override routing or connection headers")
		}
		return nil
	}
	for name, value := range c.Headers {
		if err := checkHeader(name); err != nil {
			return err
		}
		if err := validateBinding(value, true); err != nil {
			return err
		}
		if c.OAuth != nil && strings.EqualFold(name, "Authorization") {
			return bad("OAuth cannot be combined with an Authorization header")
		}
	}
	for name, ref := range c.HeaderCredentials {
		if err := checkHeader(name); err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	envSeen := map[string]bool{}
	for name, value := range c.Env {
		if err := validateBinding(value, false); err != nil {
			return err
		}
		if !credentials.ValidEnv(name) || envSeen[strings.ToUpper(name)] {
			return bad("invalid stdio environment name")
		}
		envSeen[strings.ToUpper(name)] = true
	}
	for name, ref := range c.EnvCredentials {
		if !credentials.ValidEnv(name) || envSeen[strings.ToUpper(name)] {
			return bad("invalid or duplicate stdio environment credential binding")
		}
		envSeen[strings.ToUpper(name)] = true
		refs = append(refs, ref)
	}
	if (len(c.EnvCredentials) > 0 || len(c.Env) > 0) && (c.Type != "mcp" || c.Transport != "stdio") {
		return bad("env requires an MCP stdio provider")
	}
	if c.Type == "mcp" && c.Transport == "stdio" && (c.BearerCredential != "" || len(c.HeaderCredentials) > 0 || len(c.Headers) > 0) {
		return bad("MCP stdio uses env, not HTTP headers")
	}
	for _, ref := range refs {
		if _, ok := defs[ref]; !ok {
			return bad("unknown credential reference")
		}
	}
	// OpenAPI may resolve the business origin from servers when loaded. Source
	// credentials remain separate; business auth is bound to that resolved URL.
	managed := c.BearerCredential != "" || len(c.HeaderCredentials) > 0
	for _, value := range c.Headers {
		if strings.Contains(value, "${keyring:") {
			managed = true
		}
	}
	if managed || len(c.Headers) > 0 {
		if c.Type == "openapi" && c.URL == "" && c.Spec != "" {
			return nil
		}
		if err := validateURL(c.URL); err != nil {
			return bad("HTTP headers require an explicit provider URL")
		}
	}
	return nil
}

func OAuthManager(name string, p ProviderConfig, store credentials.Store) (*oauthclient.Manager, error) {
	if p.Type == "openapi" {
		scheme, cfg := openAPIOAuthBinding(p)
		if cfg == nil || p.CatalogSource != "" {
			return nil, NewFault("CONFIG_ERROR", "provider has no OAuth binding", "Add an OAuth binding to this provider's trusted local configuration.", nil)
		}
		profile := p.OAuthProfile
		if profile == "" {
			profile = name
		}
		m, err := oauthclient.NewOpenAPI(p.URL, profile+"#"+scheme, *cfg, store)
		return m, CredentialFault(err)
	}
	if p.OAuth == nil {
		return nil, NewFault("CONFIG_ERROR", "provider has no OAuth configuration", "Add an oauth object to the remote MCP provider before running auth login.", nil)
	}
	if err := validateAuthBindings(p, nil); err != nil {
		return nil, err
	}
	profile := p.OAuthProfile
	if profile == "" {
		profile = name
	}
	m, err := oauthclient.New(p.URL, profile, *p.OAuth, store)
	return m, CredentialFault(err)
}
func httpToken(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}
func resolveCredential(ctx context.Context, c ProviderConfig, name string) (string, error) {
	if c.resolver == nil {
		return "", NewFault("CONFIG_ERROR", "credential resolver is unavailable", "Invoke this provider through the configured runtime.", nil)
	}
	value, err := c.resolver.Resolve(ctx, name)
	return value, CredentialFault(err)
}
