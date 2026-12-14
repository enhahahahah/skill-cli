package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryImportOpenAPIJSONSyntaxAndScopedServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	src := filepath.Join(home, "openapi.json")
	spec := `{
  "openapi":"3.0.3","info":{"title":"Escaped \ud83d\udc4d","version":"1"},
  "paths":{"/reports":{"servers":[{"url":"https://reports.example.com/v1"}],"get":{"operationId":"reports","responses":{"200":{"description":"ok"}}}}}
}`
	if err := os.WriteFile(src, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	if out := registryRun(t, true, "import", src, "--type", "openapi"); !strings.Contains(out, `"provider":"escaped"`) {
		t.Fatal(out)
	}
	if out := registryRun(t, true, "describe", "escaped.reports"); !strings.Contains(out, `"id":"escaped.reports"`) {
		t.Fatal(out)
	}
	if err := os.WriteFile(src, []byte(`{"openapi":"3.0.3","info":{"title":"broken"`), 0600); err != nil {
		t.Fatal(err)
	}
	out := registryRun(t, false, "import", src, "--type", "openapi")
	if !strings.Contains(out, `"code":"OPENAPI_PARSE_ERROR"`) || !strings.Contains(out, "invalid OpenAPI JSON") {
		t.Fatal(out)
	}
	if err := os.WriteFile(src, []byte(strings.ReplaceAll(spec, "https://reports.example.com/v1", "/v1")), 0600); err != nil {
		t.Fatal(err)
	}
	out = registryRun(t, false, "import", src, "--type", "openapi", "--replace")
	if !strings.Contains(out, `"code":"OPENAPI_URL_REQUIRED"`) {
		t.Fatal(out)
	}
}

func TestRegistryImportOpenAPIPrivateParseErrorIsRedacted(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	const secret = "binding-value-sentinel"
	const content = "private-content-sentinel"
	t.Setenv("PRIVATE_OPENAPI_IMPORT", secret)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Source-Token") != secret {
			t.Error("missing private source header")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"openapi":"3.0.3","info":{"title":"`+content+`"`)
	}))
	defer source.Close()
	registryRun(t, true, "config", "source-auth", "set", source.URL, "--env", "PRIVATE_OPENAPI_IMPORT", "--header", "X-Source-Token")
	out := registryRun(t, false, "import", source.URL+"/spec.json", "--type", "openapi")
	if !strings.Contains(out, `"code":"OPENAPI_PARSE_ERROR"`) || strings.Contains(out, content) || strings.Contains(out, secret) {
		t.Fatal(out)
	}
}

func TestRegistryImportRetainsUnavailableServerDiagnostics(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	src := filepath.Join(home, "mixed-origins.json")
	spec := `{
  "openapi":"3.0.3","info":{"title":"reports","version":"1"},
  "servers":[{"url":"https://reports.example.com"}],
  "paths":{
    "/reports":{"get":{"operationId":"listReports","responses":{"200":{"description":"ok"}}}},
    "/hidden":{"get":{"operationId":"blocked","servers":[{"url":"https://other.example.com"}],"responses":{"200":{"description":"ok"}}}}
  }
}`
	if err := os.WriteFile(src, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	out := registryRun(t, true, "import", src, "--type", "openapi")
	if !strings.Contains(out, `"operation_count":2`) || !strings.Contains(out, `"unavailable_operation_count":1`) ||
		!strings.Contains(out, "skill-cli describe reports.listReports") {
		t.Fatal(out)
	}
	out = registryRun(t, true, "search", "blocked", "--provider", "reports")
	if strings.Contains(out, "reports.blocked") {
		t.Fatal(out)
	}
	out = registryRun(t, true, "list", "reports")
	if !strings.Contains(out, `"id":"reports.blocked"`) || !strings.Contains(out, `"unavailableCode":"OPENAPI_SERVER_ORIGIN_MISMATCH"`) {
		t.Fatal(out)
	}
	out = registryRun(t, true, "describe", "reports.blocked")
	if !strings.Contains(out, `"unavailableCode":"OPENAPI_SERVER_ORIGIN_MISMATCH"`) {
		t.Fatal(out)
	}
	out = registryRun(t, false, "call", "reports.blocked", "--dry-run")
	if !strings.Contains(out, `"code":"OPENAPI_SERVER_ORIGIN_MISMATCH"`) {
		t.Fatal(out)
	}
}
