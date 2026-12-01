package oauthclient

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

type Discovery struct {
	Resource                  string   `json:"resource"`
	Issuer                    string   `json:"issuer"`
	AuthorizationEndpoint     string   `json:"authorizationEndpoint"`
	TokenEndpoint             string   `json:"tokenEndpoint"`
	RegistrationEndpoint      string   `json:"registrationEndpoint,omitempty"`
	ClientIDMetadataSupported bool     `json:"clientIdMetadataSupported"`
	Scopes                    []string `json:"scopesSupported,omitempty"`
	metadata                  *oauthex.AuthServerMeta
}

// Discover does unauthenticated GETs only. DCR, browser consent and token
// exchange are exclusively part of explicit Login.
func (m *Manager) Discover(ctx context.Context) (*Discovery, error) {
	h := newHTTPClient(localResource(m.resource))
	defer h.CloseIdleConnections()
	return m.discover(ctx, h)
}
func (m *Manager) discover(ctx context.Context, h *http.Client) (*Discovery, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", m.resource, nil)
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, e := h.Do(req)
	if e != nil {
		return nil, failed(ctx.Err(), "could not probe MCP OAuth challenge")
	}
	_ = resp.Body.Close()
	challenges, e := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if e != nil {
		return nil, failed(nil, "invalid MCP OAuth challenge")
	}
	type candidate struct{ url, resource string }
	var candidates []candidate
	for _, c := range challenges {
		if strings.EqualFold(c.Scheme, "bearer") && c.Params["resource_metadata"] != "" {
			candidates = []candidate{{c.Params["resource_metadata"], m.resource}}
			break
		}
	}
	explicit := len(candidates) > 0
	if !explicit {
		u, _ := url.Parse(m.resource)
		mu := *u
		mu.Path = "/.well-known/oauth-protected-resource/" + strings.TrimLeft(u.Path, "/")
		candidates = append(candidates, candidate{mu.String(), m.resource})
		mu.Path = "/.well-known/oauth-protected-resource"
		u.Path = ""
		candidates = append(candidates, candidate{mu.String(), u.String()})
	}
	var prm *oauthex.ProtectedResourceMetadata
	for _, c := range candidates {
		if secureURL(c.url, localResource(m.resource)) != nil {
			return nil, failed(nil, "unsafe protected-resource metadata URL")
		}
		metaReq, _ := http.NewRequestWithContext(ctx, "GET", c.url, nil)
		metaResp, err := h.Do(metaReq)
		if err != nil {
			return nil, failed(ctx.Err(), "could not fetch protected-resource metadata")
		}
		if metaResp.StatusCode == 404 && !explicit {
			_ = metaResp.Body.Close()
			continue
		}
		body, err := io.ReadAll(metaResp.Body)
		_ = metaResp.Body.Close()
		media, _, _ := mime.ParseMediaType(metaResp.Header.Get("Content-Type"))
		if err != nil || metaResp.StatusCode != 200 || media != "application/json" {
			return nil, failed(ctx.Err(), "protected-resource metadata failed validation")
		}
		var data oauthex.ProtectedResourceMetadata
		if json.Unmarshal(body, &data) != nil || data.Resource != c.resource {
			return nil, failed(nil, "protected-resource metadata resource did not match")
		}
		prm = &data
		break
	}
	if prm == nil || len(prm.AuthorizationServers) == 0 {
		return nil, fault("OAUTH_UNSUPPORTED", "server did not publish usable MCP OAuth metadata", "Use auth discover to check a supported endpoint; API-key and personal-token services use named credentials instead.")
	}
	issuer := prm.AuthorizationServers[0]
	if m.cfg.Issuer != "" {
		issuer = ""
		for _, i := range prm.AuthorizationServers {
			if strings.TrimSuffix(i, "/") == strings.TrimSuffix(m.cfg.Issuer, "/") {
				issuer = i
				break
			}
		}
		if issuer == "" {
			return nil, failed(nil, "configured OAuth issuer is not advertised by this resource")
		}
	}
	if secureURL(issuer, localResource(m.resource)) != nil {
		return nil, failed(nil, "unsafe OAuth issuer")
	}
	asm, e := auth.GetAuthServerMetadata(ctx, issuer, h)
	if e != nil || asm == nil {
		return nil, failed(ctx.Err(), "authorization-server metadata or PKCE validation failed")
	}
	if !slices.Contains(asm.CodeChallengeMethodsSupported, "S256") {
		return nil, failed(nil, "authorization server must advertise PKCE S256")
	}
	for _, endpoint := range []string{asm.AuthorizationEndpoint, asm.TokenEndpoint} {
		if secureURL(endpoint, localResource(m.resource)) != nil {
			return nil, failed(nil, "unsafe OAuth endpoint")
		}
	}
	if asm.RegistrationEndpoint != "" && secureURL(asm.RegistrationEndpoint, localResource(m.resource)) != nil {
		return nil, failed(nil, "unsafe OAuth registration endpoint")
	}
	return &Discovery{Resource: prm.Resource, Issuer: asm.Issuer, AuthorizationEndpoint: asm.AuthorizationEndpoint, TokenEndpoint: asm.TokenEndpoint, RegistrationEndpoint: asm.RegistrationEndpoint, ClientIDMetadataSupported: asm.ClientIDMetadataDocumentSupported, Scopes: prm.ScopesSupported, metadata: asm}, nil
}
