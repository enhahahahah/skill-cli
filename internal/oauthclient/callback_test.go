package oauthclient

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCallbackIgnoresWrongStateAndHost(t *testing.T) {
	r, e := NewCallback("")
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, e := r.Fetch(func(string) error {
		for _, test := range []struct{ path, host string }{{"?state=wrong&code=x", ""}, {"?state=expected&code=x", "evil.invalid"}, {"?state=expected&state=expected&code=x", ""}} {
			req, _ := http.NewRequest("GET", r.URL+test.path, nil)
			if test.host != "" {
				req.Host = test.host
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != 400 {
				t.Fatal("invalid callback accepted")
			}
		}
		resp, err := http.Get(r.URL + "?state=expected&code=good&iss=" + url.QueryEscape("https://issuer.example"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || strings.Contains(string(b), "good") || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("unsafe callback response")
		}
		return nil
	})(ctx, "https://issuer.example/authorize?state=expected")
	if e != nil || result.Code != "good" || result.Iss != "https://issuer.example" {
		t.Fatal(result, e)
	}
}
func TestCallbackDenialAndTimeout(t *testing.T) {
	r, e := NewCallback("")
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	_, e = r.Fetch(func(string) error {
		resp, err := http.Get(r.URL + "?state=expected&error=access_denied&error_description=secret")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return nil
	})(context.Background(), "https://issuer.example/?state=expected")
	if e == nil || strings.Contains(e.Error(), "secret") {
		t.Fatal("denial not redacted", e)
	}
	other, e := NewCallback("")
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, e = other.Fetch(func(string) error { return nil })(ctx, "https://issuer.example/?state=expected")
	if e != context.DeadlineExceeded {
		t.Fatal(e)
	}
}
func TestOAuthConfigurationAndPrivateDestinations(t *testing.T) {
	for _, c := range []Config{{ClientID: "client"}, {RedirectURL: "http://localhost:7332/callback"}, {RedirectURL: "https://example.com/callback"}, {RedirectURL: "http://127.0.0.1:7332/callback?x=1"}, {Scopes: []string{"read write"}}, {ClientID: "x", ClientIDMetadataURL: "https://example.com/client.json"}} {
		if Validate("https://mcp.example.com/mcp", c) == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	h := newHTTPClient(false)
	defer h.CloseIdleConnections()
	for _, target := range []string{"http://127.0.0.1:1234/token", "https://127.0.0.1:1234/token", "https://169.254.169.254/latest/meta-data/"} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", target, nil)
		_, e := h.Do(req)
		cancel()
		if e == nil {
			t.Fatal("private destination accepted")
		}
	}
}
