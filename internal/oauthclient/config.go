// Package oauthclient implements explicit, local OAuth login for HTTP protected resources.
// Invocation never opens a browser or replays an upstream operation.
package oauthclient

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/wolvever/skill-cli/internal/credentials"
)

type Config struct {
	Network                 *NetworkPolicy `json:"network,omitempty"`
	ClientSecretCredential  string         `json:"client_secret_credential,omitempty"`
	TokenEndpointAuthMethod string         `json:"token_endpoint_auth_method,omitempty"`
	ClientID                string         `json:"client_id,omitempty"`
	ClientIDMetadataURL     string         `json:"client_id_metadata_url,omitempty"`
	RedirectURL             string         `json:"redirect_url,omitempty"`
	Issuer                  string         `json:"issuer,omitempty"`
	Scopes                  []string       `json:"scopes,omitempty"`
}

func fault(code, message, hint string) error {
	return &credentials.Error{Code: code, Message: message, Hint: hint}
}
func failed(ctxErr error, message string) error {
	if ctxErr != nil {
		return ctxErr
	}
	return fault("OAUTH_FAILED", message, "Check auth discover PROVIDER and the provider's OAuth setup; upstream response bodies are omitted.")
}
func secureURL(raw string, local bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid OAuth URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	if local && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback() {
		return nil
	}
	return errors.New("OAuth requires HTTPS")
}
func localResource(resource string) bool {
	u, _ := url.Parse(resource)
	return u != nil && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}
func Validate(resource string, c Config) error {
	if err := c.Network.validate(resource); err != nil {
		return err
	}
	bad := func() error {
		return fault("CONFIG_ERROR", "invalid OAuth provider configuration", "Use remote HTTP/SSE MCP, HTTPS (loopback IP HTTP for tests), a loopback callback, and a public client or an explicit OS credential reference with basic/post authentication.")
	}
	if secureURL(resource, true) != nil {
		return bad()
	}
	u, _ := url.Parse(resource)
	if u.RawQuery != "" {
		return bad()
	}
	if c.ClientID != "" && c.ClientIDMetadataURL != "" {
		return bad()
	}
	if c.ClientSecretCredential != "" {
		if c.ClientID == "" || !credentials.ValidName(c.ClientSecretCredential) || (c.TokenEndpointAuthMethod != "client_secret_basic" && c.TokenEndpointAuthMethod != "client_secret_post") {
			return bad()
		}
	} else if c.TokenEndpointAuthMethod != "" && c.TokenEndpointAuthMethod != "none" {
		return bad()
	}
	if c.ClientIDMetadataURL != "" {
		if secureURL(c.ClientIDMetadataURL, false) != nil {
			return bad()
		}
		id, _ := url.Parse(c.ClientIDMetadataURL)
		if id.Path == "" || id.Path == "/" {
			return bad()
		}
	}
	if c.Issuer != "" && secureURL(c.Issuer, localResource(resource)) != nil {
		return bad()
	}
	if c.RedirectURL != "" {
		r, err := url.Parse(c.RedirectURL)
		if err != nil || r.Scheme != "http" || !net.ParseIP(r.Hostname()).IsLoopback() || r.Port() == "" || r.User != nil || r.RawQuery != "" || r.Fragment != "" || r.Path == "" {
			return bad()
		}
		if c.ClientID != "" && r.Port() == "0" {
			return bad()
		}
	} else if c.ClientID != "" {
		return bad()
	}
	for _, s := range c.Scopes {
		if s == "" {
			return bad()
		}
		for _, r := range s {
			if r < 0x21 || r > 0x7e || r == '"' || r == '\\' {
				return bad()
			}
		}
	}
	return nil
}

// ValidateOpenAPI requires a local pin to a specific issuer and client.
func ValidateOpenAPI(resource string, c Config) error {
	issuer, err := url.Parse(c.Issuer)
	if err != nil || c.Issuer == "" || issuer.RawQuery != "" || issuer.ForceQuery || c.ClientID == "" {
		return fault("CONFIG_ERROR", "OpenAPI OAuth requires a configured issuer and registered client", "Set oauth.issuer, oauth.client_id and the registered loopback oauth.redirect_url in trusted local configuration.")
	}
	return Validate(resource, c)
}

// Profile includes the config's absolute filename and provider name. Tokens
// cannot silently follow a changed endpoint, scope set or client registration.
func sessionKey(resource, profile string, c Config) string {
	b, _ := json.Marshal(struct {
		Resource, Profile string
		Config            Config
	}{strings.TrimSuffix(resource, "/"), profile, c})
	h := sha256.Sum256(b)
	return "oauth." + hex.EncodeToString(h[:])
}
