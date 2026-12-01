package oauthclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type extensionFixture struct {
	server         *httptest.Server
	method         string
	secret         atomic.Value
	polls, revokes atomic.Int32
	revokeError    atomic.Bool
	deviceInterval atomic.Int64
}

func newExtensionFixture(t *testing.T, method string) *extensionFixture {
	t.Helper()
	f := &extensionFixture{method: method}
	f.secret.Store("client-secret-1")
	f.deviceInterval.Store(1)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := f.server.URL
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/resource"`)
			w.WriteHeader(401)
		case "/resource":
			fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, base+"/mcp", base)
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "device_authorization_endpoint": base + "/device", "revocation_endpoint": base + "/revoke", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none", "client_secret_basic", "client_secret_post"}, "revocation_endpoint_auth_methods_supported": []string{"none", "client_secret_basic", "client_secret_post"}})
		case "/device", "/token", "/revoke":
			_ = r.ParseForm()
			if method == "client_secret_basic" {
				id, s, ok := r.BasicAuth()
				if !ok || id != "client" || s != f.secret.Load().(string) || r.Form.Get("client_secret") != "" {
					t.Error("invalid basic client authentication")
				}
			} else if method == "client_secret_post" {
				if r.Form.Get("client_secret") != f.secret.Load().(string) || r.Form.Get("client_id") != "client" || r.Header.Get("Authorization") != "" {
					t.Error("invalid post client authentication")
				}
			}
			if r.URL.Path == "/device" {
				fmt.Fprintf(w, `{"device_code":"hidden-device-code","user_code":"ABCD-EFGH","verification_uri":%q,"expires_in":60,"interval":%d}`, base+"/verify", f.deviceInterval.Load())
				return
			}
			if r.URL.Path == "/revoke" {
				f.revokes.Add(1)
				if r.Form.Get("token") == "" || r.Form.Get("token_type_hint") == "" {
					t.Error("missing revocation token")
				}
				if f.revokeError.Load() {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":"secret-upstream-sentinel"}`)
				}
				return
			}
			if r.Form.Get("resource") != base+"/mcp" {
				t.Error("missing resource binding")
			}
			if r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
				if r.Form.Get("device_code") != "hidden-device-code" {
					t.Error("missing device code")
				}
				n := f.polls.Add(1)
				if n <= 2 {
					w.WriteHeader(400)
					code := "authorization_pending"
					if n == 2 {
						code = "slow_down"
					}
					fmt.Fprintf(w, `{"error":%q}`, code)
					return
				}
			}
			fmt.Fprint(w, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}
func extensionManager(t *testing.T, f *extensionFixture) (*Manager, *memoryStore) {
	t.Helper()
	cfg := Config{ClientID: "client", RedirectURL: "http://127.0.0.1:9981/callback"}
	if f.method != "none" {
		cfg.ClientSecretCredential = "test-client-secret"
		cfg.TokenEndpointAuthMethod = f.method
	}
	store := &memoryStore{values: map[string]string{"test-client-secret": "client-secret-1"}}
	m, e := New(f.server.URL+"/mcp", "extension", cfg, store)
	if e != nil {
		t.Fatal(e)
	}
	m.lockDir = t.TempDir()
	return m, store
}
func extensionLogin(t *testing.T, m *Manager) {
	t.Helper()
	e := m.Login(context.Background(), m.cfg.RedirectURL, func(ctx context.Context, raw string) (*AuthorizationResult, error) {
		u, _ := url.Parse(raw)
		if u.Query().Get("code_challenge_method") != "S256" {
			t.Error("missing PKCE")
		}
		return &AuthorizationResult{Code: "code", State: u.Query().Get("state"), Iss: strings.TrimSuffix(m.resource, "/mcp")}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
func TestConfidentialClientsRefreshAndRevocation(t *testing.T) {
	for _, method := range []string{"client_secret_basic", "client_secret_post"} {
		t.Run(method, func(t *testing.T) {
			f := newExtensionFixture(t, method)
			m, store := extensionManager(t, f)
			extensionLogin(t, m)
			s, e := m.load()
			if e != nil || s.OAuth.ClientSecret != "" {
				t.Fatalf("secret duplicated in session: %v", e)
			}
			s.Token.Expiry = time.Now().Add(-time.Hour)
			if e = m.save(s); e != nil {
				t.Fatal(e)
			}
			_ = store.Set("test-client-secret", "rotated-secret")
			f.secret.Store("rotated-secret")
			if token, e := m.Token(context.Background()); e != nil || token != "new-access" {
				t.Fatal(token, e)
			}
			f.revokeError.Store(true)
			if e = m.RevokeLogout(context.Background()); e == nil || strings.Contains(e.Error(), "sentinel") {
				t.Fatal(e)
			}
			if _, e = m.load(); e != nil {
				t.Fatal("revocation failure removed local session", e)
			}
			f.revokeError.Store(false)
			before := f.revokes.Load()
			if e = m.RevokeLogout(context.Background()); e != nil {
				t.Fatal(e)
			}
			if f.revokes.Load() != before+2 {
				t.Fatal("must revoke refresh and access token")
			}
			if s, e := m.Status(context.Background()); e != nil || s.State != "logged_out" {
				t.Fatal(s, e)
			}
			if value, e := store.Get("test-client-secret"); e != nil || value != "rotated-secret" {
				t.Fatal("logout deleted client registration secret")
			}
		})
	}
}
func TestDeviceLoginPendingSlowDownAndCancellation(t *testing.T) {
	f := newExtensionFixture(t, "none")
	m, _ := extensionManager(t, f)
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e := m.LoginDevice(ctx, func(uri, code string) error {
		if uri != f.server.URL+"/verify" || code != "ABCD-EFGH" {
			t.Fatal(uri, code)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if f.polls.Load() != 3 || time.Since(start) < 8*time.Second {
		t.Fatal("polling ignored pending/slow_down", time.Since(start))
	}
	if token, e := m.Token(ctx); e != nil || token != "new-access" {
		t.Fatal(token, e)
	}
	before := f.polls.Load()
	cancelled, stop := context.WithCancel(context.Background())
	e = m.LoginDevice(cancelled, func(string, string) error { stop(); return nil })
	if e != context.Canceled || f.polls.Load() != before {
		t.Fatal("device cancellation not honored", e)
	}
	f.deviceInterval.Store(-1)
	if e = m.LoginDevice(context.Background(), func(string, string) error { t.Fatal("invalid response displayed"); return nil }); e == nil {
		t.Fatal("negative interval accepted")
	}
}
func TestOAuthExtensionsConfigValidation(t *testing.T) {
	for _, cfg := range []Config{{ClientSecretCredential: "secret"}, {ClientID: "client", RedirectURL: "http://127.0.0.1:123/cb", ClientSecretCredential: "secret", TokenEndpointAuthMethod: "auto"}, {TokenEndpointAuthMethod: "client_secret_basic"}} {
		if e := Validate("https://example.com/mcp", cfg); e == nil {
			t.Fatal("invalid confidential configuration accepted")
		}
	}
	f := newExtensionFixture(t, "none")
	m, _ := extensionManager(t, f)
	if e := m.Logout(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.revokes.Load() != 0 {
		t.Fatal("local logout revoked remote state")
	}
	if e := validToken(&oauth2.Token{AccessToken: "x", TokenType: "Bearer"}); e != nil {
		t.Fatal(e)
	}
}
