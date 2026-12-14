package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type resourceBudgetKey struct{}

func validResourceURI(value string) bool {
	if len(value) == 0 || len(value) > 4096 || strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) >= 0 {
		return false
	}
	parsed, err := url.Parse(value)
	return err == nil && parsed.IsAbs() && parsed.User == nil
}

func validateResourceAllow(p ProviderConfig) error {
	if len(p.ResourceAllow) == 0 {
		return nil
	}
	if p.Type != "mcp" || p.CatalogSource != "" || len(p.ResourceAllow) > 128 {
		return InvalidArgument("allow_resources requires a trusted local MCP provider and at most 128 resource URIs")
	}
	seen := make(map[string]bool, len(p.ResourceAllow))
	for _, uri := range p.ResourceAllow {
		if !validResourceURI(uri) || seen[uri] {
			return InvalidArgument("allow_resources must contain distinct, absolute resource URIs")
		}
		seen[uri] = true
	}
	return nil
}

// MCPResource uses the configured MCP connection for one resource page or read.
// A resource URI is an identifier passed to that server.
func (r *Runtime) MCPResource(ctx context.Context, name, uri, cursor string) (any, error) {
	cfg, ok := r.config.Providers[name]
	if !ok || cfg.Type != "mcp" {
		return nil, InvalidArgument("select a configured MCP provider")
	}
	if err := validateResourceAllow(cfg); err != nil {
		return nil, err
	}
	if len(cfg.ResourceAllow) == 0 || uri != "" && !slices.Contains(cfg.ResourceAllow, uri) {
		return nil, NewFault("PERMISSION_DENIED", "resource access is not enabled for this selection", "Use an exact URI in allow_resources in a trusted local provider.", nil)
	}
	if len(cursor) > 4096 || strings.IndexFunc(cursor, unicode.IsControl) >= 0 || uri != "" && cursor != "" {
		return nil, InvalidArgument("invalid resource cursor")
	}
	ctx = context.WithValue(ctx, resourceBudgetKey{}, r.maxBytes)
	provider, err := r.provider(ctx, name)
	if err != nil {
		return nil, err
	}
	raw, release, err := providerLease(provider)
	if err != nil {
		return nil, err
	}
	defer release()
	p, ok := raw.(*mcpProvider)
	if !ok {
		return nil, InvalidArgument("provider has no MCP resource session")
	}
	initialized := p.session.InitializeResult()
	if initialized == nil || initialized.Capabilities == nil || initialized.Capabilities.Resources == nil {
		return nil, NewFault("MCP_RESOURCES_UNSUPPORTED", "server did not advertise MCP resources", "Use an MCP provider that supports the resource feature.", nil)
	}
	if uri != "" {
		out, err := p.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			return nil, err
		}
		for _, content := range out.Contents {
			if content == nil || content.URI != uri {
				return nil, NewFault("MCP_RESOURCE_UNEXPECTED", "resource response URI does not match the request", "Check the provider resource contract.", nil)
			}
		}
		return boundedMCPResource(out, r.maxBytes)
	}
	out, err := p.session.ListResources(ctx, &mcp.ListResourcesParams{Cursor: cursor})
	if err != nil {
		return nil, err
	}
	if _, err := boundedMCPResource(out, r.maxBytes); err != nil {
		return nil, err
	}
	out.Resources = slices.DeleteFunc(out.Resources, func(item *mcp.Resource) bool {
		return item == nil || !slices.Contains(cfg.ResourceAllow, item.URI)
	})
	if out.Resources == nil {
		out.Resources = []*mcp.Resource{}
	}
	return out, nil
}

func boundedMCPResource(value any, limit int64) (any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, NewFault("MCP_RESOURCE_INVALID", "resource response could not be encoded", "Check the provider resource contract.", err)
	}
	if int64(len(encoded)) > limit {
		return nil, NewFault("RESPONSE_TOO_LARGE", "resource response exceeds max-bytes", "Select a smaller resource or set an explicit byte limit.", nil)
	}
	return value, nil
}

func boundMCPResourceResponse(req *http.Request, resp *http.Response) (*http.Response, error) {
	limit, enabled := req.Context().Value(resourceBudgetKey{}).(int64)
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !enabled || media != "application/json" {
		return resp, nil
	}
	body, err := readBounded(resp.Body, limit)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return resp, nil
}
