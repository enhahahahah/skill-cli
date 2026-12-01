package capability

import (
	"context"
	"errors"
	"net"
	"net/url"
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
	if c.OAuth != nil {
		if c.Type != "mcp" || (c.Transport != "http" && c.Transport != "sse") {
			return bad("OAuth requires a remote HTTP/SSE MCP provider")
		}
		if c.BearerEnv != "" || c.BearerCredential != "" || len(c.HeadersEnv) > 0 || len(c.HeaderCredentials) > 0 || len(c.Env) > 0 || len(c.EnvCredentials) > 0 {
			return bad("OAuth cannot be combined with other provider credential bindings")
		}
		if err := oauthclient.Validate(c.URL, *c.OAuth); err != nil {
			return CredentialFault(err)
		}
	}
	if c.BearerEnv != "" && c.BearerCredential != "" {
		return bad("bearer_env and bearer_credential cannot be combined")
	}
	refs := []string{}
	if c.BearerCredential != "" {
		refs = append(refs, c.BearerCredential)
	}
	seen := map[string]bool{}
	if c.BearerEnv != "" || c.BearerCredential != "" {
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
		case "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "upgrade", "te", "trailer", "proxy-authorization":
			return bad("authentication cannot override routing or connection headers")
		}
		return nil
	}
	for name, variable := range c.HeadersEnv {
		if err := checkHeader(name); err != nil {
			return err
		}
		if !credentials.ValidEnv(variable) {
			return bad("invalid credential environment variable name")
		}
	}
	for name, ref := range c.HeaderCredentials {
		if err := checkHeader(name); err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	if c.BearerEnv != "" && !credentials.ValidEnv(c.BearerEnv) {
		return bad("invalid bearer environment variable name")
	}
	envSeen := map[string]bool{}
	for name := range c.Env {
		if !credentials.ValidEnv(name) {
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
	if len(c.EnvCredentials) > 0 && (c.Type != "mcp" || c.Transport != "stdio") {
		return bad("env_credentials requires an MCP stdio provider")
	}
	if c.Type == "mcp" && c.Transport == "stdio" && (c.BearerCredential != "" || len(c.HeaderCredentials) > 0) {
		return bad("MCP stdio credentials must be bound through env_credentials")
	}
	for _, ref := range refs {
		if _, ok := defs[ref]; !ok {
			return bad("unknown credential reference")
		}
	}
	// Managed HTTP credentials require a pinned destination. A spec cannot choose
	// the recipient of a keyring or secret-manager token.
	if c.BearerCredential != "" || len(c.HeaderCredentials) > 0 {
		if err := validateURL(c.URL); err != nil {
			return bad("managed HTTP credentials require an explicit provider URL")
		}
		u, _ := url.Parse(c.URL)
		if u.Scheme != "https" && (u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback()) {
			return bad("managed HTTP credentials require HTTPS, except a loopback IP for local tests")
		}
	}
	return nil
}

func OAuthManager(name string, p ProviderConfig, store credentials.Store) (*oauthclient.Manager, error) {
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
