package capability

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewOAuthSecretReferenceRequiresLocalProvenance(t *testing.T) {
	const config = `{"providers":{"oauth":{"type":"mcp","transport":"http","url":"https://api.example.com/mcp","oauth":{"client_id":"registered-client","redirect_url":"http://127.0.0.1:9981/callback","client_secret_credential":"host-secret","token_endpoint_auth_method":"client_secret_post"}}}}`
	path := filepath.Join(t.TempDir(), "local.json")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil || cfg.Providers["oauth"].OAuth.ClientSecretCredential != "host-secret" {
		t.Fatal("trusted local reference rejected", err)
	}
	// A remote document cannot select any existing local OS credential alias.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(config)) }))
	defer upstream.Close()
	if _, err := LoadConfig(upstream.URL + "/catalog.json"); err == nil {
		t.Fatal("remote document selected local secret")
	}
	// Imported/synchronized snapshots preserve remote provenance even on disk.
	snapshot := strings.Replace(config, `"type":"mcp"`, `"catalog_source":"https://plugins.example.com/config.json","type":"mcp"`, 1)
	if err := os.WriteFile(path, []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("remote-origin snapshot selected local secret")
	}
}
