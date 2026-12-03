package catalog

import "testing"

func TestSourceOnlySkillsAndInvalidSources(t *testing.T) {
	makeSkill := func(source Source) Skill {
		return Skill{SchemaVersion: 1, VisibilityID: "scope", ID: "docs", Revision: "1", Sources: []Source{source}}
	}
	for _, kind := range []string{"mcp", "openapi", "http"} {
		if err := validateSkill(makeSkill(Source{Type: kind, URL: "https://api.example.com/spec.json"}), "docs"); err != nil {
			t.Fatal(kind, err)
		}
	}
	for _, source := range []Source{{Type: "stdio", URL: "https://api.example.com"}, {Type: "mcp", URL: "file:///secrets"}, {Type: "openapi", URL: "https://user:password@example.com/spec"}, {Type: "http", URL: "https://example.com/?token=secret"}, {Type: "mcp", URL: "https://example.com/mcp#part"}, {Type: "http", URL: "relative/path"}, {Type: "mcp", URL: "javascript:alert(1)"}} {
		if err := validateSkill(makeSkill(source), "docs"); err == nil {
			t.Fatal("invalid source accepted", source)
		}
	}
	if err := validateSkill(Skill{SchemaVersion: 1, VisibilityID: "scope", ID: "docs", Revision: "1"}, "docs"); err == nil {
		t.Fatal("missing operations and sources accepted")
	}
}
