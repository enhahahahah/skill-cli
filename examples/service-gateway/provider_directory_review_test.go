package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewDirectoryRawYAMLCommentCannotPublishBackendSecret(t *testing.T) {
	file := filepath.Join(t.TempDir(), "api.yaml")
	os.WriteFile(file, []byte(directoryYAML+"\n# "+backToken+"\n"), 0600)
	cfg := config{PublicURL: "https://directory.example.com", SkillConfigs: []skillConfigRegistration{{Name: "report", Revision: 3, Providers: map[string]skillProviderRegistration{"github": {providerDefinition: providerDefinition{Type: "openapi"}, OpenAPIFile: file}}}}}
	if _, e := newGateway(cfg, frontToken, backToken); e == nil {
		t.Fatal("known backend secret in raw YAML comment was published")
	}
}

func TestReviewDirectoryConditionalSpecAndConfigStayAuthenticated(t *testing.T) {
	g, _, calls, _ := directoryFixture(t, directoryYAML)
	for _, path := range []string{"/api/v1/skill-configs/github", "/api/v1/skill-configs/github/providers/github/openapi"} {
		first := directoryRequest(g, path, "Bearer "+frontToken, "")
		if first.Code != 200 || first.Header().Get("ETag") == "" {
			t.Fatal(first.Code, first.Body.String())
		}
		cached := directoryRequest(g, path, "Bearer "+frontToken, first.Header().Get("ETag"))
		if cached.Code != 304 {
			t.Fatal("authorized unchanged resource not304", cached.Code)
		}
		denied := directoryRequest(g, path, "Bearer wrong", first.Header().Get("ETag"))
		if denied.Code != 401 || denied.Header().Get("ETag") != "" || strings.Contains(denied.Body.String(), "openapi:") {
			t.Fatal("conditional GET bypassed auth", denied.Code, denied.Body.String())
		}
	}
	if calls.Load() != 0 {
		t.Fatal("metadata contacted runtime", calls.Load())
	}
}

func TestReviewProducerMetadataMatchesNativeDescriptionBounds(t *testing.T) {
	for _, description := range []string{strings.Repeat("x", 8193), "report\x00description"} {
		cfg := config{PublicURL: "https://directory.example.com", SkillConfigs: []skillConfigRegistration{{Name: "report", Revision: 1, Description: description, Providers: map[string]skillProviderRegistration{"api": {providerDefinition: providerDefinition{Type: "http", URL: "https://api.example.com"}}}}}}
		g, e := newGateway(cfg, frontToken, "")
		if e == nil {
			g.client.CloseIdleConnections()
			t.Fatal("producer accepted metadata rejected by native Config", len(description))
		}
	}
}
