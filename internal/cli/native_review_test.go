package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewNativeReplaceRespectsExplicitBusinessURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	source := filepath.Join(home, "spec.json")
	os.WriteFile(source, []byte(`{"openapi":"3.0.3","info":{"title":"test","version":"1"},"servers":[{"url":"https://api.example.com"}],"paths":{"/item":{"get":{"operationId":"getItem","responses":{"200":{"description":"ok"}}}}}}`), 0600)
	registryRun(t, true, "import", source, "--name", "api", "--url", "https://old.example.com")
	registryRun(t, true, "import", source, "--name", "api", "--replace", "--url", "https://new.example.com")
	b, e := os.ReadFile(filepath.Join(home, "profiles", "default", "providers", "api.json"))
	if e != nil {
		t.Fatal(e)
	}
	var record installedProvider
	if e = json.Unmarshal(b, &record); e != nil {
		t.Fatal(e)
	}
	if got := record.Config.Providers["api"].URL; got != "https://new.example.com" {
		t.Fatal("explicit validated URL was discarded", got)
	}
}

func TestReviewInstalledPrivateReferenceRetainsDownloadBinding(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("REVIEW_PRIVATE_SOURCE", "fixture-source-only")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "fixture-source-only" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"private","version":"1"},"servers":[{"url":"https://api.example.com"}],"paths":{"/item":{"get":{"operationId":"getItem","responses":{"200":{"description":"ok"}}}}}}`))
	}))
	defer server.Close()
	registryRun(t, true, "config", "source-auth", "set", server.URL, "--env", "REVIEW_PRIVATE_SOURCE", "--header", "X-Api-Key")
	registryRun(t, true, "import", server.URL+"/spec", "--name", "private", "--reference")
	registryRun(t, true, "describe", "private.getItem")
}

func TestReviewRawDryRunHonorsTransferBudget(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	registryRun(t, false, "call", "http://127.0.0.1:1/test", "-d", "123456789", "--transfer-max-bytes", "2", "--dry-run")
}
