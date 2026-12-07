package oauthclient

import (
	"context"
	"net/url"
	"testing"
	"time"
)

func TestOpenAPIPinnedIssuerLoginAndRefresh(t *testing.T) {
	f := newFixture(t)
	f.openAPI = true
	store := &memoryStore{values: map[string]string{}}
	ctx := context.Background()
	redirect := "http://127.0.0.1:7332/oauth/callback"
	cfg := Config{Issuer: f.server.URL, ClientID: "test-client", RedirectURL: redirect, Scopes: []string{"read"}}
	resource := f.server.URL + "/orders"
	m, err := NewOpenAPI(resource, "test", cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	m.lockDir = t.TempDir()
	err = m.Login(ctx, redirect, func(_ context.Context, raw string) (*AuthorizationResult, error) {
		u, parseErr := url.Parse(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		q := u.Query()
		if u.Path != "/authorize" || q.Has("resource") || q.Get("scope") != "read offline_access" || q.Get("code_challenge_method") != "S256" {
			t.Fatalf("unexpected authorization parameters: %v", q)
		}
		f.challenge, f.redirect = q.Get("code_challenge"), q.Get("redirect_uri")
		return &AuthorizationResult{Code: "test-code", State: q.Get("state"), Iss: f.server.URL}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.registrations.Load() != 0 || f.tokens.Load() != 1 {
		t.Fatal("expected a registered client and one token exchange")
	}
	s, err := m.load()
	if err != nil {
		t.Fatal(err)
	}
	s.Token.Expiry = time.Now().Add(-time.Minute)
	if err = m.save(s); err != nil {
		t.Fatal(err)
	}
	other, err := NewOpenAPI(resource, "test", cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	other.lockDir = m.lockDir
	if value, err := other.Token(ctx); err != nil || value != "access-2" {
		t.Fatalf("refresh failed: %v", err)
	}
	updated, err := m.load()
	if err != nil || updated.Token.RefreshToken != "refresh-2" || f.refreshes.Load() != 1 {
		t.Fatalf("refresh token rotation was not saved: %v", err)
	}
}
