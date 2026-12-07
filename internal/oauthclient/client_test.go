package oauthclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/zalando/go-keyring"
)

type memoryStore struct {
	mu        sync.Mutex
	values    map[string]string
	failAfter int
	writes    int
}

func (s *memoryStore) Get(k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[k]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}
func (s *memoryStore) Set(k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.failAfter > 0 && s.writes >= s.failAfter {
		return errors.New("secret backend sentinel")
	}
	if len(v) > 2560 {
		return keyring.ErrSetDataTooBig
	}
	s.values[k] = v
	return nil
}
func (s *memoryStore) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, k)
	return nil
}

type fixture struct {
	server                           *httptest.Server
	challenge, redirect              string
	tokens, refreshes, registrations atomic.Int32
	badPKCE, issuerRequired          bool
	tokenError                       bool
	large                            bool
	openAPI                          bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{issuerRequired: true}
	mux := http.NewServeMux()
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	base := f.server.URL
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/resource"`)
		w.WriteHeader(401)
	})
	mux.HandleFunc("/resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}, "scopes_supported": []string{"read", "write"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		pkce := []string{"S256"}
		if f.badPKCE {
			pkce = []string{"plain"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": pkce, "authorization_response_iss_parameter_supported": f.issuerRequired, "scopes_supported": []string{"read", "write", "offline_access"}})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		f.registrations.Add(1)
		var data map[string]any
		if json.NewDecoder(r.Body).Decode(&data) != nil || data["token_endpoint_auth_method"] != "none" {
			t.Error("invalid public registration")
		}
		data["client_id"] = "test-client"
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(data)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		f.tokens.Add(1)
		_ = r.ParseForm()
		wantResource := base + "/mcp"
		if f.openAPI {
			wantResource = ""
		}
		if r.Form.Get("resource") != wantResource {
			t.Error("unexpected resource indicator")
		}
		if r.Form.Get("client_id") != "test-client" {
			t.Error("wrong client id")
		}
		w.Header().Set("Content-Type", "application/json")
		if f.tokenError {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid_grant","error_description":"secret backend sentinel"}`)
			return
		}
		if r.Form.Get("grant_type") == "refresh_token" {
			f.refreshes.Add(1)
			if r.Form.Get("refresh_token") != "refresh-1" {
				t.Error("wrong refresh token")
			}
			fmt.Fprint(w, `{"access_token":"access-2","refresh_token":"refresh-2","token_type":"Bearer","expires_in":3600}`)
			return
		}
		proof := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(proof[:]) != f.challenge || r.Form.Get("code") != "test-code" || r.Form.Get("redirect_uri") != f.redirect {
			t.Error("code exchange did not bind PKCE/code/redirect")
		}
		access := "access-1"
		if f.large {
			access = strings.Repeat("a", 6000)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": "refresh-1", "token_type": "Bearer", "expires_in": 3600})
	})
	return f
}
func (f *fixture) fetch(t *testing.T, mutate func(*AuthorizationResult)) FetchCode {
	return func(ctx context.Context, raw string) (*AuthorizationResult, error) {
		u, e := url.Parse(raw)
		if e != nil {
			t.Fatal(e)
		}
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("resource") != f.server.URL+"/mcp" || q.Get("scope") != "read offline_access" {
			t.Fatalf("authorization parameters: %s", q.Encode())
		}
		f.challenge = q.Get("code_challenge")
		f.redirect = q.Get("redirect_uri")
		r := &AuthorizationResult{Code: "test-code", State: q.Get("state"), Iss: f.server.URL}
		if mutate != nil {
			mutate(r)
		}
		return r, nil
	}
}
func testManager(t *testing.T, f *fixture) (*Manager, *memoryStore) {
	t.Helper()
	store := &memoryStore{values: map[string]string{}}
	m, e := New(f.server.URL+"/mcp", "test", Config{Scopes: []string{"read"}}, store)
	if e != nil {
		t.Fatal(e)
	}
	m.lockDir = t.TempDir()
	return m, store
}
func requireCode(t *testing.T, e error, code string) {
	t.Helper()
	var f *credentials.Error
	if !errors.As(e, &f) || f.Code != code {
		t.Fatalf("want %s, got %v", code, e)
	}
	if strings.Contains(e.Error(), "sentinel") {
		t.Fatal("secret in diagnostics")
	}
}

func TestLoginRefreshConcurrentPersistenceAndLogout(t *testing.T) {
	f := newFixture(t)
	m, store := testManager(t, f)
	ctx := context.Background()
	d, e := m.Discover(ctx)
	if e != nil || d.Issuer != f.server.URL || f.registrations.Load() != 0 {
		t.Fatalf("read-only discovery: %v", e)
	}
	if e = m.Login(ctx, "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil)); e != nil {
		t.Fatal(e)
	}
	if f.tokens.Load() != 1 {
		t.Fatal("code exchange must happen once")
	}
	s, e := m.Status(ctx)
	if e != nil || s.State != "ready" || !s.Refreshable {
		t.Fatal(s, e)
	}
	old, e := m.load()
	if e != nil {
		t.Fatal(e)
	}
	old.Token.Expiry = time.Now().Add(-time.Hour)
	if e = m.save(old); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other, e := New(m.resource, "test", m.cfg, store)
			if e != nil {
				t.Error(e)
				return
			}
			other.lockDir = m.lockDir
			tok, e := other.Token(ctx)
			if e != nil || tok != "access-2" {
				t.Error("refresh", tok, e)
			}
		}()
	}
	wg.Wait()
	if f.refreshes.Load() != 1 {
		t.Fatalf("refresh count %d", f.refreshes.Load())
	}
	updated, e := m.load()
	if e != nil || updated.Token.RefreshToken != "refresh-2" {
		t.Fatal("rotation not persisted", e)
	}
	if e = m.Logout(ctx); e != nil {
		t.Fatal(e)
	}
	_, e = m.Token(ctx)
	requireCode(t, e, "AUTH_REQUIRED")
	if len(store.values) != 0 {
		t.Fatal("logout retained session chunks")
	}
}
func TestStateAndIssuerFailuresNeverExchange(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*AuthorizationResult)
	}{{"state", func(r *AuthorizationResult) { r.State = "wrong" }}, {"issuer", func(r *AuthorizationResult) { r.Iss = "https://attacker.invalid" }}, {"missing issuer", func(r *AuthorizationResult) { r.Iss = "" }}} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			m, _ := testManager(t, f)
			e := m.Login(context.Background(), "http://127.0.0.1:7332/oauth/callback", f.fetch(t, test.mutate))
			requireCode(t, e, "OAUTH_FAILED")
			if f.tokens.Load() != 0 {
				t.Fatal("exchanged untrusted callback")
			}
		})
	}
}
func TestPKCERequiredAndFailedResponsesRedacted(t *testing.T) {
	f := newFixture(t)
	f.badPKCE = true
	m, _ := testManager(t, f)
	_, e := m.Discover(context.Background())
	requireCode(t, e, "OAUTH_FAILED")
	if f.registrations.Load() != 0 {
		t.Fatal("registered without PKCE")
	}
	f.badPKCE = false
	f.tokenError = true
	e = m.Login(context.Background(), "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil))
	requireCode(t, e, "OAUTH_FAILED")
}
func TestLargeTokensAndFailedWritesPreserveSession(t *testing.T) {
	f := newFixture(t)
	f.large = true
	m, store := testManager(t, f)
	if e := m.Login(context.Background(), "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil)); e != nil {
		t.Fatal(e)
	}
	s, e := m.load()
	if e != nil || len(s.Token.AccessToken) != 6000 {
		t.Fatal("chunked token", e)
	}
	before := len(store.values)
	store.failAfter = store.writes + 2
	s.Token.AccessToken = "new-token"
	if m.save(s) == nil {
		t.Fatal("storage failure ignored")
	}
	old, e := m.load()
	if e != nil || len(old.Token.AccessToken) != 6000 || len(store.values) != before {
		t.Fatal("failed write changed active session", e)
	}
}
func TestNoLoginBeforeStoreWritable(t *testing.T) {
	f := newFixture(t)
	m, store := testManager(t, f)
	store.failAfter = 1
	e := m.Login(context.Background(), "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil))
	requireCode(t, e, "CREDENTIAL_STORE_UNAVAILABLE")
	if f.registrations.Load() != 0 || f.tokens.Load() != 0 {
		t.Fatal("login began before secure storage was ready")
	}
}
func TestBindingAndLockCancellation(t *testing.T) {
	f := newFixture(t)
	m, store := testManager(t, f)
	if e := m.Login(context.Background(), "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil)); e != nil {
		t.Fatal(e)
	}
	changed, e := New(m.resource, "other-project", m.cfg, store)
	if e != nil {
		t.Fatal(e)
	}
	changed.lockDir = m.lockDir
	_, e = changed.Token(context.Background())
	requireCode(t, e, "AUTH_REQUIRED")
	unlock, e := m.lock(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, e = m.Token(ctx)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}

func TestDefaultLockDirectoryFollowsRelocatedCacheRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SKILL_CLI_CACHE_DIR", root)
	m, e := New("https://mcp.example.com/mcp", "test", Config{Scopes: []string{"read"}}, &memoryStore{values: map[string]string{}})
	if e != nil {
		t.Fatal(e)
	}
	unlock, e := m.lock(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	unlock()
	var locks []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e == nil && !d.IsDir() && d.Name() == m.key+".lock" {
			locks = append(locks, path)
		}
		return nil
	})
	if len(locks) != 1 {
		t.Fatal("OAuth lock was not created under the relocated root", locks)
	}
}

// A later process, such as a gateway, must find the session where the login
// left it without any OS keyring: login, refresh rotation and logout all use
// the same file store.
func TestLoginRefreshAndLogoutThroughFileStore(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	store := credentials.FileStore{Dir: filepath.Join(dir, "settings", "secrets")}
	config := Config{Scopes: []string{"read"}}
	login, e := New(f.server.URL+"/mcp", "test", config, store)
	if e != nil {
		t.Fatal(e)
	}
	login.lockDir = filepath.Join(dir, "oauth-locks")
	ctx := context.Background()
	if e = login.Login(ctx, "http://127.0.0.1:7332/oauth/callback", f.fetch(t, nil)); e != nil {
		t.Fatal(e)
	}
	later, e := New(f.server.URL+"/mcp", "test", config, store)
	if e != nil {
		t.Fatal(e)
	}
	later.lockDir = login.lockDir
	if status, e := later.Status(ctx); e != nil || status.State != "ready" || !status.Refreshable {
		t.Fatal("a second process did not find the stored session", status, e)
	}
	expired, e := later.load()
	if e != nil {
		t.Fatal(e)
	}
	expired.Token.Expiry = time.Now().Add(-time.Hour)
	if e = later.save(expired); e != nil {
		t.Fatal(e)
	}
	if token, e := later.Token(ctx); e != nil || token != "access-2" || f.refreshes.Load() != 1 {
		t.Fatal("refresh through the file store failed", token, e)
	}
	rotated, e := login.load()
	if e != nil || rotated.Token.RefreshToken != "refresh-2" {
		t.Fatal("rotated refresh token was not persisted", e)
	}
	if e = later.Logout(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = login.Token(ctx); e == nil {
		t.Fatal("logout left a usable session behind")
	}
	if entries, e := os.ReadDir(store.Dir); e != nil || len(entries) != 0 {
		t.Fatal("logout left session files behind", entries, e)
	}
}
