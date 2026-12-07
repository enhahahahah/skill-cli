package capability

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/wolvever/skill-cli/internal/jsonpointer"
)

// PaginationRule is an operator supplied mapping, never inferred from tool
// annotations or untrusted OpenAPI extensions. Parameter is the only query key
// a cursor or Link is allowed to change.
type PaginationRule struct {
	Mode          string `json:"mode"`
	ItemsPointer  string `json:"items_pointer"`
	CursorPointer string `json:"cursor_pointer,omitempty"`
	Parameter     string `json:"parameter"`
}
type PaginationLimits struct {
	MaxPages int `json:"max_pages,omitempty"`
	MaxItems int `json:"max_items,omitempty"`
}
type PageResult struct {
	Items     []any       `json:"items"`
	Pages     int         `json:"pages"`
	Bytes     int64       `json:"bytes"`
	Complete  bool        `json:"complete"`
	Reason    string      `json:"reason,omitempty"`
	PageError *HTTPResult `json:"page_error,omitempty"`
}

func forbiddenPageParameter(name string) bool {
	lower := strings.ToLower(name)
	return lower == "authorization" || lower == "access_token" || lower == "api_key" || lower == "apikey" || lower == "signature" || lower == "token" || lower == "client_secret" || lower == "awsaccesskeyid" || lower == "googleaccessid" || lower == "key-pair-id" || strings.HasPrefix(lower, "x-amz-") || strings.HasPrefix(lower, "x-goog-")
}
func validatePaginationRule(rule PaginationRule) error {
	if (rule.Mode != "cursor" && rule.Mode != "link") || jsonpointer.Validate(rule.ItemsPointer) != nil || rule.Parameter == "" || len(rule.Parameter) > 128 || forbiddenPageParameter(rule.Parameter) {
		return errors.New("invalid pagination mapping")
	}
	for _, r := range rule.Parameter {
		if r < 33 || r > 126 || strings.ContainsRune("&=+#?%", r) {
			return errors.New("invalid pagination parameter")
		}
	}
	if rule.Mode == "cursor" {
		if rule.CursorPointer == "" || jsonpointer.Validate(rule.CursorPointer) != nil {
			return errors.New("cursor mode requires a bounded cursor_pointer")
		}
	} else if rule.CursorPointer != "" {
		return errors.New("link mode cannot use cursor_pointer")
	}
	return nil
}
func validatePaginationConfig(c ProviderConfig) error {
	if len(c.Pagination) > 64 {
		return errors.New("at most64 pagination mappings per provider")
	}
	if len(c.Pagination) > 0 && c.Type != "http" && c.Type != "openapi" {
		return errors.New("pagination applies only to HTTP/OpenAPI providers")
	}
	for key, rule := range c.Pagination {
		if key == "" || len(key) > 512 || strings.TrimSpace(key) != key {
			return errors.New("invalid pagination operation key")
		}
		for _, r := range key {
			if r < 32 || r == 127 {
				return errors.New("invalid pagination operation key")
			}
		}
		if c.Type == "http" {
			if !strings.HasPrefix(key, "GET /") {
				return errors.New("HTTP pagination key must be GET /path")
			}
			u, e := url.Parse(strings.TrimPrefix(key, "GET "))
			if e != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || strings.HasPrefix(u.Path, "//") {
				return errors.New("invalid HTTP pagination path")
			}
		}
		if err := validatePaginationRule(rule); err != nil {
			return err
		}
	}
	return nil
}
func paginationLimits(l PaginationLimits) (PaginationLimits, error) {
	if l.MaxPages == 0 {
		l.MaxPages = 10
	}
	if l.MaxItems == 0 {
		l.MaxItems = 1000
	}
	if l.MaxPages < 1 || l.MaxPages > 100 || l.MaxItems < 1 || l.MaxItems > 100000 {
		return l, InvalidArgument("pagination limits: max-pages1..100 and max-items1..100000")
	}
	return l, nil
}
func paginationFault(code, message string) error {
	return NewFault(code, message, "Inspect partial data and completion state. No page was automatically retried; pagination is explicit GET-only.", nil)
}

// pageQuery replaces exactly one pagination key without reserializing other
// parameters. OpenAPI structural separators and escaped literal delimiters must
// retain their original wire representation on every page.
func pageQuery(raw, key, value string) (string, error) {
	parts := []string{}
	count := 0
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		name, _, _ := strings.Cut(pair, "=")
		decoded, err := url.QueryUnescape(name)
		if err != nil {
			return "", err
		}
		if decoded == key {
			count++
			continue
		}
		parts = append(parts, pair)
	}
	if count > 1 {
		return "", errors.New("pagination parameter must have a single value")
	}
	return strings.Join(append(parts, url.QueryEscape(key)+"="+url.QueryEscape(value)), "&"), nil
}

func cursorNext(body any, rule PaginationRule) (string, bool, error) {
	value, ok := jsonpointer.Lookup(body, rule.CursorPointer)
	if !ok {
		return "", false, paginationFault("PAGINATION_INVALID", "response cursor pointer is missing")
	}
	switch cursor := value.(type) {
	case nil:
		return "", true, nil
	case string:
		if cursor == "" {
			return "", true, nil
		}
		if len(cursor) > 8192 {
			return "", false, paginationFault("PAGINATION_INVALID", "cursor exceeds8192 bytes")
		}
		return cursor, false, nil
	case json.Number:
		if len(cursor.String()) > 128 {
			return "", false, paginationFault("PAGINATION_INVALID", "numeric cursor exceeds limit")
		}
		return cursor.String(), false, nil
	default:
		return "", false, paginationFault("PAGINATION_INVALID", "cursor must be a string, number, or explicit terminal null")
	}
}

// linkNext accepts only a constrained RFC8288 next relation. Query changes are
// limited to one declared parameter, and every next URL retains exact original
// origin/path. Signed URL credentials and arbitrary endpoint switches are never
// forwarded through provider authentication.
func linkNext(headers http.Header, initial, current *url.URL, rule PaginationRule) (string, bool, error) {
	invalid := func() (string, bool, error) {
		return "", false, paginationFault("PAGINATION_INVALID", "unsafe or ambiguous pagination Link")
	}
	var next string
	found := false
	for _, header := range headers.Values("Link") {
		// Split outside URI brackets/quoted parameter strings.
		parts := []string{}
		start := 0
		angle, quoted, escaped := false, false, false
		for i, r := range header {
			if escaped {
				escaped = false
				continue
			}
			if quoted && r == '\\' {
				escaped = true
				continue
			}
			if !angle && r == '"' {
				quoted = !quoted
				continue
			}
			if !quoted {
				switch r {
				case '<':
					if angle {
						return invalid()
					}
					angle = true
				case '>':
					if !angle {
						return invalid()
					}
					angle = false
				case ',':
					if !angle {
						parts = append(parts, header[start:i])
						start = i + 1
					}
				}
			}
		}
		if angle || quoted {
			return invalid()
		}
		parts = append(parts, header[start:])
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if part[0] != '<' {
				return invalid()
			}
			end := strings.IndexByte(part, '>')
			if end < 1 {
				return invalid()
			}
			target := part[1:end]
			isNext := false
			seenRel := false
			for _, param := range strings.Split(part[end+1:], ";") {
				param = strings.TrimSpace(param)
				if param == "" {
					continue
				}
				key, value, ok := strings.Cut(param, "=")
				if !ok {
					return invalid()
				}
				if strings.EqualFold(strings.TrimSpace(key), "rel") {
					if seenRel {
						return invalid()
					}
					seenRel = true
					value = strings.TrimSpace(value)
					if strings.HasPrefix(value, "\"") {
						unquoted, e := strconv.Unquote(value)
						if e != nil {
							return invalid()
						}
						value = unquoted
					}
					for _, rel := range strings.Fields(value) {
						if strings.EqualFold(rel, "next") {
							isNext = true
						}
					}
				}
			}
			if !isNext {
				continue
			}
			if found {
				return invalid()
			}
			found = true
			if strings.Contains(target, "#") {
				return invalid()
			}
			u, err := url.Parse(target)
			if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" {
				return invalid()
			}
			u = current.ResolveReference(u)
			if !strings.EqualFold(u.Scheme, initial.Scheme) || !strings.EqualFold(u.Host, initial.Host) || u.EscapedPath() != initial.EscapedPath() {
				return invalid()
			}
			values, e := url.ParseQuery(u.RawQuery)
			if e != nil {
				return invalid()
			}
			before, e := url.ParseQuery(initial.RawQuery)
			if e != nil {
				return invalid()
			}
			candidate, ok := values[rule.Parameter]
			if !ok || len(candidate) != 1 || candidate[0] == "" || len(candidate[0]) > 8192 {
				return invalid()
			}
			next = candidate[0]
			delete(values, rule.Parameter)
			delete(before, rule.Parameter)
			if !reflect.DeepEqual(values, before) {
				return invalid()
			}
		}
	}
	return next, !found, nil
}

func paginateHTTPRequest(req *http.Request, c ProviderConfig, rule PaginationRule, limits PaginationLimits, maxBytes int64, validateNext func(string) error) (PageResult, error) {
	out := PageResult{Items: []any{}}
	finish := func(err error) (PageResult, error) {
		if err != nil {
			out.Reason, _ = ErrorDetails(err)
		}
		return out, err
	}
	if req.Method != "GET" || req.Body != nil || req.ContentLength > 0 {
		return finish(InvalidArgument("pagination requires GET without a body"))
	}
	var err error
	limits, err = paginationLimits(limits)
	if err != nil {
		return finish(err)
	}
	if err = validatePaginationRule(rule); err != nil {
		return finish(NewFault("CONFIG_ERROR", err.Error(), "Configure explicit pagination mapping.", nil))
	}
	if maxBytes < 1 {
		return finish(InvalidArgument("pagination byte budget must be positive"))
	}
	initial := *req.URL
	initialQuery, err := url.ParseQuery(initial.RawQuery)
	if err != nil || len(initialQuery[rule.Parameter]) > 1 {
		return finish(InvalidArgument("pagination parameter must have one value"))
	}
	for key := range initialQuery {
		if forbiddenPageParameter(key) {
			return finish(InvalidArgument("pagination does not support credential or signed-URL query parameters; use configured header credentials"))
		}
	}
	client, err := httpClientWithPolicy(c, maxBytes, true)
	if err != nil {
		return finish(err)
	}
	defer client.CloseIdleConnections()
	seen := map[string]bool{}
	if values := initialQuery[rule.Parameter]; len(values) == 1 {
		seen[values[0]] = true
	}
	for {
		remaining := maxBytes - out.Bytes
		if remaining <= 0 {
			return finish(paginationFault("PAGINATION_LIMIT", "cumulative response byte limit reached"))
		}
		resp, err := client.Do(req)
		if err != nil {
			if authErr := preflightAuthFailure(err); authErr != nil {
				return finish(authErr)
			}
			return finish(err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, remaining+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return finish(readErr)
		}
		if int64(len(body)) > remaining {
			out.Bytes = maxBytes
			return finish(paginationFault("PAGINATION_LIMIT", "cumulative response byte limit reached; final page omitted"))
		}
		out.Bytes += int64(len(body))
		page, err := decodeHTTPResult(resp.StatusCode, resp.Header.Get("Content-Type"), body)
		if err != nil {
			out.PageError = &page
			return finish(err)
		}
		items, ok := jsonpointer.Lookup(page.Body, rule.ItemsPointer)
		if !ok {
			return finish(paginationFault("PAGINATION_INVALID", "response items pointer is missing"))
		}
		array, ok := items.([]any)
		if !ok {
			return finish(paginationFault("PAGINATION_INVALID", "response items pointer must contain an array"))
		}
		out.Pages++
		if len(array) > limits.MaxItems-len(out.Items) {
			out.Items = append(out.Items, array[:limits.MaxItems-len(out.Items)]...)
			return finish(paginationFault("PAGINATION_LIMIT", "item limit reached; remainder of page omitted"))
		}
		out.Items = append(out.Items, array...)
		var next string
		var complete bool
		if rule.Mode == "cursor" {
			next, complete, err = cursorNext(page.Body, rule)
		} else {
			next, complete, err = linkNext(resp.Header, &initial, req.URL, rule)
		}
		if err != nil {
			return finish(err)
		}
		if complete {
			out.Complete = true
			return out, nil
		}
		if len(out.Items) >= limits.MaxItems || out.Pages >= limits.MaxPages {
			return finish(paginationFault("PAGINATION_LIMIT", "pagination item or page limit reached before completion"))
		}
		if seen[next] {
			return finish(paginationFault("PAGINATION_LOOP", "repeated pagination cursor"))
		}
		seen[next] = true
		if validateNext != nil {
			if err = validateNext(next); err != nil {
				return finish(paginationFault("PAGINATION_INVALID", "next page value does not satisfy the operation parameter schema"))
			}
		}
		raw, err := pageQuery(req.URL.RawQuery, rule.Parameter, next)
		if err != nil {
			return finish(paginationFault("PAGINATION_INVALID", "invalid pagination query"))
		}
		copy := req.Clone(req.Context())
		endpoint := *req.URL
		endpoint.RawQuery = raw
		copy.URL = &endpoint
		req = copy
	}
}

func (r *Runtime) invokePaginated(ctx context.Context, name string, p Provider, op string, args map[string]any, limits PaginationLimits) (any, error) {
	raw, release, err := providerLease(p)
	if err != nil {
		return nil, err
	}
	defer release()
	provider, ok := raw.(*openAPIProvider)
	if !ok {
		return nil, InvalidArgument("paginated call requires an OpenAPI GET operation")
	}
	return provider.invokePaginated(ctx, op, args, limits)
}

func (p *openAPIProvider) paginationSetup(ctx context.Context, id string, args map[string]any) (*http.Request, PaginationRule, func(string) error, error) {
	rule, ok := p.cfg.Pagination[id]
	if !ok {
		return nil, rule, nil, InvalidArgument("no pagination mapping for this operation")
	}
	if err := validatePaginationRule(rule); err != nil {
		return nil, rule, nil, NewFault("CONFIG_ERROR", err.Error(), "Configure explicit pagination mapping.", nil)
	}
	req, err := p.prepareRequest(ctx, id, args)
	if err != nil {
		return nil, rule, nil, err
	}
	if req.Method != "GET" || req.Body != nil {
		return nil, rule, nil, InvalidArgument("pagination requires an OpenAPI GET without a body")
	}
	operation := p.ops[id]
	for _, ref := range operation.params {
		param := ref.Value
		if param == nil || param.Name != rule.Parameter || param.In != "query" {
			continue
		}
		if param.Schema == nil || param.Schema.Value == nil || param.Schema.Value.Type == nil {
			return nil, rule, nil, InvalidArgument("pagination query parameter needs an explicit scalar schema")
		}
		schema := param.Schema.Value
		if len(schema.Type.Slice()) != 1 {
			return nil, rule, nil, InvalidArgument("pagination query parameter must have one scalar type")
		}
		kind := schema.Type.Slice()[0]
		if kind != "string" && kind != "integer" && kind != "number" {
			return nil, rule, nil, InvalidArgument("pagination query parameter must be string or number")
		}
		validate := func(value string) error {
			var typed any = value
			if kind != "string" {
				decoder := json.NewDecoder(strings.NewReader(value))
				decoder.UseNumber()
				if decoder.Decode(&typed) != nil || decoder.Decode(new(any)) != io.EOF {
					return errors.New("invalid number")
				}
			}
			return p.validateSchema(schema, typed)
		}
		return req, rule, validate, nil
	}
	return nil, rule, nil, InvalidArgument("pagination parameter must be declared by this operation as a query parameter")
}
func (p *openAPIProvider) invokePaginated(ctx context.Context, id string, args map[string]any, limits PaginationLimits) (any, error) {
	req, rule, validate, err := p.paginationSetup(ctx, id, args)
	if err != nil {
		return nil, err
	}
	return paginateHTTPRequest(req, p.cfg, rule, limits, p.limit, validate)
}

func rawPaginationRule(c ProviderConfig, path string) (PaginationRule, error) {
	u, err := url.Parse(path)
	if err != nil {
		return PaginationRule{}, InvalidArgument("invalid pagination path")
	}
	rule, ok := c.Pagination["GET "+u.EscapedPath()]
	if !ok {
		return rule, InvalidArgument("no explicit GET /path pagination mapping")
	}
	return rule, nil
}
