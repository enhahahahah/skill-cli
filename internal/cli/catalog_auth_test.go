package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/oauthclient"
)

type catalogOAuthFixture struct {
	server                                               *httptest.Server
	expires                                              atomic.Int64
	refreshes, posts, revokes, devices                   atomic.Int32
	revokeFail, rejectInvoke, conditionalB, reflectToken atomic.Bool
	unsafeMetadata                                       atomic.Bool
}

func newCatalogOAuthFixture(t *testing.T) *catalogOAuthFixture {
	t.Helper()
	f := &catalogOAuthFixture{}
	f.expires.Store(3600)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := f.server.URL
		resource := base + "/api/v1/skills"
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/resource":
			if f.unsafeMetadata.Load() {
				json.NewEncoder(w).Encode(map[string]any{"resource": resource, "authorization_servers": []string{"http://169.254.169.254"}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"resource": resource, "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "device_authorization_endpoint": base + "/device", "revocation_endpoint": base + "/revoke", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}, "revocation_endpoint_auth_methods_supported": []string{"none"}})
		case "/device":
			f.devices.Add(1)
			fmt.Fprintf(w, `{"device_code":"hidden-catalog-device-secret","user_code":"TEST-CODE","verification_uri":%q,"expires_in":60,"interval":1}`, base+"/verify")
		case "/token":
			r.ParseForm()
			if r.Form.Get("resource") != resource {
				t.Error("missing exact collection resource binding")
			}
			token := "catalog-access-A"
			if r.Form.Get("grant_type") == "refresh_token" {
				f.refreshes.Add(1)
				token = "catalog-access-B"
			}
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"catalog-refresh-secret","token_type":"Bearer","expires_in":%d}`, token, f.expires.Load())
		case "/revoke":
			f.revokes.Add(1)
			if f.revokeFail.Load() {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":"catalog-refresh-secret"}`)
			}
		case "/api/v1/skills":
			if r.Header.Get("Authorization") == "" {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/resource"`)
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "items": []any{map[string]any{"id": "demo", "name": "Demo", "description": "math", "revision": "1"}}, "next_cursor": nil})
		case "/api/v1/skills/demo":
			if r.Header.Get("Authorization") == "Bearer catalog-access-B" && r.Header.Get("If-None-Match") != "" {
				f.conditionalB.Store(true)
			}
			w.Header().Set("ETag", `"revision1"`)
			w.Header().Set("X-Skill-Visibility-ID", "scope")
			if r.Header.Get("If-None-Match") != "" && !f.reflectToken.Load() {
				w.WriteHeader(304)
				return
			}
			desc := "math"
			if f.reflectToken.Load() {
				desc = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			}
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "scope", "id": "demo", "name": "Demo", "revision": "1", "description": desc, "operations": []any{map[string]any{"id": "add", "inputSchema": map[string]any{"type": "object"}}}})
		case "/api/v1/skills/demo/invoke":
			f.posts.Add(1)
			if f.rejectInvoke.Load() {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"revision": "1", "result": map[string]any{"sum": 5}}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}
func catalogAuthTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	// macOS ignores XDG_CACHE_HOME and LOCALAPPDATA; this knob works on every OS.
	t.Setenv("SKILL_CLI_CACHE_DIR", home)
	return home
}
func catalogAuthRun(t *testing.T, store testStore, args ...string) (string, error) {
	t.Helper()
	cmd := newCommandWithStore(store)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	explicit := false
	for _, v := range args {
		if v == "--catalog" || strings.HasPrefix(v, "--catalog=") {
			explicit = true
		}
	}
	if !explicit {
		profile := ""
		for i, value := range args {
			if value == "--profile" && i+1 < len(args) {
				profile = args[i+1]
			}
			if strings.HasPrefix(value, "--profile=") {
				profile = strings.TrimPrefix(value, "--profile=")
			}
		}
		if saved, _, e := readSelectedSettings(profile); e == nil && saved.CatalogSource != "" {
			args = append([]string{"--catalog", saved.CatalogSource}, args...)
		}
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	text := out.String()
	for _, secret := range []string{"catalog-access-A", "catalog-access-B", "catalog-refresh-secret", "hidden-catalog-device-secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret in output: %s", text)
		}
	}
	return text, err
}
func catalogFixtureConfig(t *testing.T, f *catalogOAuthFixture) (string, *oauthclient.Config) {
	t.Helper()
	cfg := &oauthclient.Config{ClientID: "catalog-client", RedirectURL: "http://127.0.0.1:9876/callback", Issuer: f.server.URL}
	body, _ := json.Marshal(cfg)
	name := filepath.Join(t.TempDir(), "oauth.json")
	os.WriteFile(name, body, 0600)
	return name, cfg
}
func catalogFixtureLogin(t *testing.T, o *options) {
	t.Helper()
	m, err := catalogOAuthManager(o)
	if err != nil {
		t.Fatal(err)
	}
	err = m.Login(context.Background(), o.catalogOAuth.RedirectURL, func(_ context.Context, raw string) (*oauthclient.AuthorizationResult, error) {
		u, _ := url.Parse(raw)
		if u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("resource") != o.catalogURL {
			t.Error("PKCE/resource missing")
		}
		return &oauthclient.AuthorizationResult{Code: "synthetic-code", State: u.Query().Get("state"), Iss: o.catalogOAuth.Issuer}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCatalogOAuthRotationPinsIdentityCacheAndContract(t *testing.T) {
	catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	if _, err := catalogAuthRun(t, store, "catalog", "use", f.server.URL+"/api/v1/skills", "--oauth-config", file); err != nil {
		t.Fatal(err)
	}
	o := &options{catalogURL: f.server.URL + "/api/v1/skills", catalogOAuth: cfg, credentialStore: store, maxBytes: 1 << 20}
	catalogFixtureLogin(t, o)
	a, err := catalogClient(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseIdleConnections()
	if _, err = a.Get(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	text, err := catalogAuthRun(t, store, "call", "demo.add", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Data struct {
			Hash string `json:"contractHash"`
		}
	}
	json.Unmarshal([]byte(text), &plan)
	f.expires.Store(1)
	catalogFixtureLogin(t, o)
	f.expires.Store(3600)
	b, err := catalogClient(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseIdleConnections()
	if a.Identity() == b.Identity() || f.refreshes.Load() != 1 {
		t.Fatal("rotation did not create fresh identity")
	}
	if _, err = b.Get(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	if f.conditionalB.Load() {
		t.Fatal("new identity reused old principal cache")
	}
	if _, err = a.Get(context.Background(), "demo"); err != nil {
		t.Fatal("frozen earlier client became unusable", err)
	}
	if _, err = catalogAuthRun(t, store, "call", "demo.add", "--expect-contract", plan.Data.Hash); err == nil || f.posts.Load() != 0 {
		t.Fatal("rotated token bypassed contract guard", err)
	}
	f.rejectInvoke.Store(true)
	before := f.refreshes.Load()
	if _, err = catalogAuthRun(t, store, "call", "demo.add"); err == nil || f.posts.Load() != 1 || f.refreshes.Load() != before {
		t.Fatal("401 retried/refreshed mutation", err)
	}
}

func TestCatalogOAuthDeviceAndRevocationLifecycle(t *testing.T) {
	home := catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, _ := catalogFixtureConfig(t, f)
	store := testStore{}
	for _, args := range [][]string{{"catalog", "use", f.server.URL + "/api/v1/skills", "--oauth-config", file}, {"catalog", "auth", "discover"}, {"catalog", "auth", "status"}, {"catalog", "auth", "login", "--device", "--login-timeout", "5s"}, {"list", "--limit", "1"}, {"call", "demo.add"}} {
		if _, err := catalogAuthRun(t, store, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	if f.devices.Load() != 1 || f.posts.Load() != 1 {
		t.Fatal("device/invoke not exercised")
	}
	f.revokeFail.Store(true)
	if _, err := catalogAuthRun(t, store, "catalog", "auth", "logout", "--revoke"); err == nil {
		t.Fatal("failed revoke reported success")
	}
	if text, err := catalogAuthRun(t, store, "catalog", "auth", "status"); err != nil || !strings.Contains(text, `"ready"`) {
		t.Fatal("revoke failure lost session", text, err)
	}
	f.revokeFail.Store(false)
	if _, err := catalogAuthRun(t, store, "catalog", "auth", "logout", "--revoke"); err != nil {
		t.Fatal(err)
	}
	if text, err := catalogAuthRun(t, store, "catalog", "auth", "status"); err != nil || !strings.Contains(text, "logged_out") {
		t.Fatal(text, err)
	}
	filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			body, _ := os.ReadFile(path)
			for _, secret := range []string{"catalog-access-A", "catalog-refresh-secret", "hidden-catalog-device-secret"} {
				if bytes.Contains(body, []byte(secret)) {
					t.Error("secret persisted outside OS store", path)
				}
			}
		}
		return nil
	})
}

func TestCatalogOAuthLocalBindingAndProfileIsolation(t *testing.T) {
	catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	for _, args := range [][]string{{"config", "profiles", "create", "alpha"}, {"config", "profiles", "create", "beta"}, {"--profile", "alpha", "catalog", "use", f.server.URL + "/api/v1/skills", "--oauth-config", file}} {
		if _, err := catalogAuthRun(t, store, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	sa, sel, err := readSelectedSettings("alpha")
	if err != nil {
		t.Fatal(err)
	}
	o := &options{catalogURL: sa.CatalogSource, catalogOAuth: cfg, profileID: sel.ID, credentialStore: store}
	catalogFixtureLogin(t, o)
	for _, args := range [][]string{{"--profile", "beta", "catalog", "use", f.server.URL + "/api/v1/skills", "--oauth-config", file}, {"--profile", "beta", "catalog", "auth", "status"}} {
		text, err := catalogAuthRun(t, store, args...)
		if err != nil {
			t.Fatal(err)
		}
		if args[len(args)-1] == "status" && !strings.Contains(text, "logged_out") {
			t.Fatal("profile login shared", text)
		}
	}
	if _, err := catalogAuthRun(t, store, "--profile", "alpha", "--catalog", "https://other.example/api/v1/skills", "catalog", "auth", "status"); err == nil {
		t.Fatal("foreign catalog inherited OAuth binding")
	}
	if _, err := catalogAuthRun(t, store, "--profile", "alpha", "--catalog-token-env", "UNSET_CATALOG_ENV", "list"); err == nil {
		t.Fatal("explicit bootstrap flag inherited OAuth")
	}
	for _, body := range []string{`null`, `{"access_token":"plaintext-secret"}`, `{"client_secret":"plaintext-secret"}`, `{"network":{"ca_file":"x","secret":"plaintext-secret"}}`} {
		path := filepath.Join(t.TempDir(), "invalid.json")
		os.WriteFile(path, []byte(body), 0600)
		if _, err := readCatalogOAuth(f.server.URL+"/api/v1/skills", path); err == nil || strings.Contains(err.Error(), "plaintext-secret") {
			t.Fatal("invalid/secret config accepted or echoed", err)
		}
	}
	if _, err := readCatalogOAuth(f.server.URL+"/api/v1/skills", f.server.URL+"/oauth.json"); err == nil {
		t.Fatal("remote config accepted")
	}
	if _, err := catalog.New(catalog.Options{BaseURL: f.server.URL + "/api/v1/skills", Token: "synthetic"}); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogOAuthNoImplicitLoginUnsafeMetadataAndReflection(t *testing.T) {
	home := catalogAuthTestHome(t)
	f := newCatalogOAuthFixture(t)
	file, cfg := catalogFixtureConfig(t, f)
	store := testStore{}
	if _, err := catalogAuthRun(t, store, "catalog", "use", f.server.URL+"/api/v1/skills", "--oauth-config", file); err != nil {
		t.Fatal(err)
	}
	if text, err := catalogAuthRun(t, store, "call", "demo.add"); err == nil || !strings.Contains(text, "catalog auth login") || f.posts.Load() != 0 || f.devices.Load() != 0 {
		t.Fatal("ordinary invocation initiated login", err)
	}
	if _, err := catalogAuthRun(t, store, "catalog", "auth", "login", "--device", "--login-timeout", "20ms"); err == nil {
		t.Fatal("cancelled device login succeeded")
	}
	if text, err := catalogAuthRun(t, store, "catalog", "auth", "status"); err != nil || !strings.Contains(text, "logged_out") {
		t.Fatal("cancelled consent persisted session", text, err)
	}
	f.unsafeMetadata.Store(true)
	if _, err := catalogAuthRun(t, store, "catalog", "auth", "discover"); err == nil {
		t.Fatal("unsafe metadata issuer accepted")
	}
	f.unsafeMetadata.Store(false)
	o := &options{catalogURL: f.server.URL + "/api/v1/skills", catalogOAuth: cfg, credentialStore: store, maxBytes: 1 << 20}
	catalogFixtureLogin(t, o)
	f.reflectToken.Store(true)
	if _, err := catalogAuthRun(t, store, "describe", "demo.add"); err == nil {
		t.Fatal("reflected OAuth bearer accepted")
	}
	filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			body, _ := os.ReadFile(path)
			if bytes.Contains(body, []byte("catalog-access-A")) {
				t.Error("bearer reflected into local file", path)
			}
		}
		return nil
	})
}
