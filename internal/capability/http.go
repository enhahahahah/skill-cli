package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/oauthclient"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func isHTTP(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}
func validateURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || !(u.Scheme == "http" || u.Scheme == "https") || u.User != nil || u.Fragment != "" {
		return NewFault("CONFIG_ERROR", "expected an HTTP(S) URL without credentials or fragment", "Correct the configured provider URL.", err)
	}
	return nil
}

type authTransport struct {
	cfg  ProviderConfig
	next http.RoundTripper
}

// requestAuthError identifies credential preflight failures. No HTTP transport
// was called, so the result is known even for uploads and streaming requests.
type requestAuthError struct{ error }

func (e *requestAuthError) Unwrap() error { return e.error }

func preflightAuthFailure(err error) error {
	var auth *requestAuthError
	if errors.As(err, &auth) {
		return auth.error
	}
	return nil
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.cfg.CatalogSource != "" {
		if e := hostutil.CatalogDestination(req.URL.String(), t.cfg.CatalogSource); e != nil {
			return nil, e
		}
	}
	r := req.Clone(req.Context())
	r.Header = req.Header.Clone()
	if t.cfg.URL != "" {
		base, err := url.Parse(t.cfg.URL)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(base.Scheme, r.URL.Scheme) || !strings.EqualFold(base.Host, r.URL.Host) {
			return nil, errors.New("cross-origin credential forwarding refused")
		}
	}
	if err := t.authenticate(r); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &requestAuthError{err}
	}
	hostutil.SetRequestID(r)
	return t.next.RoundTrip(r)
}

func (t *authTransport) authenticate(r *http.Request) error {
	if t.cfg.OAuth != nil {
		if t.cfg.oauthManager == nil {
			return NewFault("CONFIG_ERROR", "OAuth session manager is unavailable", "Use the configured runtime on the trusted host.", nil)
		}
		token, err := t.cfg.oauthManager.Token(r.Context())
		if err != nil {
			return CredentialFault(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if err := applyOpenAPIAuth(r, t.cfg); err != nil {
		return err
	}
	if t.cfg.BearerCredential != "" {
		value, err := resolveCredential(r.Context(), t.cfg, t.cfg.BearerCredential)
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+value)
	}
	for name, template := range t.cfg.Headers {
		value, err := expandBinding(r.Context(), t.cfg, template, true)
		if err != nil {
			return err
		}
		r.Header.Set(name, value)
	}
	for name, ref := range t.cfg.HeaderCredentials {
		value, err := resolveCredential(r.Context(), t.cfg, ref)
		if err != nil {
			return err
		}
		r.Header.Set(name, value)
	}
	return nil
}
func httpClient(c ProviderConfig, limit int64) (*http.Client, error) {
	return httpClientWithPolicy(c, limit, false)
}
func httpClientWithPolicy(c ProviderConfig, _ int64, oneShot bool) (*http.Client, error) {
	raw := hostutil.Transport()
	if c.CatalogSource != "" {
		raw = hostutil.CatalogTransport(c.CatalogSource)
	}
	// Pagination uses a fresh HTTP/1 connection per page to prevent net/http's
	// transparent replay after a response is lost on a reused connection.
	if oneShot {
		raw.DisableKeepAlives = true
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		raw.Protocols = protocols
		raw.ForceAttemptHTTP2 = false
	}
	var transport http.RoundTripper = raw
	if c.OAuth != nil {
		// OAuth resources are MCP sessions; pagination only accepts HTTP/OpenAPI.
		// Refuse this combination rather than replacing its no-replay transport.
		if oneShot {
			return nil, InvalidArgument("OAuth resource pagination is unsupported")
		}
		if c.CatalogSource != "" && c.OAuth.Network != nil {
			return nil, InvalidArgument("catalog OAuth network policy is forbidden")
		}
		var err error
		transport, err = oauthclient.NewResourceTransport(c.URL, c.OAuth.Network)
		if err != nil {
			return nil, CredentialFault(err)
		}
	} else if oauth := OAuthConfig(c); oauth != nil && oauth.Network != nil {
		var err error
		transport, err = oauthclient.NewOpenAPIResourceTransport(c.URL, oauth.Network, oneShot)
		if err != nil {
			return nil, CredentialFault(err)
		}
	}
	return &http.Client{Transport: &authTransport{c, transport}, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("redirect refused; configure the final endpoint explicitly")
	}}, nil
}
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, NewFault("RESPONSE_TOO_LARGE", fmt.Sprintf("response exceeds %d bytes; increase --max-bytes", limit), "Request a smaller result or explicitly increase --max-bytes.", nil)
	}
	return b, nil
}

type HTTPResult struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Body        any    `json:"body"`
}

func rawRequest(ctx context.Context, c ProviderConfig, method, path string, body map[string]any, limit int64) (any, error) {
	return requestWithHeaders(ctx, c, method, path, body, nil, limit)
}
func requestWithHeaders(ctx context.Context, c ProviderConfig, method, path string, body map[string]any, headers map[string]string, limit int64) (any, error) {
	var raw json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, InvalidArgument("body is not valid JSON")
		}
		raw = b
	}
	return requestWithOptions(ctx, c, method, path, raw, headers, nil, limit)
}

// Request headers can supply API options, but credentials and connection framing
// remain controlled by operator configuration and net/http.
func validateRequestHeaders(headers map[string]string) error {
	for name, value := range headers {
		if name == "" {
			return InvalidArgument("header name cannot be empty")
		}
		for _, c := range name {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
				return InvalidArgument("invalid HTTP header name")
			}
		}
		for _, c := range value {
			if (c < 32 && c != '\t') || c == 127 {
				return InvalidArgument("HTTP header values cannot contain control characters")
			}
		}
		switch strings.ToLower(name) {
		case "authorization", "proxy-authorization", "cookie":
			return InvalidArgument("credential headers must use provider credential bindings")
		case "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "upgrade", "te", "trailer":
			return InvalidArgument("request cannot override HTTP routing or connection headers")
		}
	}
	return nil
}

func buildHTTPRequest(ctx context.Context, c ProviderConfig, method, path string, body json.RawMessage, headers map[string]string, query map[string][]string, limit int64) (*http.Request, error) {
	if err := validateRequestHeaders(headers); err != nil {
		return nil, err
	}
	if body != nil && !json.Valid(body) {
		return nil, InvalidArgument("body must be a single valid JSON value")
	}
	if int64(len(body)) > limit {
		return nil, InvalidArgument("body exceeds max-bytes")
	}
	if err := validateURL(c.URL); err != nil {
		return nil, err
	}
	u, err := url.Parse(path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, InvalidArgument("path must start with / and stay on the configured provider")
	}
	// Retain the base path. Reject traversal, including percent-encoded traversal.
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == ".." || segment == "." {
			return nil, InvalidArgument("path traversal is not allowed")
		}
	}
	base, _ := url.Parse(c.URL)
	if base.RawQuery != "" {
		return nil, NewFault("CONFIG_ERROR", "provider url must not contain a query", "Move query parameters to the request path or --query flags.", nil)
	}
	if len(query) > 0 {
		values, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return nil, InvalidArgument("path contains an invalid query")
		}
		for key, items := range query {
			for _, item := range items {
				values.Add(key, item)
			}
		}
		u.RawQuery = values.Encode()
		path = u.String()
	}
	endpoint := strings.TrimRight(c.URL, "/") + path
	method = strings.ToUpper(method)
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
	default:
		return nil, InvalidArgument("unsupported HTTP method")
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}
func requestWithOptions(ctx context.Context, c ProviderConfig, method, path string, body json.RawMessage, headers map[string]string, query map[string][]string, limit int64) (any, error) {
	req, err := buildHTTPRequest(ctx, c, method, path, body, headers, query, limit)
	if err != nil {
		return nil, err
	}
	return executeHTTPRequest(req, c, limit)
}

func executeHTTPRequest(req *http.Request, c ProviderConfig, limit int64) (any, error) {
	client, err := httpClient(c, limit)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		var auth *requestAuthError
		if errors.As(err, &auth) {
			return nil, auth
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, err := readBounded(resp.Body, limit)
	if err != nil {
		return nil, err
	}
	return decodeHTTPResult(resp.StatusCode, resp.Header.Get("Content-Type"), b)
}
func decodeHTTPResult(status int, contentType string, b []byte) (HTTPResult, error) {
	var value any
	if len(b) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(b))
		decoder.UseNumber()
		if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
			value = string(b)
		}
	}
	result := HTTPResult{Status: status, ContentType: contentType, Body: value}
	if status < 200 || status >= 300 {
		code, hint := "UPSTREAM_ERROR", "Inspect data.status and data.body before correcting or retrying the request."
		switch status {
		case 401:
			code, hint = "AUTH_FAILED", "Run auth status --check in the trusted host; check the provider credential and upstream token expiry."
		case 403:
			code, hint = "PERMISSION_DENIED", "Check the upstream credential scope and provider access policy."
		case 404:
			code, hint = "NOT_FOUND", "Verify the resource path or identifier against the provider schema."
		case 429:
			code, hint = "RATE_LIMITED", "Respect the provider's rate limit before making another request."
		}
		return result, NewFault(code, fmt.Sprintf("HTTP %d", status), hint, nil)
	}
	return result, nil
}

func (t *authTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
