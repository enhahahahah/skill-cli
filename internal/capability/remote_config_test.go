package capability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteConfigReferencesAndRejectedExecution(t *testing.T) {
	body := `{"schema_version":1,"providers":{"api":{"type":"openapi","spec":"specs/api.yaml","url":"https://api.example.com"}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
	defer srv.Close()
	cfg, e := LoadConfig(srv.URL + "/catalog/config.json")
	if e != nil {
		t.Fatal(e)
	}
	if cfg.Providers["api"].Spec != srv.URL+"/catalog/specs/api.yaml" {
		t.Fatal(cfg)
	}
	for _, bad := range []string{
		`{"schema_version":2,"providers":{}}`,
		`{"providers":{"x":{"type":"mcp","transport":"stdio","command":["bad"]}}}`,
		`{"providers":{"x":{"type":"mcp","transport":"http","url":"https://example.com","skill_files":["private.txt"]}}}`,
		`{"credentials":{"x":{"source":"command","command":["bad"]}},"providers":{}}`,
		`{"providers":{"x":{"type":"openapi","spec":"file:///secret","url":"https://example.com"}}}`,
		`{"providers":{"x":{"type":"openapi","spec":"http://unsafe.example/spec","url":"https://example.com"}}}`,
	} {
		body = bad
		if _, e := LoadConfig(srv.URL + "/config"); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	body = `{"providers":{"x":{"type":"mcp","transport":"http","url":"https://example.com/mcp","oauth":{}}}}`
	cfg, e = LoadConfig(srv.URL + "/config")
	if e != nil || !strings.HasPrefix(cfg.Providers["x"].OAuthProfile, srv.URL) {
		t.Fatal(cfg, e)
	}
}
