package capability

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// Each component is escaped before structural separators are added. Escaping the
// joined string would make a literal comma indistinguishable from an array comma.
func serializeParameter(p *openapi3.Parameter, value any) (string, error) {
	m, err := p.SerializationMethod()
	if err != nil {
		return "", err
	}
	if p.AllowReserved || p.Content != nil {
		return "", fmt.Errorf("parameter %s: allowReserved/content serialization is unsupported", p.Name)
	}
	if (p.In == "path" || p.In == "header") && m.Style != "simple" {
		return "", fmt.Errorf("parameter %s: only simple style is supported in %s", p.Name, p.In)
	}
	delimited := p.In == "query" && (m.Style == "spaceDelimited" || m.Style == "pipeDelimited")
	if p.In == "query" && m.Style != "form" && m.Style != "deepObject" && !delimited {
		return "", fmt.Errorf("parameter %s: unsupported query style %s", p.Name, m.Style)
	}
	if delimited && m.Explode {
		return "", fmt.Errorf("parameter %s: delimited arrays require explode=false", p.Name)
	}
	if p.In != "query" && p.In != "path" && p.In != "header" {
		return "", fmt.Errorf("parameter location %s is unsupported; configure credential cookies through provider headers", p.In)
	}
	escape := url.PathEscape
	if p.In == "query" {
		escape = url.QueryEscape
	}
	if p.In == "header" {
		escape = func(s string) string { return s }
	}
	component := func(v any) (string, error) {
		s, e := scalar(v)
		if e != nil {
			return "", fmt.Errorf("parameter %s: nested arrays/objects are unsupported", p.Name)
		}
		// Header components have no standardized percent-decoding step.
		if p.In == "header" && strings.ContainsAny(s, ",=\r\n") {
			return "", fmt.Errorf("parameter %s: ambiguous header delimiter", p.Name)
		}
		return escape(s), nil
	}
	name := url.QueryEscape(p.Name)
	pair := func(v string) string {
		if p.In == "query" {
			return name + "=" + v
		}
		return v
	}
	switch v := value.(type) {
	case []any:
		if m.Style == "deepObject" {
			return "", fmt.Errorf("deepObject requires a flat object")
		}
		items := make([]string, 0, len(v))
		for _, item := range v {
			s, e := component(item)
			if e != nil {
				return "", e
			}
			items = append(items, s)
		}
		if delimited {
			separator := "%20"
			if m.Style == "pipeDelimited" {
				separator = "|"
			}
			return pair(strings.Join(items, separator)), nil
		}
		if p.In == "query" && m.Explode {
			for i := range items {
				items[i] = pair(items[i])
			}
			return strings.Join(items, "&"), nil
		}
		return pair(strings.Join(items, ",")), nil
	case map[string]any:
		if delimited {
			return "", fmt.Errorf("parameter %s: delimited style requires a scalar array", p.Name)
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		items := make([]string, 0, len(keys)*2)
		for _, k := range keys {
			s, e := component(v[k])
			if e != nil {
				return "", e
			}
			key, e := component(k)
			if e != nil {
				return "", e
			}
			if m.Style == "deepObject" {
				if !m.Explode {
					return "", fmt.Errorf("deepObject requires explode=true")
				}
				items = append(items, url.QueryEscape(p.Name+"["+k+"]")+"="+s)
			} else if m.Explode {
				items = append(items, key+"="+s)
			} else {
				items = append(items, key, s)
			}
		}
		if p.In == "query" && m.Explode {
			return strings.Join(items, "&"), nil
		}
		return pair(strings.Join(items, ",")), nil
	default:
		if delimited {
			return "", fmt.Errorf("parameter %s: delimited style requires a scalar array", p.Name)
		}
		if m.Style == "deepObject" {
			return "", fmt.Errorf("deepObject requires a flat object")
		}
		s, e := component(value)
		return pair(s), e
	}
}
