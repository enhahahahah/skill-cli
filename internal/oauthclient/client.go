package oauthclient

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/wolvever/skill-cli/internal/credentials"
	"golang.org/x/oauth2"
)

type AuthorizationResult struct{ Code, State, Iss string }
type FetchCode func(context.Context, string) (*AuthorizationResult, error)

func (m *Manager) Login(ctx context.Context, redirect string, fetch FetchCode) error {
	if fetch == nil || Validate(m.resource, Config{RedirectURL: redirect}) != nil || (m.cfg.RedirectURL != "" && !strings.Contains(m.cfg.RedirectURL, ":0/") && redirect != m.cfg.RedirectURL) {
		return fault("CONFIG_ERROR", "invalid OAuth callback configuration", "Use the configured loopback callback and a code receiver.")
	}
	// Fail before registration or browser consent if secure storage is locked.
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
	d, e := m.discover(ctx, h)
	if e != nil {
		return e
	}
	if d.AuthorizationEndpoint == "" || !slices.Contains(d.metadata.CodeChallengeMethodsSupported, "S256") {
		return failed(nil, "browser authorization requires an authorization endpoint and PKCE S256")
	}
	if m.browserDestination(ctx, d.AuthorizationEndpoint) != nil {
		return failed(ctx.Err(), "unsafe OAuth authorization destination")
	}
	c := oauth2.Config{RedirectURL: redirect, Scopes: slices.Clone(m.cfg.Scopes), Endpoint: oauth2.Endpoint{AuthURL: d.AuthorizationEndpoint, TokenURL: d.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams}}
	if slices.Contains(d.metadata.ScopesSupported, "offline_access") && !slices.Contains(c.Scopes, "offline_access") {
		c.Scopes = append(c.Scopes, "offline_access")
	}
	switch {
	case m.cfg.ClientID != "":
		c.ClientID = m.cfg.ClientID
	case m.cfg.ClientIDMetadataURL != "":
		if !d.ClientIDMetadataSupported {
			return fault("OAUTH_UNSUPPORTED", "server does not support client ID metadata documents", "Configure a pre-registered public client or use dynamic registration.")
		}
		c.ClientID = m.cfg.ClientIDMetadataURL
	default:
		if d.RegistrationEndpoint == "" {
			return fault("OAUTH_CLIENT_REQUIRED", "server requires a registered OAuth client", "Configure oauth.client_id and oauth.redirect_url, or a supported client_id_metadata_url.")
		}
		registered, err := oauthex.RegisterClient(ctx, d.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{ClientName: "skill-cli", RedirectURIs: []string{redirect}, TokenEndpointAuthMethod: "none", GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"}, Scope: strings.Join(c.Scopes, " "), ApplicationType: "native"}, h)
		if err != nil || registered == nil || registered.ClientID == "" {
			return failed(ctx.Err(), "OAuth dynamic client registration failed")
		}
		c.ClientID = registered.ClientID
		switch registered.TokenEndpointAuthMethod {
		case "none": // The requested public native client; ignore any unused secret.
		case "client_secret_post", "client_secret_basic", "":
			if registered.ClientSecret != "" {
				c.ClientSecret = registered.ClientSecret
				if registered.TokenEndpointAuthMethod != "client_secret_post" {
					c.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
				}
			} else if registered.TokenEndpointAuthMethod != "" {
				return failed(nil, "OAuth registration omitted required client credentials")
			}
		default:
			return fault("OAUTH_UNSUPPORTED", "unsupported OAuth client authentication method", "Use none, client_secret_basic or client_secret_post with the provider.")
		}
	}
	if e = m.configureClientSecret(&c, d); e != nil {
		return e
	}
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return failed(nil, "could not generate OAuth state")
	}
	state := hex.EncodeToString(nonce[:])
	verifier := oauth2.GenerateVerifier()
	authOptions := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	exchangeOptions := []oauth2.AuthCodeOption{oauth2.VerifierOption(verifier)}
	if !m.openAPI {
		resource := oauth2.SetAuthURLParam("resource", d.Resource)
		authOptions = append(authOptions, resource)
		exchangeOptions = append(exchangeOptions, resource)
	}
	code, e := fetch(ctx, c.AuthCodeURL(state, authOptions...))
	if e != nil {
		return failed(ctx.Err(), "OAuth consent was cancelled, denied or the callback failed")
	}
	if code == nil || code.Code == "" || subtle.ConstantTimeCompare([]byte(state), []byte(code.State)) != 1 {
		return failed(nil, "OAuth callback state did not match")
	}
	if (d.metadata.AuthorizationResponseIssParameterSupported && code.Iss == "") || (code.Iss != "" && strings.TrimSuffix(code.Iss, "/") != strings.TrimSuffix(d.Issuer, "/")) {
		return failed(nil, "OAuth callback issuer did not match")
	}
	clientCtx := context.WithValue(ctx, oauth2.HTTPClient, h)
	token, e := c.Exchange(clientCtx, code.Code, exchangeOptions...)
	if e != nil {
		return failed(ctx.Err(), "OAuth authorization-code exchange failed")
	}
	if e = validToken(token); e != nil {
		return e
	}
	return m.saveLogin(d, c, token)
}

// A small disposable keyring item verifies writability without altering the
// existing login. No token or registration is obtained until this succeeds.
func (m *Manager) checkStore() error {
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return failed(nil, "could not check OAuth storage")
	}
	name := m.key + ".check." + hex.EncodeToString(nonce[:])
	if e := m.store.Set(name, "skill-cli-oauth-storage-check"); e != nil {
		return storeError(e)
	}
	if e := m.store.Delete(name); e != nil {
		return storeError(e)
	}
	return nil
}
func validToken(t *oauth2.Token) error {
	if t == nil || !strings.EqualFold(t.Type(), "Bearer") {
		return failed(nil, "OAuth server did not return a bearer token")
	}
	if _, e := credentials.Normalize(t.AccessToken); e != nil {
		return failed(nil, "OAuth server returned an invalid access token")
	}
	if t.RefreshToken != "" {
		if _, e := credentials.Normalize(t.RefreshToken); e != nil {
			return failed(nil, "OAuth server returned an invalid refresh token")
		}
	}
	return nil
}
func (m *Manager) Token(ctx context.Context) (string, error) {
	unlock, e := m.lock(ctx)
	if e != nil {
		return "", e
	}
	defer unlock()
	s, e := m.load()
	if e != nil {
		return "", e
	}
	if e = validToken(&s.Token); e != nil {
		return "", e
	}
	if s.Token.Valid() {
		return s.Token.AccessToken, nil
	}
	if s.Token.RefreshToken == "" {
		return "", fault("AUTH_REQUIRED", "OAuth token expired and no refresh token is available", "Run skill-cli auth login PROVIDER again.")
	}
	h, networkErr := m.httpClient()
	if networkErr != nil {
		return "", networkErr
	}
	defer h.CloseIdleConnections()
	if m.cfg.ClientSecretCredential != "" {
		if e = m.configureClientSecret(&s.OAuth, nil); e != nil {
			return "", e
		}
	}
	// Add RFC 8707 resource binding on refresh as well as code exchange.
	if !m.openAPI {
		h.Transport = &refreshTransport{next: h.Transport, endpoint: s.OAuth.Endpoint.TokenURL, resource: s.Audience}
	}
	t, e := s.OAuth.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, h), &s.Token).Token()
	if e != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", classifyRefreshFailure(e)
	}
	if e = validToken(t); e != nil {
		return "", e
	}
	s.Token = *t
	if m.cfg.ClientSecretCredential != "" {
		s.OAuth.ClientSecret = ""
	}
	if e = m.save(s); e != nil {
		return "", e
	}
	return t.AccessToken, nil
}

func classifyRefreshFailure(err error) error {
	var response *oauth2.RetrieveError
	if errors.As(err, &response) {
		switch response.ErrorCode {
		case "invalid_grant":
			return fault("AUTH_REQUIRED", "OAuth grant expired or was revoked. The operation was not sent.", "Run skill-cli auth login PROVIDER on the trusted host.")
		case "invalid_client", "unauthorized_client", "invalid_scope", "unsupported_grant_type":
			return fault("OAUTH_FAILED", "The authorization server rejected the refresh configuration. The operation was not sent.", "Check the registered client, token endpoint authentication, and scopes.")
		case "server_error", "temporarily_unavailable", "slow_down":
			return refreshUnavailable()
		}
		if response.Response != nil && response.Response.StatusCode < 500 && response.Response.StatusCode != http.StatusTooManyRequests && response.Response.StatusCode != http.StatusRequestTimeout {
			return fault("OAUTH_FAILED", "The authorization server rejected token refresh. The operation was not sent.", "Check the authorization server and client configuration.")
		}
	}
	return refreshUnavailable()
}

func refreshUnavailable() error {
	return fault("OAUTH_UNAVAILABLE", "OAuth refresh is temporarily unavailable. The operation was not sent.", "Check the authorization server and retry after it recovers.")
}

type refreshTransport struct {
	next               http.RoundTripper
	endpoint, resource string
}

func (t *refreshTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == "POST" && r.URL.String() == t.endpoint && r.Body != nil {
		b, e := io.ReadAll(io.LimitReader(r.Body, maxSessionBytes+1))
		_ = r.Body.Close()
		if e != nil || len(b) > maxSessionBytes {
			return nil, errors.New("invalid OAuth refresh request")
		}
		form, e := url.ParseQuery(string(b))
		if e != nil {
			return nil, e
		}
		form.Set("resource", t.resource)
		body := form.Encode()
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.GetBody = nil
	}
	return t.next.RoundTrip(r)
}

type Status struct {
	State       string     `json:"state"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	Refreshable bool       `json:"refreshable"`
	Issuer      string     `json:"issuer,omitempty"`
}

func (m *Manager) Status(ctx context.Context) (Status, error) {
	unlock, e := m.lock(ctx)
	if e != nil {
		return Status{}, e
	}
	defer unlock()
	s, e := m.load()
	if e != nil {
		var f *credentials.Error
		if errors.As(e, &f) && f.Code == "AUTH_REQUIRED" {
			return Status{State: "logged_out"}, nil
		}
		return Status{}, e
	}
	state := "ready"
	if !s.Token.Valid() {
		state = "expired"
	}
	result := Status{State: state, Refreshable: s.Token.RefreshToken != "", Issuer: s.Issuer}
	if !s.Token.Expiry.IsZero() {
		expiry := s.Token.Expiry
		result.ExpiresAt = &expiry
	}
	return result, nil
}
func (m *Manager) Logout(ctx context.Context) error {
	unlock, e := m.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	if e = m.clearDevice(); e != nil {
		return e
	}
	text, e := m.store.Get(m.key)
	if e != nil {
		var f *credentials.Error
		e = storeError(e)
		if errors.As(e, &f) && f.Code == "AUTH_REQUIRED" {
			return nil
		}
		return e
	}
	return m.deleteStored(text)
}
