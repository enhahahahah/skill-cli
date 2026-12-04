package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndependentSpecSharedBySkillConfigs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.yaml")
	if err := os.WriteFile(path, []byte(directoryYAML), 0600); err != nil {
		t.Fatal(err)
	}
	register := func(skillName, providerName string) skillConfigRegistration {
		return skillConfigRegistration{SchemaVersion: 1, Name: skillName, Revision: 3, Providers: map[string]skillProviderRegistration{
			providerName: {providerDefinition: providerDefinition{Type: "openapi"}, OpenAPIRef: "共享"},
		}}
	}
	cfg := config{
		PublicURL:    "https://directory.example.com",
		OpenAPISpecs: map[string]string{"共享": path},
		SkillConfigs: []skillConfigRegistration{register("钉钉待办清单", "钉钉"), register("another-skill", "tasks")},
	}
	g, err := newGateway(cfg, frontToken, "")
	if err != nil {
		t.Fatal(err)
	}
	defer g.client.CloseIdleConnections()
	auth := "Bearer " + frontToken
	specRoute := "/api/v1/providers/" + url.PathEscape("共享") + "/openapi"
	for _, item := range []struct{ name, route, provider string }{
		{"钉钉待办清单", "/api/v1/skills/" + url.PathEscape("钉钉待办清单") + "/skillconf", "钉钉"},
		{"another-skill", "/api/v1/skills/%61nother-skill/skillconf", "tasks"},
		{"another-skill", "/api/v1/skill-configs/another-skill", "tasks"},
	} {
		resp := directoryRequest(g, item.route, auth, "")
		var doc skillConfigDocument
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &doc) != nil ||
			doc.SchemaVersion != 1 || doc.Name != item.name || doc.Revision != 3 ||
			doc.Providers[item.provider].Spec != cfg.PublicURL+specRoute {
			t.Fatal(item.route, resp.Code, resp.Body.String())
		}
		if strings.Contains(resp.Body.String(), "openapi_ref") || strings.Contains(resp.Body.String(), "shared.yaml") {
			t.Fatal("response exposed private server configuration")
		}
	}
	resp := directoryRequest(g, specRoute, auth, "")
	if resp.Code != http.StatusOK || resp.Body.String() != directoryYAML || resp.Header().Get("Content-Type") != "application/yaml" {
		t.Fatal(resp.Code, resp.Header(), resp.Body.String())
	}
	tag := resp.Header().Get("ETag")
	cached := directoryRequest(g, specRoute, auth, `"something-else", W/`+tag)
	if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
		t.Fatal(cached.Code, cached.Body.String())
	}
	if denied := directoryRequest(g, specRoute, "", tag); denied.Code != http.StatusUnauthorized || denied.Header().Get("ETag") != "" {
		t.Fatal(denied.Code, denied.Header())
	}
	for _, route := range []string{
		"/api/v1/providers/missing/openapi",
		"/api/v1/providers/" + url.PathEscape(url.PathEscape("共享")) + "/openapi",
		"/api/v1/skills/missing/skillconf",
		"/api/v1/skills/another-skill",
	} {
		if rec := directoryRequest(g, route, auth, ""); rec.Code != http.StatusNotFound {
			t.Fatal(route, rec.Code)
		}
	}
}

func TestIndependentSpecCanUpdateWithoutChangingSkillConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.json")
	writeSpecFile := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeSpecFile(directoryJSON)
	cfg := config{
		PublicURL:    "https://directory.example.com",
		OpenAPISpecs: map[string]string{"github": path},
		SkillConfigs: []skillConfigRegistration{{Name: "report", Revision: 3, Providers: map[string]skillProviderRegistration{
			"git": {providerDefinition: providerDefinition{Type: "openapi"}, OpenAPIRef: "github"},
		}}},
	}
	load := func(cfg config) *gateway {
		t.Helper()
		g, err := newGateway(cfg, frontToken, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.client.CloseIdleConnections)
		return g
	}
	first := load(cfg)
	auth := "Bearer " + frontToken
	specRoute := "/api/v1/providers/github/openapi"
	cfgRoute := "/api/v1/skills/report/skillconf"
	specTag := directoryRequest(first, specRoute, auth, "").Header().Get("ETag")
	cfgTag := directoryRequest(first, cfgRoute, auth, "").Header().Get("ETag")
	writeSpecFile(strings.Replace(directoryJSON, "getUser", "getNewUser", 1))
	second := load(cfg)
	spec := directoryRequest(second, specRoute, auth, specTag)
	if spec.Code != http.StatusOK || specTag == spec.Header().Get("ETag") || !strings.Contains(spec.Body.String(), "getNewUser") {
		t.Fatal(spec.Code, spec.Header(), spec.Body.String())
	}
	if config := directoryRequest(second, cfgRoute, auth, cfgTag); config.Code != http.StatusNotModified {
		t.Fatal(config.Code, config.Body.String())
	}
	specOnly := cfg
	specOnly.SkillConfigs = nil
	if resp := directoryRequest(load(specOnly), specRoute, auth, ""); resp.Code != http.StatusOK {
		t.Fatal("spec must be usable independently of a skill config", resp.Code)
	}
	cfg.OpenAPISpecs = map[string]string{"another": path}
	if _, err := newGateway(cfg, frontToken, ""); err == nil {
		t.Fatal("gateway published a missing spec reference")
	}
}
