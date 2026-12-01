package oauthclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewDeviceCancellationDoesNotPersistCodesOrTokens(t *testing.T) {
	f := newExtensionFixture(t, "none")
	m, store := extensionManager(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	displayed := false
	err := m.LoginDevice(ctx, func(uri, code string) error {
		displayed = true
		if strings.Contains(uri, "hidden-device-code") || code == "hidden-device-code" {
			t.Fatal("device secret exposed as consent code")
		}
		cancel()
		return nil
	})
	if !displayed || !errors.Is(err, context.Canceled) || f.polls.Load() != 0 {
		t.Fatalf("cancel=%v polls=%d display=%v", err, f.polls.Load(), displayed)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for key, value := range store.values {
		if key == m.key || strings.Contains(value, "hidden-device-code") || strings.Contains(value, "ABCD-EFGH") {
			t.Fatal("cancelled login persisted device state")
		}
	}
}

func TestReviewDeviceDefaultPollingWaitsFiveSeconds(t *testing.T) {
	f := newExtensionFixture(t, "none")
	f.deviceInterval.Store(0)
	m, _ := extensionManager(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	err := m.LoginDevice(ctx, func(string, string) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) || f.polls.Load() != 0 {
		t.Fatalf("default interval polled too early: polls=%d err=%v", f.polls.Load(), err)
	}
}

func TestReviewRevocationPartialFailureRetainsExactSession(t *testing.T) {
	f := newExtensionFixture(t, "client_secret_post")
	original := f.server.Config.Handler
	var attempts atomic.Int32
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/revoke" && attempts.Add(1) == 2 {
			w.WriteHeader(503)
			fmt.Fprint(w, "client-secret-1 upstream-access-token-sentinel")
			return
		}
		original.ServeHTTP(w, r)
	})
	m, store := extensionManager(t, f)
	extensionLogin(t, m)
	before, err := store.Get(m.key)
	if err != nil {
		t.Fatal(err)
	}
	err = m.RevokeLogout(context.Background())
	if err == nil || strings.Contains(err.Error(), "client-secret-1") || strings.Contains(err.Error(), "sentinel") {
		t.Fatal("partial failure unreported or leaked", err)
	}
	after, e := store.Get(m.key)
	if e != nil || before != after || attempts.Load() != 2 {
		t.Fatal("partial revocation removed/changed local session", e, attempts.Load())
	}
	if err = m.RevokeLogout(context.Background()); err != nil {
		t.Fatal("explicit retry failed", err)
	}
	if status, e := m.Status(context.Background()); e != nil || status.State != "logged_out" {
		t.Fatal(status, e)
	}
	if secret, e := store.Get("test-client-secret"); e != nil || secret != "client-secret-1" {
		t.Fatal("registration secret removed", e)
	}
}

func TestReviewDeviceEndpointRedirectNeverForwardsSecret(t *testing.T) {
	f := newExtensionFixture(t, "client_secret_post")
	var stolen atomic.Int32
	f.server.Config.Handler = wrapReviewDevice(f.server.Config.Handler, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/device" {
			http.Redirect(w, r, f.server.URL+"/steal", http.StatusTemporaryRedirect)
			return
		}
		stolen.Add(1)
		w.WriteHeader(200)
	})
	m, _ := extensionManager(t, f)
	err := m.LoginDevice(context.Background(), func(string, string) error { t.Fatal("redirected device response displayed"); return nil })
	if err == nil || stolen.Load() != 0 {
		t.Fatal("redirect followed", stolen.Load(), err)
	}
}
func wrapReviewDevice(next http.Handler, special http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/device" || r.URL.Path == "/steal" {
			special(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func TestReviewConfidentialDeviceStoresNoDuplicateClientSecret(t *testing.T) {
	for _, method := range []string{"client_secret_basic", "client_secret_post"} {
		t.Run(method, func(t *testing.T) {
			f := newExtensionFixture(t, method)
			f.polls.Store(2)
			m, store := extensionManager(t, f)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := m.LoginDevice(ctx, func(string, string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			session, err := m.load()
			if err != nil || session.OAuth.ClientSecret != "" {
				t.Fatal("secret duplicated in session", err)
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			for key, value := range store.values {
				if key == "test-client-secret" {
					continue
				}
				for _, secret := range []string{"client-secret-1", "hidden-device-code", "ABCD-EFGH"} {
					if strings.Contains(value, secret) {
						t.Fatal("temporary OAuth secret copied into persisted session", key)
					}
				}
			}
		})
	}
}

func TestReviewDeviceOnlyMetadataKeepsBrowserPKCEBoundary(t *testing.T) {
	f := newExtensionFixture(t, "none")
	f.polls.Store(2)
	original := f.server.Config.Handler
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"issuer":%q,"token_endpoint":%q,"device_authorization_endpoint":%q}`, f.server.URL, f.server.URL+"/token", f.server.URL+"/device")
			return
		}
		original.ServeHTTP(w, r)
	})
	m, _ := extensionManager(t, f)
	if d, err := m.Discover(context.Background()); err != nil || d.DeviceAuthorizationEndpoint == "" {
		t.Fatal("valid device-only issuer rejected", err)
	}
	if err := m.Login(context.Background(), m.cfg.RedirectURL, func(context.Context, string) (*AuthorizationResult, error) {
		t.Fatal("browser flow bypassed PKCE requirements")
		return nil, nil
	}); err == nil {
		t.Fatal("browser login allowed without PKCE metadata")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := m.LoginDevice(ctx, func(string, string) error { return nil }); err != nil {
		t.Fatal("device-only login failed", err)
	}
}

func TestReviewDeviceMetadataValidationBeforeConsent(t *testing.T) {
	for _, kind := range []string{"media", "issuer", "endpoint"} {
		t.Run(kind, func(t *testing.T) {
			f := newExtensionFixture(t, "none")
			original := f.server.Config.Handler
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/.well-known/oauth-authorization-server" {
					media, issuer, device := "application/json", f.server.URL, f.server.URL+"/device"
					switch kind {
					case "media":
						media = "text/html"
					case "issuer":
						issuer += "/wrong"
					case "endpoint":
						device = "https://user:secret@example.com/device"
					}
					w.Header().Set("Content-Type", media)
					fmt.Fprintf(w, `{"issuer":%q,"token_endpoint":%q,"device_authorization_endpoint":%q}`, issuer, f.server.URL+"/token", device)
					return
				}
				original.ServeHTTP(w, r)
			})
			m, _ := extensionManager(t, f)
			if err := m.LoginDevice(context.Background(), func(string, string) error { t.Fatal("unsafe metadata reached consent display"); return nil }); err == nil {
				t.Fatal("invalid device metadata accepted")
			}
			if f.polls.Load() != 0 {
				t.Fatal("unsafe metadata reached token polling")
			}
		})
	}
}

func TestReviewDeviceCodeControlsAndExpiry(t *testing.T) {
	for _, kind := range []string{"control", "expiry"} {
		t.Run(kind, func(t *testing.T) {
			f := newExtensionFixture(t, "none")
			original := f.server.Config.Handler
			f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/device" {
					w.Header().Set("Content-Type", "application/json")
					user, expires := "ABCD", 60
					if kind == "control" {
						user = "AB\bCD"
					} else {
						expires = 1
					}
					fmt.Fprintf(w, `{"device_code":"secret-code","user_code":%q,"verification_uri":%q,"expires_in":%d,"interval":1}`, user, f.server.URL+"/verify", expires)
					return
				}
				original.ServeHTTP(w, r)
			})
			m, _ := extensionManager(t, f)
			start := time.Now()
			err := m.LoginDevice(context.Background(), func(string, string) error {
				if kind == "control" {
					t.Fatal("terminal control characters displayed")
				}
				time.Sleep(1200 * time.Millisecond)
				return nil
			})
			if err == nil || f.polls.Load() != 0 {
				t.Fatal("invalid/expired device authorization polled", err, f.polls.Load())
			}
			if kind == "expiry" && time.Since(start) > 1800*time.Millisecond {
				t.Fatal("device expiry was restarted after consent display", time.Since(start))
			}
		})
	}
}
