package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestReviewCatalogOAuthSnapshotAndStatusRemainLocal(t *testing.T) {
	catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	if _, err := catalogAuthRun(t, store, "catalog", "use", f.server.URL+"/api/v1/skills", "--oauth-config", file); err != nil {
		t.Fatal(err)
	}
	o := &options{catalogURL: f.server.URL + "/api/v1/skills", catalogOAuth: cfg, credentialStore: store, maxBytes: 1 << 20}
	catalogFixtureLogin(t, o)
	// Registration snapshots the trusted policy, never reopens a now-untrusted file.
	if err := os.WriteFile(file, []byte(`{"client_secret":"must-not-read"}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.server.Close()
	text, err := catalogAuthRun(t, store, "catalog", "auth", "status")
	if err != nil || !strings.Contains(text, `"ready"`) || f.refreshes.Load() != 0 {
		t.Fatal("status probed/refreshed or reread config", text, err)
	}
}
func TestReviewCatalogExplicitBootstrapDoesNotRefreshOAuth(t *testing.T) {
	catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	if _, err := catalogAuthRun(t, store, "catalog", "use", f.server.URL+"/api/v1/skills", "--oauth-config", file); err != nil {
		t.Fatal(err)
	}
	f.expires.Store(1)
	o := &options{catalogURL: f.server.URL + "/api/v1/skills", catalogOAuth: cfg, credentialStore: store, maxBytes: 1 << 20}
	catalogFixtureLogin(t, o)
	t.Setenv("REVIEW_CATALOG_BOOTSTRAP", "review-synthetic-bootstrap")
	out, err := catalogAuthRun(t, store, "--catalog-token-env", "REVIEW_CATALOG_BOOTSTRAP", "list")
	if err != nil || f.refreshes.Load() != 0 {
		t.Fatal("explicit credential triggered OAuth refresh", out, err)
	}
	if _, err = catalogAuthRun(t, store, "--catalog-token-env", "REVIEW_CATALOG_BOOTSTRAP", "catalog", "auth", "logout"); err == nil {
		t.Fatal("bootstrap command could delete OAuth session")
	}
	m, err := catalogOAuthManager(o)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Status(context.Background())
	body, _ := json.Marshal(s)
	if err != nil || strings.Contains(string(body), "logged_out") {
		t.Fatal("session deleted", string(body), err)
	}
}
func TestReviewCatalogOAuthClearKeepsStoredSession(t *testing.T) {
	catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	for _, args := range [][]string{{"catalog", "use", f.server.URL + "/api/v1/skills", "--oauth-config", file}} {
		if _, err := catalogAuthRun(t, store, args...); err != nil {
			t.Fatal(err)
		}
	}
	o := &options{catalogURL: f.server.URL + "/api/v1/skills", catalogOAuth: cfg, credentialStore: store}
	catalogFixtureLogin(t, o)
	if _, err := catalogAuthRun(t, store, "catalog", "clear"); err != nil {
		t.Fatal(err)
	}
	m, err := catalogOAuthManager(o)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Status(context.Background())
	b, _ := json.Marshal(s)
	if err != nil || !strings.Contains(string(b), `"ready"`) {
		t.Fatal("clear deleted credential", string(b), err)
	}
}
