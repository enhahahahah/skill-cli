package capability

import (
	"net/url"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

func validOpenAPIServer(raw string) bool {
	if validateURL(raw) != nil {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func resolveOpenAPIServer(c ProviderConfig, servers openapi3.Servers) string {
	source := c.Spec
	if !isHTTP(source) {
		source = c.SpecBaseURL
	}
	for _, server := range servers {
		if server == nil || strings.TrimSpace(server.URL) == "" {
			continue
		}
		address := server.URL
		for key, variable := range server.Variables {
			if variable != nil {
				address = strings.ReplaceAll(address, "{"+key+"}", variable.Default)
			}
		}
		if strings.ContainsAny(address, "{}") {
			continue
		}
		u, err := url.Parse(address)
		if err != nil {
			continue
		}
		if !u.IsAbs() {
			if !isHTTP(source) {
				continue
			}
			base, err := url.Parse(source)
			if err != nil {
				continue
			}
			u = base.ResolveReference(u)
		}
		if validOpenAPIServer(u.String()) {
			return u.String()
		}
	}
	return ""
}

func openAPIServerOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	// Match the auth transport's scheme and host comparison, including port.
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func openAPIURLRequired() error {
	return NewFault("OPENAPI_URL_REQUIRED", "no usable OpenAPI server address", "Supply --url when importing, or set the provider URL.", nil)
}

func openAPIServerOriginMismatch() error {
	return NewFault("OPENAPI_SERVER_ORIGIN_MISMATCH", "OpenAPI server selects another origin", "Supply an explicit --url or install separate provider definitions for separate origins.", nil)
}

func openAPIOperationServer(c ProviderConfig, root string, item, operation openapi3.Servers) (string, error) {
	if c.URL != "" {
		return c.URL, nil
	}
	selected := operation
	if len(selected) == 0 {
		selected = item
	}
	if len(selected) == 0 && root != "" {
		return root, nil
	}
	if value := resolveOpenAPIServer(c, selected); value != "" {
		return value, nil
	}
	return "", openAPIURLRequired()
}
