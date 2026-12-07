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
	TokenEndpointAuthMethods      []string `json:"tokenEndpointAuthMethodsSupported,omitempty"`
	RevocationEndpointAuthMethods []string `json:"revocationEndpointAuthMethodsSupported,omitempty"`
	DeviceAuthorizationEndpoint   string   `json:"deviceAuthorizationEndpoint,omitempty"`
	RevocationEndpoint            string   `json:"revocationEndpoint,omitempty"`
	Resource                      string   `json:"resource"`
	Issuer                        string   `json:"issuer"`
	AuthorizationEndpoint         string   `json:"authorizationEndpoint"`
	TokenEndpoint                 string   `json:"tokenEndpoint"`
	RegistrationEndpoint          string   `json:"registrationEndpoint,omitempty"`
	ClientIDMetadataSupported     bool     `json:"clientIdMetadataSupported"`
	Scopes                        []string `json:"scopesSupported,omitempty"`
	metadata                      *oauthex.AuthServerMeta
}

// Discover does unauthenticated GETs only. DCR, browser consent and token
// exchange are exclusively part of explicit Login.
func (m *Manager) Discover(ctx context.Context) (*Discovery, error) {
	h, networkErr := m.httpClient()
	if networkErr != nil {
		return nil, networkErr
	}
	defer h.CloseIdleConnections()
	return m.discover(ctx, h)
}
func (m *Manager) discover(ctx context.Context, h *http.Client) (*Discovery, error) {
	if m.openAPI {
		return m.discoverIssuer(ctx, h, m.cfg.Issuer, m.resource, nil)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", m.resource, nil)
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, e := h.Do(req)
	if e != nil {
		return nil, failed(ctx.Err(), "could not probe protected-resource OAuth challenge")
	}
	_ = resp.Body.Close()
	challenges, e := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if e != nil {
		return nil, failed(nil, "invalid protected-resource OAuth challenge")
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
		return nil, fault("OAUTH_UNSUPPORTED", "server did not publish usable OAuth protected-resource metadata", "Use auth discover to check a supported endpoint; API-key and personal-token services use named credentials instead.")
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
	return m.discoverIssuer(ctx, h, issuer, prm.Resource, prm.ScopesSupported)
}

func (m *Manager) discoverIssuer(ctx context.Context, h *http.Client, issuer, resource string, scopes []string) (*Discovery, error) {
	if secureURL(issuer, localResource(m.resource)) != nil {
		return nil, failed(nil, "unsafe OAuth issuer")
	}
	capture := &metadataExtensions{next: h.Transport, issuer: issuer}
	h.Transport = capture
	asm, e := auth.GetAuthServerMetadata(ctx, issuer, h)
	h.Transport = capture.next
	// The pinned SDK requires PKCE metadata even for RFC8628-only issuers.
	// Accept only an exact-issuer device document from that same bounded
	// response; every endpoint we use is validated below and on actual dial.
	if e != nil && !m.openAPI && capture.device != "" && capture.metadata != nil {
		asm = capture.metadata
		e = nil
	}
	if e != nil || asm == nil {
		return nil, failed(ctx.Err(), "authorization-server metadata or PKCE validation failed")
	}
	if (m.openAPI || capture.device == "") && !slices.Contains(asm.CodeChallengeMethodsSupported, "S256") {
		return nil, failed(nil, "authorization server must advertise PKCE S256 or device authorization")
	}
	endpoints := []string{asm.TokenEndpoint}
	if m.openAPI || asm.AuthorizationEndpoint != "" || capture.device == "" {
		endpoints = append(endpoints, asm.AuthorizationEndpoint)
	}
	for _, endpoint := range endpoints {
		if secureURL(endpoint, localResource(m.resource)) != nil {
			return nil, failed(nil, "unsafe OAuth endpoint")
		}
	}
	if asm.RegistrationEndpoint != "" && secureURL(asm.RegistrationEndpoint, localResource(m.resource)) != nil {
		return nil, failed(nil, "unsafe OAuth registration endpoint")
	}
	for _, endpoint := range []string{capture.device, asm.RevocationEndpoint} {
		if endpoint != "" && secureURL(endpoint, localResource(m.resource)) != nil {
			return nil, failed(nil, "unsafe optional OAuth endpoint")
		}
	}
	if m.cfg.Network != nil {
		for _, endpoint := range []string{asm.AuthorizationEndpoint, asm.TokenEndpoint, asm.RegistrationEndpoint, capture.device, asm.RevocationEndpoint} {
			if endpoint != "" && m.cfg.Network.checkEndpoint(endpoint, localResource(m.resource)) != nil {
				return nil, failed(nil, "OAuth metadata endpoint is outside local network policy")
			}
		}
	}
	if m.openAPI {
		capture.device = ""
		scopes = asm.ScopesSupported
	}
	return &Discovery{TokenEndpointAuthMethods: asm.TokenEndpointAuthMethodsSupported, RevocationEndpointAuthMethods: asm.RevocationEndpointAuthMethodsSupported, DeviceAuthorizationEndpoint: capture.device, RevocationEndpoint: asm.RevocationEndpoint, Resource: resource, Issuer: asm.Issuer, AuthorizationEndpoint: asm.AuthorizationEndpoint, TokenEndpoint: asm.TokenEndpoint, RegistrationEndpoint: asm.RegistrationEndpoint, ClientIDMetadataSupported: asm.ClientIDMetadataDocumentSupported, Scopes: scopes, metadata: asm}, nil
}
