package oauthclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

// The pinned MCP metadata type does not expose RFC8628's optional field.
// Capture that field from the same bounded, validated metadata response.
type metadataExtensions struct {
	next           http.RoundTripper
	issuer, device string
	metadata       *oauthex.AuthServerMeta
}

func (t *metadataExtensions) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, e := t.next.RoundTrip(r)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode != 200 {
		return resp, nil
	}
	b, e := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if e != nil {
		return nil, e
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	var v struct {
		Issuer string `json:"issuer"`
		Device string `json:"device_authorization_endpoint"`
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media == "application/json" && json.Unmarshal(b, &v) == nil && v.Issuer == t.issuer {
		t.device = v.Device
		var meta oauthex.AuthServerMeta
		if json.Unmarshal(b, &meta) == nil {
			t.metadata = &meta
		}
	}
	return resp, nil
}

func (m *Manager) configureClientSecret(c *oauth2.Config, d *Discovery) error {
	if m.cfg.ClientSecretCredential == "" {
		return nil
	}
	if d != nil && len(d.metadata.TokenEndpointAuthMethodsSupported) > 0 && !slices.Contains(d.metadata.TokenEndpointAuthMethodsSupported, m.cfg.TokenEndpointAuthMethod) {
		return fault("OAUTH_UNSUPPORTED", "configured client authentication is not advertised", "Check token_endpoint_auth_method against auth discover metadata.")
	}
	secret, e := m.store.Get(m.cfg.ClientSecretCredential)
	if e != nil {
		if errors.Is(e, keyring.ErrNotFound) {
			return fault("CREDENTIAL_NOT_FOUND", "OAuth client secret credential is missing", "Store the named client secret with auth set NAME before login or refresh.")
		}
		return storeError(e)
	}
	secret, e = credentials.Normalize(secret)
	if e != nil {
		return failed(nil, "invalid OAuth client secret credential")
	}
	c.ClientSecret = secret
	c.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if m.cfg.TokenEndpointAuthMethod == "client_secret_post" {
		c.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return nil
}
func (m *Manager) saveLogin(d *Discovery, c oauth2.Config, token *oauth2.Token) error {
	if e := validToken(token); e != nil {
		return e
	}
	// Pre-registered credentials are re-resolved on refresh/revocation; do not
	// duplicate them in the token session or persist stale rotated secrets.
	if m.cfg.ClientSecretCredential != "" {
		c.ClientSecret = ""
	}
	if e := m.clearDevice(); e != nil {
		return e
	}
	return m.save(&session{Version: 1, Resource: m.resource, Audience: d.Resource, Issuer: d.Issuer, OAuth: c, Token: *token})
}
func authFormRequest(ctx context.Context, h *http.Client, endpoint string, c oauth2.Config, v url.Values) (*http.Response, error) {
	if c.ClientSecret != "" && c.Endpoint.AuthStyle == oauth2.AuthStyleInParams {
		v.Set("client_secret", c.ClientSecret)
	}
	v.Set("client_id", c.ClientID)
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(v.Encode()))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.ClientSecret != "" && c.Endpoint.AuthStyle == oauth2.AuthStyleInHeader {
		v.Del("client_id")
		req.Body = io.NopCloser(strings.NewReader(v.Encode()))
		req.ContentLength = int64(len(v.Encode()))
		req.GetBody = nil
		req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.ClientSecret))
	}
	return h.Do(req)
}

// LoginDevice is explicit user consent, never a fallback during tool calls.
// Device flow requires a pre-registered client; it never performs registration.
func (m *Manager) LoginDevice(ctx context.Context, show func(verificationURL, userCode string) error) error {
	if m.openAPI {
		return fault("OAUTH_UNSUPPORTED", "OpenAPI device authorization is unavailable", "Run auth login PROVIDER --browser.")
	}
	if m.cfg.ClientID == "" || show == nil {
		return fault("CONFIG_ERROR", "device login requires a registered client and consent display", "Configure client_id and redirect_url, then run auth login PROVIDER --device.")
	}
	unlock, e := m.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	if e = m.checkStore(); e != nil {
		return e
	}
	h, networkErr := m.httpClient()
	if networkErr != nil {
		return networkErr
	}
	defer h.CloseIdleConnections()
	d, c, flow, e := m.startDevice(ctx, h)
	if e != nil {
		return e
	}
	if e = show(flow.URI, flow.UserCode); e != nil {
		return failed(ctx.Err(), "device consent display failed")
	}
	da := &oauth2.DeviceAuthResponse{DeviceCode: flow.Code, UserCode: flow.UserCode, VerificationURI: flow.URI, Expiry: flow.ExpiresAt, Interval: flow.Interval}
	token, e := c.DeviceAccessToken(context.WithValue(ctx, oauth2.HTTPClient, h), da, oauth2.SetAuthURLParam("resource", d.Resource))
	if e != nil {
		return failed(ctx.Err(), "device authorization was denied, expired or polling failed")
	}
	return m.saveLogin(d, c, token)
}

func (m *Manager) startDevice(ctx context.Context, h *http.Client) (*Discovery, oauth2.Config, *deviceFlow, error) {
	d, e := m.discover(ctx, h)
	c := oauth2.Config{}
	if e != nil {
		return nil, c, nil, e
	}
	if d.DeviceAuthorizationEndpoint == "" {
		return nil, c, nil, fault("OAUTH_UNSUPPORTED", "server does not advertise device authorization", "Use browser PKCE login or a provider supporting RFC8628.")
	}
	c = oauth2.Config{ClientID: m.cfg.ClientID, Scopes: slices.Clone(m.cfg.Scopes), Endpoint: oauth2.Endpoint{TokenURL: d.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams}}
	if slices.Contains(d.metadata.ScopesSupported, "offline_access") && !slices.Contains(c.Scopes, "offline_access") {
		c.Scopes = append(c.Scopes, "offline_access")
	}
	if e = m.configureClientSecret(&c, d); e != nil {
		return nil, c, nil, e
	}
	resp, e := authFormRequest(ctx, h, d.DeviceAuthorizationEndpoint, c, url.Values{"scope": {strings.Join(c.Scopes, " ")}, "resource": {d.Resource}})
	if e != nil {
		return nil, c, nil, failed(ctx.Err(), "device authorization request failed")
	}
	b, e := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if e != nil || resp.StatusCode != 200 || media != "application/json" {
		return nil, c, nil, failed(ctx.Err(), "device authorization failed")
	}
	var raw struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URI        string `json:"verification_uri"`
		Complete   string `json:"verification_uri_complete"`
		Expires    int64  `json:"expires_in"`
		Interval   int64  `json:"interval"`
	}
	if json.Unmarshal(b, &raw) != nil || raw.DeviceCode == "" || len(raw.DeviceCode) > 8192 || strings.ContainsFunc(raw.DeviceCode, unicode.IsControl) || raw.UserCode == "" || len(raw.UserCode) > 256 || strings.Contains(raw.UserCode, raw.DeviceCode) || strings.ContainsFunc(raw.UserCode, unicode.IsControl) || raw.Expires <= 0 || raw.Expires > 86400 || raw.Interval < 0 || raw.Interval > 3600 {
		return nil, c, nil, failed(nil, "invalid device authorization response")
	}
	if !safeDeviceURI(raw.URI, raw.DeviceCode) || m.browserDestination(ctx, raw.URI) != nil {
		return nil, c, nil, failed(ctx.Err(), "unsafe device verification destination")
	}
	complete := ""
	if raw.Complete != "" && sameDeviceOrigin(raw.URI, raw.Complete) && safeDeviceURI(raw.Complete, raw.DeviceCode) && m.browserDestination(ctx, raw.Complete) == nil {
		complete = raw.Complete
	}
	now := time.Now()
	interval := raw.Interval
	if interval == 0 {
		interval = 5
	}
	public := DeviceHandoff{URI: raw.URI, URIComplete: complete, UserCode: raw.UserCode, ExpiresAt: now.Add(time.Duration(raw.Expires) * time.Second)}
	return d, c, &deviceFlow{DeviceHandoff: public, Code: raw.DeviceCode, Resource: d.Resource, Issuer: d.Issuer, Interval: interval, Next: now.Add(time.Duration(interval) * time.Second)}, nil
}

// RevokeLogout revokes refresh and access tokens before deleting local state.
// Any remote failure retains the session so the user can retry or explicitly
// choose local-only logout; server revocation is never claimed on failure.
func (m *Manager) RevokeLogout(ctx context.Context) error {
	unlock, e := m.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	s, e := m.load()
	if e != nil {
		return e
	}
	h, networkErr := m.httpClient()
	if networkErr != nil {
		return networkErr
	}
	defer h.CloseIdleConnections()
	d, e := m.discover(ctx, h)
	if e != nil {
		return e
	}
	if d.Issuer != s.Issuer || d.Resource != s.Audience || d.RevocationEndpoint == "" {
		return fault("OAUTH_UNSUPPORTED", "matching issuer has no usable revocation endpoint", "Use ordinary auth logout for local deletion or revoke via the provider account page.")
	}
	if e = m.configureClientSecret(&s.OAuth, nil); e != nil {
		return e
	}
	method := "none"
	if s.OAuth.ClientSecret != "" {
		method = "client_secret_basic"
		if s.OAuth.Endpoint.AuthStyle == oauth2.AuthStyleInParams {
			method = "client_secret_post"
		}
	}
	if len(d.metadata.RevocationEndpointAuthMethodsSupported) > 0 && !slices.Contains(d.metadata.RevocationEndpointAuthMethodsSupported, method) {
		return fault("OAUTH_UNSUPPORTED", "revocation authentication method is unsupported", "Revoke through the provider account page or choose local logout.")
	}
	for _, token := range []struct{ value, hint string }{{s.Token.RefreshToken, "refresh_token"}, {s.Token.AccessToken, "access_token"}} {
		if token.value == "" {
			continue
		}
		resp, e := authFormRequest(ctx, h, d.RevocationEndpoint, s.OAuth, url.Values{"token": {token.value}, "token_type_hint": {token.hint}})
		if e != nil {
			return failed(ctx.Err(), "OAuth token revocation failed; local session retained")
		}
		_, e = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if e != nil || resp.StatusCode != 200 {
			return failed(ctx.Err(), "OAuth token revocation failed; local session retained")
		}
	}
	text, e := m.store.Get(m.key)
	if e != nil {
		return storeError(e)
	}
	if e = m.clearDevice(); e != nil {
		return e
	}
	return m.deleteStored(text)
}
