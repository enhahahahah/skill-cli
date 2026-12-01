package capability

import (
	"context"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateSourceProvenanceAndLocalCANetworkPolicy(t *testing.T) {
	t.Setenv("PRIVATE_CONFIG_AUTH", "reflected-source-secret")
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"providers":{"oauth":{"type":"mcp","transport":"http","url":"https://issuer.example/mcp","oauth":{"network":{"allowed_origins":["https://issuer.example"],"ca_file":"never-read-local-ca.pem"}}}}}`))
	}))
	defer source.Close()
	if _, e := LoadConfig(source.URL); e == nil || strings.Contains(e.Error(), "cannot read") {
		t.Fatal("remote network policy accepted or CA accessed", e)
	}
	file := filepath.Join(t.TempDir(), "snapshot.json")
	raw := `{"providers":{"oauth":{"type":"mcp","transport":"http","url":"https://issuer.example/mcp","catalog_source":"https://catalog.example/config","oauth":{"network":{"allowed_origins":["https://issuer.example"],"ca_file":"never-read-local-ca.pem"}}}}}`
	os.WriteFile(file, []byte(raw), 0600)
	if _, e := LoadConfig(file); e == nil {
		t.Fatal("synced remote network policy became trusted")
	}
	raw = strings.Replace(raw, `"catalog_source":"https://catalog.example/config",`, "", 1)
	os.WriteFile(file, []byte(raw), 0600)
	cfg, e := LoadConfig(file)
	if e != nil {
		t.Fatal(e)
	}
	if cfg.Providers["oauth"].OAuth.Network.CAFile != filepath.Join(filepath.Dir(file), "never-read-local-ca.pem") {
		t.Fatal("local CA path not anchored to config")
	}
	if _, e = OAuthManager("oauth", cfg.Providers["oauth"], nil); e != nil {
		t.Fatal("manager must validate but not read CA before networking", e)
	}
	// A private source reflecting its header in invalid JSON keys is redacted.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"` + r.Header.Get("Authorization") + `":true}`))
	}))
	defer bad.Close()
	access, _ := hostutil.NewSourceAccess(map[string]hostutil.SourceBinding{bad.URL: {Header: "Authorization", Env: "PRIVATE_CONFIG_AUTH"}}, nil)
	_, e = LoadConfigContext(hostutil.WithSourceAccess(context.Background(), access), bad.URL)
	if e == nil || strings.Contains(e.Error(), "reflected-source-secret") {
		t.Fatal("private parse error leaked auth", e)
	}
}

func TestPrivateSourceMetadataExcludedFromAnonymousCache(t *testing.T) {
	access, e := hostutil.NewSourceAccess(map[string]hostutil.SourceBinding{"https://source.example": {Header: "Authorization", Env: "PRIVATE_CONFIG_AUTH"}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, provider := range []ProviderConfig{{Type: "openapi", URL: "https://api.example", Spec: "https://source.example/spec", sourceAccess: access}, {Type: "mcp", Transport: "http", URL: "https://api.example/mcp", CatalogSource: "https://source.example/config", sourceAccess: access}} {
		if cacheEligible(provider) {
			t.Fatal("private source metadata entered anonymous cache")
		}
	}
}
