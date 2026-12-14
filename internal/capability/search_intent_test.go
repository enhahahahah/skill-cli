package capability

import (
	"context"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSearchRanksClearReadAndWriteIntent(t *testing.T) {
	caps := []Capability{
		{ID: "datadog.CreateMonitorConfigPolicy", Description: "Show and create the monitor configuration policy", Protocol: "openapi", Annotations: map[string]any{"method": "POST"}},
		{ID: "datadog.DeleteMonitorConfigPolicy", Description: "Show and delete the monitor configuration policy", Protocol: "openapi", Annotations: map[string]any{"method": "GET"}},
		{ID: "datadog.GetMonitorConfigPolicy", Description: "Get the monitor configuration policy", Protocol: "openapi", Annotations: map[string]any{"method": "GET"}},
	}
	index := NewSearchIndex(caps, nil)
	for query, want := range map[string]string{
		"show the monitor configuration policy":              "datadog.GetMonitorConfigPolicy",
		"get monitor configuration policy":                   "datadog.GetMonitorConfigPolicy",
		"请查询 monitor configuration policy，不要删除":              "datadog.GetMonitorConfigPolicy",
		"show monitor configuration policy without deleting": "datadog.GetMonitorConfigPolicy",
		"create monitor configuration policy":                "datadog.CreateMonitorConfigPolicy",
		"delete monitor configuration policy":                "datadog.DeleteMonitorConfigPolicy",
		"datadog.DeleteMonitorConfigPolicy":                  "datadog.DeleteMonitorConfigPolicy",
	} {
		got := index.Search(query)
		if len(got) == 0 || got[0].ID != want {
			t.Errorf("%q: got %v, want first %s", query, searchIDs(got), want)
		}
	}
	for _, query := range []string{"show and delete policy", "查询后删除监控策略", "do not delete", "monitor configuration policy"} {
		if got := requestedEffect(query); got != effectUnknown {
			t.Errorf("query %q classified as %v", query, got)
		}
	}
}

func TestSearchEffectsUseNamesAndKeepHintsAdvisory(t *testing.T) {
	grafana := Capability{
		ID: "grafana.deleteDashboardSnapshotByDeleteKey", Protocol: "openapi",
		Annotations: map[string]any{"method": "GET", "readOnly": true},
	}
	if got := capabilityEffect(grafana, ProviderConfig{}); got != effectWrite {
		t.Fatalf("destructive GET classified as %v", got)
	}
	annotated := Capability{ID: "mcp.docs", Protocol: "mcp", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
	if got := capabilityEffect(annotated, ProviderConfig{}); got != effectRead {
		t.Fatalf("MCP hint omitted from ranking: %v", got)
	}
	if (ProviderConfig{}).TrustedReadOnly("docs") {
		t.Fatal("MCP hint must not qualify for the strict filter")
	}
}

func TestSearchTrustedReadOnlyWithAllowlistAndLimit(t *testing.T) {
	providers := map[string]ProviderConfig{
		"provider":     {Type: "mcp", Allow: []string{"allowed"}, ReadOnly: []string{"allowed", "hidden"}},
		"unclassified": {Type: "mcp", URL: "unavailable"},
	}
	r := New(Config{Providers: providers}, 1<<20)
	r.providers["provider"] = &rankedFixture{}
	defer r.Close()
	for _, match := range []string{"ranked", "substring"} {
		result, err := r.Execute(context.Background(), Request{Action: "search", ReadOnly: true, Limit: 1, Match: match, Query: "document"})
		if err != nil {
			t.Fatal(err)
		}
		if got := searchIDs(result.([]Capability)); !reflect.DeepEqual(got, []string{"provider.allowed"}) {
			t.Fatal(got)
		}
	}
	result, err := r.Execute(context.Background(), Request{Action: "search", ReadOnly: true, Target: "unclassified", BestEffort: true})
	if err != nil || !result.(DiscoveryResult).Complete || len(result.(DiscoveryResult).Items) != 0 {
		t.Fatal(result, err)
	}
	if _, err := r.Execute(context.Background(), Request{Action: "search", ReadOnly: true, ProvidersOnly: true}); err == nil {
		t.Fatal("read-only provider search accepted")
	}
}

func TestReadOnlyConfigurationTrust(t *testing.T) {
	valid := []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"https://example.com/mcp","read_only":["fetch"]}}}`)
	if cfg, err := ParseConfigContext(context.Background(), valid, "config.json"); err != nil || !cfg.Providers["docs"].TrustedReadOnly("fetch") {
		t.Fatal(cfg, err)
	}
	if _, err := ParseConfigContext(context.Background(), valid, "https://example.com/config.json"); err == nil {
		t.Fatal("remote config could self-classify operations")
	}
	bad := []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"https://example.com/mcp","read_only":["fetch","fetch"]}}}`)
	if _, err := ParseConfigContext(context.Background(), bad, "config.json"); err == nil {
		t.Fatal("duplicate exact ID accepted")
	}
}
