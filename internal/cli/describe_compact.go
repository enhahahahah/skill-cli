package cli

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/jsonpointer"
)

const compactFieldLimit = 24

type compactInput struct {
	Name           string   `json:"name"`
	In             string   `json:"in"`
	Required       bool     `json:"required"`
	Type           any      `json:"type,omitempty"`
	RequiredFields []string `json:"required_fields,omitempty"`
	Conditional    bool     `json:"conditional,omitempty"`
}

type compactSecurity struct {
	Alternatives  int        `json:"alternative_count"`
	SchemeGroups  [][]string `json:"scheme_groups,omitempty"`
	Anonymous     bool       `json:"allows_anonymous"`
	Managed       bool       `json:"managed"`
	ScopesOmitted bool       `json:"scopes_omitted,omitempty"`
	GroupsOmitted bool       `json:"groups_omitted,omitempty"`
}

type compactDescriptionResult struct {
	ID                 string           `json:"id"`
	Protocol           string           `json:"protocol"`
	Description        string           `json:"description,omitempty"`
	Method             string           `json:"method,omitempty"`
	Path               string           `json:"path,omitempty"`
	UnavailableCode    string           `json:"unavailable_code,omitempty"`
	Inputs             []compactInput   `json:"inputs"`
	Security           *compactSecurity `json:"security,omitempty"`
	Conditional        bool             `json:"conditional,omitempty"`
	FullSchemaRequired bool             `json:"full_schema_required"`
}

func compactOperation(op capability.Capability) compactDescriptionResult {
	result := compactDescriptionResult{ID: op.ID, Protocol: op.Protocol, UnavailableCode: op.UnavailableCode, Inputs: []compactInput{}}
	result.Description = compactText(op.Description, 180)
	annotations, _ := op.Annotations.(map[string]any)
	if op.Protocol == "openapi" {
		result.Method, _ = annotations["method"].(string)
		if path, ok := annotations["path"].(string); ok {
			result.Path = compactText(path, 512)
		}
	}
	result.Security = summarizeSecurity(op.Security)
	raw, err := json.Marshal(op.InputSchema)
	var schema map[string]any
	if err != nil || json.Unmarshal(raw, &schema) != nil || schema == nil {
		result.FullSchemaRequired = true
		return result
	}
	var extra bool
	result.Conditional, extra = schemaDetails(schema)
	result.FullSchemaRequired = extra || len(op.RequestBodyOptions) != 0 || len(op.ResponseStreams) != 0
	properties, _ := schema["properties"].(map[string]any)
	required := requiredFields(schema)
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	for name := range required {
		if _, ok := properties[name]; !ok {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		if required[a] != required[b] {
			if required[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	nestedBudget := compactFieldLimit
	for _, name := range names {
		if len(result.Inputs) >= compactFieldLimit {
			result.FullSchemaRequired = true
			break
		}
		if !compactFieldName(name) {
			result.FullSchemaRequired = true
			continue
		}
		field := compactInput{Name: name, In: compactInputLocation(op.Protocol, name, result.Path, annotations), Required: required[name]}
		property, _ := properties[name].(map[string]any)
		field.Conditional, extra = schemaDetails(property)
		resolved := property
		if ref, ok := property["$ref"].(string); ok && strings.HasPrefix(ref, "#/") {
			value, _ := jsonpointer.Lookup(schema, ref[1:])
			if target, ok := value.(map[string]any); ok {
				resolved = target
				refConditional, _ := schemaDetails(target)
				field.Conditional = field.Conditional || refConditional
			}
		}
		nestedRequired := requiredFields(resolved)
		if resolved == nil || extra || len(nestedRequired) != 0 || resolved["properties"] != nil {
			result.FullSchemaRequired = true
		}
		field.Type = compactSchemaType(resolved["type"])
		for name := range nestedRequired {
			if compactFieldName(name) {
				field.RequiredFields = append(field.RequiredFields, name)
			}
		}
		sort.Strings(field.RequiredFields)
		if len(field.RequiredFields) > nestedBudget {
			field.RequiredFields = field.RequiredFields[:nestedBudget]
		}
		nestedBudget -= len(field.RequiredFields)
		result.Inputs = append(result.Inputs, field)
	}
	return result
}

func compactText(s string, limit int) string {
	n := 0
	for i := range s {
		if n == limit {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

func compactFieldName(name string) bool { return name != "" && len(name) <= 128 }

func compactInputLocation(protocol, name, path string, annotations map[string]any) string {
	if protocol != "openapi" {
		return "argument"
	}
	var in string
	switch locations := annotations["parameterLocations"].(type) {
	case map[string]string:
		in = locations[name]
	case map[string]any:
		in, _ = locations[name].(string)
	}
	switch in {
	case "path", "query", "header", "cookie", "body":
		return in
	}
	if strings.Contains(path, "{"+name+"}") {
		return "path"
	}
	return "argument"
}

func requiredFields(schema map[string]any) map[string]bool {
	fields := map[string]bool{}
	values, _ := schema["required"].([]any)
	for _, v := range values {
		if s, ok := v.(string); ok {
			fields[s] = true
		}
	}
	return fields
}

func schemaDetails(schema map[string]any) (conditional, more bool) {
	for key := range schema {
		switch key {
		case "oneOf", "anyOf", "allOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas":
			conditional, more = true, true
		case "type", "properties", "required", "title", "description":
		case "additionalProperties":
			more = more || schema[key] != false
		default:
			more = true
		}
	}
	return conditional, more
}

func compactSchemaType(value any) any {
	valid := func(s string) bool {
		return slices.Contains([]string{"string", "object", "array", "integer", "number", "boolean", "null"}, s)
	}
	switch v := value.(type) {
	case string:
		if valid(v) {
			return v
		}
	case []any:
		types := []string{}
		for _, item := range v {
			s, ok := item.(string)
			if ok && valid(s) && !slices.Contains(types, s) {
				types = append(types, s)
			}
		}
		if len(types) > 0 {
			return types
		}
	}
	return nil
}

func summarizeSecurity(security *capability.OpenAPISecurity) *compactSecurity {
	if security == nil {
		return nil
	}
	result := &compactSecurity{Alternatives: len(security.Requirements), Managed: security.Managed, Anonymous: len(security.Requirements) == 0}
	for _, requirement := range security.Requirements {
		if len(requirement) == 0 {
			result.Anonymous = true
			continue
		}
		if len(requirement) > 8 {
			result.GroupsOmitted = true
			continue
		}
		names := make([]string, 0, len(requirement))
		for name, scopes := range requirement {
			result.ScopesOmitted = result.ScopesOmitted || len(scopes) != 0
			if compactFieldName(name) {
				names = append(names, name)
			}
		}
		if len(names) != len(requirement) {
			result.GroupsOmitted = true
			continue
		}
		sort.Strings(names)
		if slices.ContainsFunc(result.SchemeGroups, func(group []string) bool { return slices.Equal(group, names) }) {
			continue
		}
		if len(result.SchemeGroups) >= 8 {
			result.GroupsOmitted = true
			continue
		}
		result.SchemeGroups = append(result.SchemeGroups, names)
	}
	return result
}
