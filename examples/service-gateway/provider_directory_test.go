package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const directoryJSON = `{"openapi":"3.0.3","info":{"title":"GitHub","version":"1"},"servers":[{"url":"https://api.github.com"}],"paths":{"/user":{"get":{"operationId":"getUser","responses":{"200":{"description":"OK"}}}}}}` + "\n"
const directoryYAML = "openapi: 3.1.0\ninfo:\n  title: GitHub\n  version: '1'\nservers:\n  - url: https://api.github.com\npaths:\n  /user:\n    get:\n      operationId: getUser\n      responses:\n        '200':\n          description: OK\n"

func directoryFixture(t *testing.T, body string) (*gateway, config, *atomic.Int32, string) {
	t.Helper()
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Error("metadata made an underlying request")
	}))
	t.Cleanup(backend.Close)
	path := filepath.Join(t.TempDir(), "github.spec")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config{PublicURL: "https://directory.example.com", BackendURL: backend.URL, SkillConfigs: []skillConfigRegistration{
		{Name: "notion", Revision: 3, Description: "Notion documents", Providers: map[string]skillProviderRegistration{"notion": {providerDefinition: providerDefinition{Type: "mcp", URL: backend.URL + "/mcp"}}}},
		{Name: "github", Revision: 2, Description: "GitHub user API", Providers: map[string]skillProviderRegistration{
			"github": {providerDefinition: providerDefinition{Type: "openapi", URL: "https://api.github.com"}, OpenAPIFile: path},
			"docs":   {providerDefinition: providerDefinition{Type: "mcp", URL: "https://mcp.deepwiki.com/mcp"}},
		}},
		{Name: "feishu", Revision: 1, Description: "Feishu API", Providers: map[string]skillProviderRegistration{"feishu": {providerDefinition: providerDefinition{Type: "http", URL: "https://open.feishu.cn/open-apis"}}}},
	}}
	g, err := newGateway(cfg, frontToken, "")
	if err != nil {
		t.Fatal("directory-only must work without a runtime or backend token", err)
	}
	t.Cleanup(func() { g.client.CloseIdleConnections() })
	return g, cfg, &calls, path
}
func directoryRequest(g *gateway, path, auth, etag string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "poison.invalid"
	req.Header.Set("Forwarded", "host=poison.invalid;proto=http")
	req.Header.Set("X-Forwarded-Host", "poison.invalid")
	req.Header.Set("Authorization", auth)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	rec := httptest.NewRecorder()
	g.handler().ServeHTTP(rec, req)
	return rec
}
func TestSkillConfigDirectoryTwoRoutesAndNoCollection(t *testing.T) {
	g, _, calls, _ := directoryFixture(t, directoryJSON)
	detail := directoryRequest(g, "/api/v1/skill-configs/github", "Bearer "+frontToken, "")
	var doc map[string]any
	json.Unmarshal(detail.Body.Bytes(), &doc)
	if detail.Code != 200 || len(doc) != 4 || doc["name"] != "github" || doc["revision"] != float64(2) || doc["schema_version"] != nil || doc["visibility_id"] != nil || doc["providers"].(map[string]any)["github"].(map[string]any)["spec"] != "https://directory.example.com/api/v1/skill-configs/github/providers/github/openapi" {
		t.Fatal(detail.Code, detail.Body.String())
	}
	if strings.Contains(detail.Body.String(), "poison.invalid") || detail.Header().Get("X-Provider-Visibility-ID") != "" || detail.Header().Get("X-Skill-Visibility-ID") != "" {
		t.Fatal("untrusted origin or visibility headers", detail.Header(), detail.Body.String())
	}
	for _, path := range []string{"/api/v1/skill-configs/absent", "/api/v1/skill-configs/notion/providers/notion/openapi", "/api/v1/skill-configs/github/providers/../secrets/openapi", "/api/v1/skill-configs/github/providers/github/openapi/extra"} {
		if rec := directoryRequest(g, path, "Bearer "+frontToken, ""); rec.Code != 404 {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/api/v1/skill-configs", "/api/v1/skill-configs?q=API&limit=2&cursor=github"} {
		if rec := directoryRequest(g, path, "Bearer "+frontToken, ""); rec.Code != 404 {
			t.Fatal("unimplemented collection route exposed", path, rec.Code, rec.Body.String())
		}
	}

	if calls.Load() != 0 {
		t.Fatal("directory metadata called backend", calls.Load())
	}
}
func TestProviderDirectorySpecBytesETagAndAuthBefore304(t *testing.T) {
	for _, body := range []string{directoryJSON, directoryYAML} {
		t.Run(map[bool]string{true: "json", false: "yaml"}[json.Valid([]byte(body))], func(t *testing.T) {
			g, cfg, calls, path := directoryFixture(t, body)
			for _, route := range []string{"/api/v1/skill-configs/github", "/api/v1/skill-configs/github/providers/github/openapi"} {
				if rec := directoryRequest(g, route, "", ""); rec.Code != 401 {
					t.Fatal(route, rec.Code)
				}
			}
			for _, route := range []string{"/api/v1/skill-configs/github", "/api/v1/skill-configs/github/providers/github/openapi"} {
				first := directoryRequest(g, route, "Bearer "+frontToken, "")
				if first.Code != 200 || first.Header().Get("ETag") == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
					t.Fatal(route, first.Code, first.Header())
				}
				if strings.HasSuffix(route, "/openapi") {
					want := "application/yaml"
					if json.Valid([]byte(body)) {
						want = "application/json"
					}
					if !bytes.Equal(first.Body.Bytes(), []byte(body)) || first.Header().Get("Content-Type") != want {
						t.Fatal("spec bytes were truncated/transformed", first.Header(), first.Body.String())
					}
				}
				cached := directoryRequest(g, route, "Bearer "+frontToken, first.Header().Get("ETag"))
				if cached.Code != 304 || cached.Body.Len() != 0 {
					t.Fatal(cached.Code, cached.Body.String())
				}
				denied := directoryRequest(g, route, "", first.Header().Get("ETag"))
				if denied.Code != 401 {
					t.Fatal("conditional request skipped authorization", denied.Code)
				}
			}
			os.WriteFile(path, []byte("not valid now"), 0600)
			snapshot := directoryRequest(g, "/api/v1/skill-configs/github/providers/github/openapi", "Bearer "+frontToken, "")
			if snapshot.Code != 200 || snapshot.Body.String() != body {
				t.Fatal("live file changes bypassed startup validation")
			}
			if _, err := newGateway(cfg, frontToken, ""); err == nil {
				t.Fatal("restart accepted invalid changed spec")
			}
			if calls.Load() != 0 {
				t.Fatal(calls.Load())
			}
		})
	}
}
func TestProviderDirectoryRejectsExternalRefsCredentialsAndNameCollision(t *testing.T) {
	g, cfg, _, path := directoryFixture(t, directoryJSON)
	_ = g
	var reads atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		t.Error("spec validation fetched an external ref")
	}))
	defer external.Close()
	for _, ref := range []string{external.URL + "/schema", "file:///private/schema.json", "../schema.json"} {
		raw := strings.Replace(directoryJSON, `"description":"OK"`, `"description":"OK","content":{"application/json":{"schema":{"$ref":"`+ref+`"}}}`, 1)
		os.WriteFile(path, []byte(raw), 0600)
		if _, err := newGateway(cfg, frontToken, ""); err == nil {
			t.Fatal("external ref accepted", ref)
		}
	}
	if reads.Load() != 0 {
		t.Fatal(reads.Load())
	}
	os.WriteFile(path, []byte(directoryJSON), 0600)
	collision := cfg
	collision.SkillConfigs = append(append([]skillConfigRegistration{}, cfg.SkillConfigs...), skillConfigRegistration{Name: "GITHUB", Revision: 1, Providers: map[string]skillProviderRegistration{"api": {providerDefinition: providerDefinition{Type: "http", URL: "https://api.example.com"}}}})
	if _, err := newGateway(collision, frontToken, ""); err == nil {
		t.Fatal("casefold name collision accepted")
	}
	missingOrigin := cfg
	missingOrigin.PublicURL = ""
	if _, err := newGateway(missingOrigin, frontToken, ""); err == nil {
		t.Fatal("request Host would become source origin")
	}
	badRevision := cfg
	badRevision.SkillConfigs = append([]skillConfigRegistration{}, cfg.SkillConfigs...)
	badRevision.SkillConfigs[0].Revision = 0
	if _, err := newGateway(badRevision, frontToken, ""); err == nil {
		t.Fatal("nonpositive revision accepted")
	}
	if err := decode(strings.NewReader(`{"skill_configs":[{"name":"bad","revision":1,"providers":{"bad":{"type":"mcp","url":"https://example.com/mcp","command":["secret"]}}}]}`), &config{}); err == nil {
		t.Fatal("directory accepted local executable configuration")
	}
	if _, err := newGateway(cfg, "", ""); err == nil {
		t.Fatal("frontend authentication became optional")
	}
}

func TestCheckedInSkillConfigDirectoryIsRunnable(t *testing.T) {
	raw, err := os.ReadFile("skill-configs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg config
	if decode(bytes.NewReader(raw), &cfg) != nil {
		t.Fatal("invalid checked-in directory config")
	}
	if err := resolveProviderFiles(&cfg, "skill-configs.json"); err != nil {
		t.Fatal(err)
	}
	g, err := newGateway(cfg, frontToken, "")
	if err != nil {
		t.Fatal(err)
	}
	defer g.client.CloseIdleConnections()
	detail := directoryRequest(g, "/api/v1/skill-configs/github", "Bearer "+frontToken, "")
	var document skillConfigDocument
	if json.Unmarshal(detail.Body.Bytes(), &document) != nil || len(document.Providers) != 2 || document.Providers["github"].Type != "openapi" || document.Providers["github_docs"].Type != "mcp" {
		t.Fatal("multi-provider fixture is incomplete", detail.Code, detail.Body.String())
	}
	if collection := directoryRequest(g, "/api/v1/skill-configs", "Bearer "+frontToken, ""); collection.Code != 404 {
		t.Fatal(collection.Code)
	}

	for _, path := range []string{
		"/api/v1/skill-configs/github",
		"/api/v1/skill-configs/github/providers/github/openapi",
		"/api/v1/skills/github/skillconf",
		"/api/v1/skills/%E4%BB%93%E5%BA%93%E6%9F%A5%E8%AF%A2/skillconf",
		"/api/v1/providers/github/openapi",
	} {
		if response := directoryRequest(g, path, "Bearer "+frontToken, ""); response.Code != 200 {
			t.Fatal(path, response.Code, response.Body.String())
		}
	}
}
