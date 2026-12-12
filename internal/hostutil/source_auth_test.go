package hostutil

import (
	"context"
	"github.com/wolvever/skill-cli/internal/credentials"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceBindingsRotationRedirectAndTransitiveOrigin(t *testing.T) {
	t.Setenv("SOURCE_TEST_A", "first-token")
	t.Setenv("SOURCE_TEST_B", "second-token")
	var gotA, gotB atomic.Value
	gotA.Store("")
	gotB.Store("")
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotB.Store(r.Header.Get("Authorization"))
		io.WriteString(w, `{}`)
	}))
	defer b.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotA.Store(r.Header.Get("Authorization"))
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, b.URL, http.StatusFound)
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer a.Close()
	bindings := map[string]SourceBinding{a.URL: {Header: "Authorization", Env: "SOURCE_TEST_A"}, b.URL: {Header: "Authorization", Env: "SOURCE_TEST_B"}}
	access, e := NewSourceAccess(bindings, nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx := WithSourceAccess(context.Background(), access)
	bindings[a.URL] = SourceBinding{Header: "Authorization", Env: "INVALID_MUTATION"}
	if _, e = Fetch(ctx, a.URL+"/config", 1024); e != nil || gotA.Load().(string) != "Bearer first-token" {
		t.Fatal(gotA.Load(), e)
	}
	t.Setenv("SOURCE_TEST_A", "rotated-token")
	if _, e = Fetch(ctx, a.URL+"/config", 1024); e != nil || gotA.Load().(string) != "Bearer rotated-token" {
		t.Fatal(gotA.Load(), e)
	}
	if _, e = Fetch(ctx, a.URL+"/redirect", 1024); e == nil || gotB.Load().(string) != "" {
		t.Fatal("redirect leaked credentials", gotB, e)
	}
	if _, e = FetchSource(ctx, b.URL+"/spec", 1024, a.URL+"/config"); e != nil || gotB.Load().(string) != "" {
		t.Fatal("tainted document selected another source secret", gotB, e)
	}
	if _, e = FetchSource(ctx, a.URL+"/spec", 1024, a.URL+"/config"); e != nil || gotA.Load().(string) != "Bearer rotated-token" {
		t.Fatal("same-origin binding lost", gotA, e)
	}
	if _, e = Fetch(ctx, b.URL+"/spec", 1024); e != nil || gotB.Load().(string) != "Bearer second-token" {
		t.Fatal("explicit trusted source binding lost", gotB, e)
	}
	t.Setenv("SOURCE_TEST_A", "bad\r\nheader")
	if _, e = Fetch(ctx, a.URL, 1024); e == nil || strings.Contains(e.Error(), "bad") {
		t.Fatal("invalid secret leaked", e)
	}
}
func TestSourceBindingValidation(t *testing.T) {
	for _, b := range []SourceBinding{{Header: "Authorization"}, {Header: "Authorization", Env: "ENV", Keyring: "key"}, {Header: "Host", Env: "ENV"}, {Header: "Cookie", Keyring: "key"}, {Header: "X\nHeader", Env: "ENV"}, {Header: "Authorization", Env: "bad-name"}} {
		if _, e := NewSourceAccess(map[string]SourceBinding{"https://example.com": b}, credentials.OSStore{}); e == nil {
			t.Fatal("invalid binding accepted", b)
		}
	}
	for _, origin := range []string{"https://user:secret@example.com", "https://example.com/a", "https://example.com?token=x", "ftp://example.com"} {
		if _, e := NewSourceAccess(map[string]SourceBinding{origin: {Header: "X-Api-Key", Env: "ENV"}}, nil); e == nil {
			t.Fatal("invalid origin accepted", origin)
		}
	}
}
func TestSourceAccessCatalogPrefix(t *testing.T) {
	base := "https://catalog.example:8443/api/v1/skill-configs/"
	access, err := (*SourceAccess)(nil).WithCatalogPrefix(base)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]bool{
		"https://catalog.example:8443/api/v1/skill-configs":                 true,
		"https://catalog.example:8443/api/v1/skill-configs/kling":           true,
		"https://catalog.example:8443/api/v1/skill-configs/kling/p/openapi": true,
		"https://CATALOG.example:8443/api/v1/skill-configs/kling":           true,
		"https://catalog.example:8443/api/v1/skill-configs-other/x":         false,
		"https://catalog.example:8443/api/v1/x":                             false,
		"https://catalog.example/api/v1/skill-configs/kling":                false,
		"http://catalog.example:8443/api/v1/skill-configs/kling":            false,
		"https://other.example/api/v1/skill-configs/kling":                  false,
		"https://catalog.example:8443/api/v1/skill-configs/kling?q=1":       false,
		"https://user@catalog.example:8443/api/v1/skill-configs":            false,
		"file:///api/v1/skill-configs":                                      false,
		"https://catalog.example:8443/api/v1/skill-configs/../other/x":      false,
		"https://catalog.example:8443/api/v1/skill-configs/./kling":         true,
	} {
		if got := access.UnderCatalogPrefix(raw); got != want {
			t.Errorf("UnderCatalogPrefix(%q) = %v, want %v", raw, got, want)
		}
	}

	// An origin-only catalog address covers every path on that origin.
	origin, err := (*SourceAccess)(nil).WithCatalogPrefix("https://catalog.example:8443")
	if err != nil {
		t.Fatal(err)
	}
	if !origin.UnderCatalogPrefix("https://catalog.example:8443/anything") || origin.UnderCatalogPrefix("https://catalog.example/anything") {
		t.Fatal("origin-only catalog prefix does not follow the origin")
	}

	for _, bad := range []string{"", "ftp://catalog.example", "https://catalog.example?x=1", "https://catalog.example#f", "https://u:p@catalog.example", "catalog.example"} {
		if _, err := (*SourceAccess)(nil).WithCatalogPrefix(bad); err == nil {
			t.Errorf("accepted invalid catalog address %q", bad)
		}
	}

	var none *SourceAccess
	if none.UnderCatalogPrefix(base+"kling") || (&SourceAccess{}).UnderCatalogPrefix(base+"kling") {
		t.Fatal("a source access without a catalog address trusted a configuration")
	}
	// Binding a catalog address keeps the existing source bindings.
	plain, err := NewSourceAccess(map[string]SourceBinding{"https://a.example": {Header: "Authorization", Env: "A_TOKEN"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := plain.WithCatalogPrefix(base)
	if err != nil {
		t.Fatal(err)
	}
	if !HasSourceBinding(WithSourceAccess(t.Context(), bound), "https://a.example/x") || plain.UnderCatalogPrefix(base+"kling") {
		t.Fatal("WithCatalogPrefix lost bindings or changed the receiver")
	}
}
