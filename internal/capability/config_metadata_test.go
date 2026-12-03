package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/hostutil"
)

func TestNativeConfigMetadataSameLocalAndHTTPObject(t *testing.T) {
	t.Setenv("METADATA_SOURCE_TOKEN", "synthetic-config-source-secret")
	var configReads, specReads atomic.Int32
	body := `{"name":"weekly-report","revision":3,"description":"Report inputs","providers":{"github":{"type":"openapi","spec":"./weekly-report/providers/github/openapi","url":"https://api.example.com","headers":{"X-Tenant":"work"},"allow":["list"],"pagination":{"list":{"mode":"cursor","items_pointer":"/items","cursor_pointer":"/next","parameter":"cursor"}}},"docs":{"type":"mcp","transport":"http","url":"https://mcp.example.com/mcp","oauth":{}},"rest":{"type":"http","url":"https://rest.example.com"}}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/skill-configs/weekly-report" {
			specReads.Add(1)
			t.Error("metadata load fetched spec/business", r.URL.Path)
			w.WriteHeader(500)
			return
		}
		configReads.Add(1)
		if r.Header.Get("X-Source-Token") != "synthetic-config-source-secret" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(body))
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "weekly-report.json")
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	local, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	access, err := hostutil.NewSourceAccess(map[string]hostutil.SourceBinding{server.URL: {Env: "METADATA_SOURCE_TOKEN", Header: "X-Source-Token"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := LoadConfigContext(hostutil.WithSourceAccess(context.Background(), access), server.URL+"/api/v1/skill-configs/weekly-report")
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []Config{local, remote} {
		if cfg.Name != "weekly-report" || cfg.Revision != 3 || cfg.Description != "Report inputs" || len(cfg.Providers) != 3 {
			t.Fatal(cfg)
		}
		p := cfg.Providers["github"]
		if p.Headers["X-Tenant"] != "work" || len(p.Allow) != 1 || p.Allow[0] != "list" || p.Pagination["list"].Parameter != "cursor" || cfg.Providers["docs"].OAuth == nil {
			t.Fatal("execution settings lost", cfg)
		}
	}
	if remote.Providers["github"].Spec != server.URL+"/api/v1/skill-configs/weekly-report/providers/github/openapi" {
		t.Fatal("relative spec not resolved", remote.Providers["github"].Spec)
	}
	if local.Providers["github"].Spec != filepath.Join(filepath.Dir(file), "weekly-report", "providers", "github", "openapi") {
		t.Fatal("local relative spec not resolved", local.Providers["github"].Spec)
	}
	p := remote.Providers["github"]
	if p.CatalogSource != server.URL+"/api/v1/skill-configs/weekly-report" || p.sourceAccess != access {
		t.Fatal("source provenance or auth not bound")
	}
	if configReads.Load() != 1 || specReads.Load() != 0 {
		t.Fatal(configReads.Load(), specReads.Load())
	}
	encoded, err := json.Marshal(remote)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("synthetic-config-source-secret")) {
		t.Fatal("source secret serialized")
	}
	reloaded, err := ParseConfigContext(context.Background(), encoded, filepath.Join(t.TempDir(), "export.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Name != remote.Name || reloaded.Revision != remote.Revision || reloaded.Description != remote.Description || reloaded.Providers["github"].Headers["X-Tenant"] != "work" || reloaded.Providers["github"].CatalogSource == "" {
		t.Fatal("round trip lost config metadata/policies", reloaded)
	}
}

func TestNativeConfigMetadataRevisionValidation(t *testing.T) {
	for _, revision := range []string{`"1"`, `0`, `-1`, `1.5`, `1.0`, `9223372036854775808`, `null`} {
		data := `{"name":"weekly-report","revision":` + revision + `,"providers":{}}`
		if _, err := ParseConfigContext(context.Background(), []byte(data), "config.json"); err == nil {
			t.Fatal("invalid revision accepted", revision)
		}
	}
	for _, data := range []string{`{"name":"weekly-report","providers":{}}`, `{"revision":1,"providers":{}}`, `{"description":"metadata without identity","providers":{}}`, `{"revision":0,"providers":{}}`, `{"name":"../escape","revision":1,"providers":{}}`, `{"name":"bad.name","revision":1,"providers":{}}`, `{"name":"two names","revision":1,"providers":{}}`} {
		if _, err := ParseConfigContext(context.Background(), []byte(data), "config.json"); err == nil {
			t.Fatal("invalid metadata accepted", data)
		}
	}
	for _, data := range []string{`{"providers":{}}`, `{"schema_version":1,"providers":{}}`, `{"name":"weekly-report","revision":1,"providers":{}}`, `{"name":"weekly-report","revision":9223372036854775807,"providers":{}}`} {
		if _, err := ParseConfigContext(context.Background(), []byte(data), "config.json"); err != nil {
			t.Fatal("valid config rejected", data, err)
		}
	}
	cfg := Config{Providers: map[string]ProviderConfig{}}
	b, _ := json.Marshal(cfg)
	for _, field := range []string{`"name"`, `"revision"`, `"description"`} {
		if strings.Contains(string(b), field) {
			t.Fatal("aggregate default invented global metadata", string(b))
		}
	}
}
