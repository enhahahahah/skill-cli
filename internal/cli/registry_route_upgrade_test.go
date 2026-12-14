package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestOpenAPICatalogRouteUpgrade(t *testing.T) {
	const spec = `{
  "openapi":"3.0.3","info":{"title":"reports","version":"1"},
  "servers":[{"url":"https://reports.example.com"}],
  "paths":{
    "/reports":{"get":{"operationId":"listReports","responses":{"200":{"description":"ok"}}}},
    "/hidden":{"get":{"operationId":"blocked","servers":[{"url":"https://other.example.com"}],"responses":{"200":{"description":"ok"}}}}
  }
}`
	old := []capability.Capability{
		{ID: "listReports", Protocol: "openapi"},
		{ID: "blocked", Protocol: "openapi"},
	}
	for _, bundled := range []bool{false, true} {
		name := "standalone"
		if bundled {
			name = "bundle"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("SKILL_CLI_HOME", home)
			dir := filepath.Join(home, "profiles", "default")
			source := filepath.Join(home, "reports.json")
			if err := os.WriteFile(source, []byte(spec), 0600); err != nil {
				t.Fatal(err)
			}
			provider := capability.ProviderConfig{Type: "openapi", Spec: source}
			var checkSaved func()
			if bundled {
				checkSaved = writePreRouteBundle(t, dir, home, provider, old, []byte(spec))
			} else {
				checkSaved = writePreRouteProvider(t, dir, provider, old)
			}
			out := registryRun(t, true, "search", "blocked", "--provider", "reports")
			if strings.Contains(out, "reports.blocked") {
				t.Fatal("stale operation appeared in search", out)
			}
			out = registryRun(t, true, "list", "reports")
			if !strings.Contains(out, "reports.blocked") || !strings.Contains(out, "OPENAPI_SERVER_ORIGIN_MISMATCH") {
				t.Fatal("fresh catalog did not describe the blocked route", out)
			}
			checkSaved()
		})
	}
}

func writePreRouteProvider(t *testing.T, dir string, provider capability.ProviderConfig, old []capability.Capability) func() {
	t.Helper()
	path := filepath.Join(dir, "providers", "reports.json")
	record := installedProvider{
		SchemaVersion: 1, Name: "reports", Source: provider.Spec,
		Config:       capability.Config{Providers: map[string]capability.ProviderConfig{"reports": provider}},
		Capabilities: old,
	}
	writePreRouteRecord(t, path, record)
	return func() {
		t.Helper()
		var saved installedProvider
		readPreRouteRecord(t, path, &saved)
		if saved.OpenAPIRouteVersion != openAPIRouteCatalogVersion || saved.Config.Providers["reports"].Spec != provider.Spec ||
			len(saved.Capabilities) != 2 || saved.Capabilities[0].UnavailableCode != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
			t.Fatalf("standalone catalog was not upgraded: %+v", saved)
		}
	}
}

func writePreRouteBundle(t *testing.T, dir, home string, provider capability.ProviderConfig, old []capability.Capability, spec []byte) func() {
	t.Helper()
	digest := bundleDigest(spec)
	if err := writeBundleSpec(dir, digest, spec); err != nil {
		t.Fatal(err)
	}
	cfg := capability.Config{Providers: map[string]capability.ProviderConfig{
		"reports": provider, "archive": provider,
		"mcp": {Type: "mcp", Transport: "http", URL: "https://unreachable.invalid/mcp"},
	}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bundles", bundleFilename("legacy"))
	record := installedBundle{
		SchemaVersion: 1, Name: "legacy", Source: filepath.Join(home, "bundle.json"), Config: raw,
		Specs: map[string]bundleSpec{provider.Spec: {Digest: digest}},
		Capabilities: map[string][]capability.Capability{
			"reports": old, "archive": old, "mcp": {{ID: "peek", Protocol: "mcp"}},
		},
	}
	writePreRouteRecord(t, path, record)
	return func() {
		t.Helper()
		var saved installedBundle
		readPreRouteRecord(t, path, &saved)
		if saved.OpenAPIRouteVersion != openAPIRouteCatalogVersion || !json.Valid(saved.Config) ||
			saved.Specs[provider.Spec].Digest != digest || saved.Capabilities["archive"] != nil ||
			len(saved.Capabilities["reports"]) != 2 || saved.Capabilities["reports"][0].UnavailableCode != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
			t.Fatalf("bundle catalog was not upgraded: %+v", saved)
		}
		if out := registryRun(t, true, "list", "mcp"); !strings.Contains(out, "mcp.peek") {
			t.Fatal("MCP cache changed during OpenAPI refresh", out)
		}
	}
}

func writePreRouteRecord(t *testing.T, path string, record any) {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func readPreRouteRecord(t *testing.T, path string, record any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, record); err != nil {
		t.Fatal(err)
	}
}
