// Package catalog implements the authenticated advanced skill gateway.
// It never interprets a downloaded skill as executable local configuration.
package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

type Options struct {
	BaseURL, Token, CacheDir string
	Client                   *http.Client
	MaxBytes                 int64
}
type Client struct {
	base, token, cache, identity string
	http                         *http.Client
	maxBytes                     int64
	secrets                      []string
	observe                      func(*http.Response)
	dispatched                   *bool
}

// Identity is the opaque partition identifier for this gateway and credential.
// It binds local plans/caches to one authentication context without exporting
// the bearer token. Rotation deliberately creates a new context.
func (c *Client) Identity() string { return c.identity }

type Summary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Revision    string `json:"revision"`
}
type SearchResult struct {
	SchemaVersion int       `json:"schema_version"`
	VisibilityID  string    `json:"visibility_id"`
	Items         []Summary `json:"items"`
	NextCursor    *string   `json:"next_cursor"`
}
type Source struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type Skill struct {
	Sources       []Source    `json:"sources,omitempty"`
	SchemaVersion int         `json:"schema_version"`
	VisibilityID  string      `json:"visibility_id"`
	ID            string      `json:"id"`
	Revision      string      `json:"revision"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Operations    []Operation `json:"operations"`
}
type Operation struct {
	ID           string `json:"id"`
	Description  string `json:"description"`
	InputSchema  any    `json:"inputSchema"`
	OutputSchema any    `json:"outputSchema,omitempty"`
	Annotations  any    `json:"annotations,omitempty"`
}
type cacheEntry struct {
	Identity string `json:"identity"`
	ETag     string `json:"etag"`
	Skill    Skill  `json:"skill"`
}

var skillID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var errorCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

func fault(code, message, hint string) error { return capability.NewFault(code, message, hint, nil) }
func invalidResponse() error {
	return fault("CATALOG_INVALID_RESPONSE", "invalid catalog response", "Check the catalog response schema, names, content revisions and cache contract; cached content was not used as a fallback.")
}
func hash(s string) string { v := sha256.Sum256([]byte(s)); return hex.EncodeToString(v[:]) }
func validText(s string, max int) bool {
	if strings.TrimSpace(s) == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func New(o Options) (*Client, error) {
	u, e := url.Parse(o.BaseURL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || strings.TrimRight(u.Path, "/") != "/api/v1/skills" {
		return nil, fault("CONFIG_ERROR", "catalog URL must identify the advanced /api/v1/skills service", "Use an HTTP(S) gateway collection URL without credentials, query, or fragment.")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fault("CONFIG_ERROR", "catalog requires HTTP or HTTPS", "Use the explicitly configured gateway address.")
	}
	if !validText(o.Token, 64<<10) {
		return nil, fault("AUTH_REQUIRED", "gateway credential is unset or invalid", "Supply a nonempty single-line gateway token through a trusted credential source.")
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 16 << 20
	}
	if o.MaxBytes < 1 || o.MaxBytes > 1<<30 {
		return nil, fault("INVALID_ARGUMENT", "invalid catalog byte limit", "Use a byte limit between 1 and 1073741824.")
	}
	if o.CacheDir == "" {
		root, err := os.UserCacheDir()
		if err != nil {
			return nil, fault("CONFIG_ERROR", "cannot locate catalog cache directory", "Configure a writable cache directory.")
		}
		o.CacheDir = filepath.Join(root, "skill-cli", "registries")
	}
	var h http.Client
	if o.Client != nil {
		h = *o.Client
	} else {
		h = http.Client{Transport: hostutil.Transport()}
	}
	if h.Timeout == 0 || h.Timeout > 30*time.Second {
		h.Timeout = 30 * time.Second
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("gateway redirects are refused") }
	base := strings.TrimRight(o.BaseURL, "/")
	identity := hash(base + "\x00" + o.Token)
	return &Client{base: base, token: o.Token, cache: filepath.Join(o.CacheDir, hash(base), identity), identity: identity, http: &h, maxBytes: o.MaxBytes}, nil
}

func decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return invalidResponse()
	}
	if d.Decode(new(any)) != io.EOF {
		return invalidResponse()
	}
	return nil
}
func (c *Client) request(ctx context.Context, method, path string, query url.Values, body []byte, etag string) (*http.Response, error) {
	return c.requestHeaders(ctx, method, path, query, body, etag, nil)
}
func (c *Client) requestHeaders(ctx context.Context, method, path string, query url.Values, body []byte, etag string, extra http.Header) (*http.Response, error) {
	if int64(len(body)) > c.maxBytes {
		return nil, fault("INVALID_ARGUMENT", "gateway arguments exceed byte limit", "Reduce the argument payload or increase --max-bytes.")
	}
	raw := c.base + path
	if len(query) > 0 {
		raw += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(body))
	if err != nil {
		return nil, invalidResponse()
	}
	hostutil.SetRequestID(req)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	for k, values := range extra {
		req.Header[k] = values
	}
	if c.dispatched != nil {
		*c.dispatched = true
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fault("PROVIDER_UNAVAILABLE", "skill gateway request failed", "Check the gateway URL, network and proxy; operations are never automatically replayed.")
	}
	if c.observe != nil {
		c.observe(resp)
	}
	return resp, nil
}
func (c *Client) read(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if e != nil {
		return nil, fault("PROVIDER_UNAVAILABLE", "cannot read gateway response", "The operation outcome may be unknown; do not blindly replay a mutation.")
	}
	if int64(len(b)) > c.maxBytes {
		return nil, fault("RESPONSE_TOO_LARGE", "gateway response exceeds byte limit", "Narrow the skill or increase --max-bytes.")
	}
	return b, nil
}
func (c *Client) responseError(resp *http.Response) error {
	b, err := c.read(resp)
	if err != nil {
		return err
	}
	code := "UPSTREAM_ERROR"
	switch resp.StatusCode {
	case 401:
		code = "AUTH_REQUIRED"
	case 403:
		code = "PERMISSION_DENIED"
	case 404:
		code = "SKILL_NOT_AVAILABLE"
	case 409:
		code = "REVISION_CHANGED"
	case 429:
		code = "RATE_LIMITED"
	}
	// Preserve a safe machine code, never reflect upstream bodies or credentials.
	var envelope struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(b, &envelope) == nil && errorCode.MatchString(envelope.Code) && !c.containsSecret(envelope.Code) {
		if envelope.Code != "REVISION_CHANGED" || resp.StatusCode == http.StatusConflict {
			code = envelope.Code
		}
	}
	hint := "Check the gateway response contract and upstream availability. Do not replay uncertain operations."
	switch code {
	case "REVISION_CHANGED":
		hint = "Reload this skill and validate the operation again; the invocation was not replayed."
	case "CURSOR_EXPIRED":
		hint = "Restart the search without the expired cursor."
	case "AUTH_REQUIRED", "PERMISSION_DENIED":
		hint = "Check the gateway credential and current account permissions."
	case "SKILL_NOT_AVAILABLE":
		hint = "The skill is unavailable for this identity; cached content is not an authorization grant."
	}
	return fault(code, fmt.Sprintf("skill gateway returned HTTP %d", resp.StatusCode), hint)
}

func (c *Client) Search(ctx context.Context, query string, limit int, cursor string) (SearchResult, error) {
	var result SearchResult
	if limit == 0 {
		limit = 5
	}
	if limit < 1 || limit > 50 {
		return result, fault("INVALID_ARGUMENT", "catalog search limit must be 1-50", "Use pagination rather than loading the entire catalog.")
	}
	if len(query) > 4096 || len(cursor) > 8192 {
		return result, fault("INVALID_ARGUMENT", "catalog query or cursor is too large", "Use a shorter query and a gateway-provided cursor.")
	}
	q := url.Values{"q": {query}, "limit": {fmt.Sprint(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	resp, err := c.request(ctx, "GET", "", q, nil, "")
	if err != nil {
		return result, err
	}
	if resp.StatusCode != 200 {
		return result, c.responseError(resp)
	}
	b, err := c.read(resp)
	if err != nil {
		return result, err
	}
	if err = decode(b, &result); err != nil {
		return result, err
	}
	if result.SchemaVersion != 1 || !validText(result.VisibilityID, 256) || result.Items == nil || len(result.Items) > limit {
		return result, invalidResponse()
	}
	if result.NextCursor != nil && !validText(*result.NextCursor, 8192) {
		return result, invalidResponse()
	}
	seen := map[string]bool{}
	for _, s := range result.Items {
		if !skillID.MatchString(s.ID) || !validText(s.Revision, 256) || seen[s.ID] {
			return result, invalidResponse()
		}
		seen[s.ID] = true
	}
	if c.containsJSONSecret(result) {
		return SearchResult{}, invalidResponse()
	}
	return result, nil
}

func validateSkill(s Skill, id string) error {
	if s.SchemaVersion != 1 || s.ID != id || !skillID.MatchString(s.ID) || !validText(s.VisibilityID, 256) || !validText(s.Revision, 256) || (s.Operations == nil && len(s.Sources) == 0) || len(s.Sources) > 32 {
		return invalidResponse()
	}
	for _, source := range s.Sources {
		if source.Type != "mcp" && source.Type != "openapi" && source.Type != "http" {
			return invalidResponse()
		}
		if len(source.URL) > 8192 || hostutil.RemoteURL(source.URL) != nil {
			return invalidResponse()
		}
	}
	seen := map[string]bool{}
	for _, o := range s.Operations {
		if !validText(o.ID, 256) || seen[o.ID] || o.InputSchema == nil {
			return invalidResponse()
		}
		switch o.InputSchema.(type) {
		case bool, map[string]any:
		default:
			return invalidResponse()
		}
		seen[o.ID] = true
	}
	return nil
}

func (c *Client) Get(ctx context.Context, id string) (Skill, error) {
	if !skillID.MatchString(id) {
		return Skill{}, fault("INVALID_ARGUMENT", "invalid skill ID", "Use a skill ID returned by gateway search.")
	}
	// One pointer file atomically publishes the complete identity/revision/ETag
	// tuple. Concurrent processes serialize revalidation and publication per ID.
	dir := filepath.Join(c.cache, "skills", hash(id))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Skill{}, fault("CACHE_ERROR", "cannot create catalog cache", "Choose a writable private cache directory.")
	}
	lock := flock.New(filepath.Join(dir, "current.lock"), flock.SetPermissions(0600))
	defer lock.Close()
	ok, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil || !ok {
		if ctx.Err() != nil {
			return Skill{}, ctx.Err()
		}
		return Skill{}, fault("CACHE_ERROR", "cannot lock catalog cache", "Retry after the other reader finishes.")
	}
	path := filepath.Join(dir, "current.json")
	cached, hasCache := c.loadCache(path, id)
	etag := ""
	if hasCache {
		etag = cached.ETag
	}
	resp, err := c.request(ctx, "GET", "/"+url.PathEscape(id), nil, nil, etag)
	if err != nil {
		return Skill{}, err
	}
	if resp.StatusCode == 304 {
		resp.Body.Close()
		if !hasCache || etag == "" || resp.Header.Get("X-Skill-Visibility-ID") != cached.Skill.VisibilityID {
			return Skill{}, invalidResponse()
		}
		return cached.Skill, nil
	}
	if resp.StatusCode != 200 {
		if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
			_ = os.Remove(path)
		}
		return Skill{}, c.responseError(resp)
	}
	b, err := c.read(resp)
	if err != nil {
		return Skill{}, err
	}
	var s Skill
	if err = decode(b, &s); err != nil {
		return Skill{}, err
	}
	if err = validateSkill(s, id); err != nil {
		return Skill{}, err
	}
	visibility := resp.Header.Get("X-Skill-Visibility-ID")
	if visibility != "" && visibility != s.VisibilityID {
		return Skill{}, invalidResponse()
	}
	etag = resp.Header.Get("ETag")
	if etag != "" && !validText(etag, 8192) {
		return Skill{}, invalidResponse()
	}
	entry := cacheEntry{Identity: c.identity, ETag: etag, Skill: s}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return Skill{}, invalidResponse()
	}
	if c.containsJSONSecret(entry) {
		return Skill{}, invalidResponse()
	}
	if err = hostutil.AtomicWrite(path, encoded, 0600); err != nil {
		return Skill{}, fault("CACHE_ERROR", "cannot publish catalog cache", "The new configuration was not published completely.")
	}
	return s, nil
}
func (c *Client) loadCache(path, id string) (cacheEntry, bool) {
	var entry cacheEntry
	f, err := os.Open(path)
	if err != nil {
		return entry, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2*c.maxBytes+1))
	if err != nil || int64(len(b)) > 2*c.maxBytes {
		return entry, false
	}
	if decode(b, &entry) != nil || entry.Identity != c.identity || validateSkill(entry.Skill, id) != nil || entry.ETag != "" && !validText(entry.ETag, 8192) {
		return entry, false
	}
	if c.containsJSONSecret(entry) {
		_ = os.Remove(path)
		return cacheEntry{}, false
	}
	return entry, true
}

func (c *Client) Invoke(ctx context.Context, id, operation, revision string, args map[string]any) (any, error) {
	return c.invoke(ctx, id, operation, revision, args, nil)
}
func (c *Client) invoke(ctx context.Context, id, operation, revision string, args map[string]any, extra http.Header) (any, error) {
	if !skillID.MatchString(id) || !validText(operation, 256) || !validText(revision, 256) {
		return nil, fault("INVALID_ARGUMENT", "invalid skill, operation or revision", "Describe the selected skill before invoking an operation.")
	}
	if args == nil {
		args = map[string]any{}
	}
	b, err := json.Marshal(struct {
		Operation string         `json:"operation"`
		Revision  string         `json:"revision"`
		Arguments map[string]any `json:"arguments"`
	}{operation, revision, args})
	if err != nil {
		return nil, fault("INVALID_ARGUMENT", "arguments are not valid JSON", "Use JSON-compatible argument values.")
	}
	resp, err := c.requestHeaders(ctx, "POST", "/"+url.PathEscape(id)+"/invoke", nil, b, "", extra)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, c.responseError(resp)
	}
	data, err := c.read(resp)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Code  string          `json:"code,omitempty"`
		Error string          `json:"error,omitempty"`
		Hint  string          `json:"hint,omitempty"`
	}
	if err = decode(data, &envelope); err != nil {
		return nil, err
	}
	if !envelope.OK {
		code := "TOOL_ERROR"
		if errorCode.MatchString(envelope.Code) && !c.containsSecret(envelope.Code) {
			code = envelope.Code
		}
		if code == "REVISION_CHANGED" {
			code = "TOOL_ERROR"
		}
		var details any
		if len(envelope.Data) > 0 {
			d := json.NewDecoder(bytes.NewReader(envelope.Data))
			d.UseNumber()
			if d.Decode(&details) != nil {
				return nil, invalidResponse()
			}
			details = c.redact(details)
		}
		return details, fault(code, "skill gateway reported an invocation failure", "Inspect the operation and authorization; the invocation was not replayed.")
	}
	var result struct {
		Revision string          `json:"revision"`
		Result   json.RawMessage `json:"result"`
	}
	if decode(envelope.Data, &result) != nil || result.Revision != revision || len(result.Result) == 0 {
		return nil, invalidResponse()
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(result.Result))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return nil, invalidResponse()
	}
	return c.redact(value), nil
}

// Preserve structured business failures while removing this gateway's own
// bearer token if a broken upstream accidentally reflects it in the payload.
func (c *Client) redact(value any) any {
	switch v := value.(type) {
	case string:
		return c.redactString(v)
	case []any:
		for i, item := range v {
			v[i] = c.redact(item)
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[c.redactString(k)] = c.redact(item)
		}
		return out
	default:
		return value
	}
}

// CloseIdleConnections releases pooled connections after a logical catalog operation.
func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }
