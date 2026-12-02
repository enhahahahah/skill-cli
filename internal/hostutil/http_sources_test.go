package hostutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplicitHTTPSourceAddressesAndDerivedDestinations(t *testing.T) {
	for _, source := range []string{"http://service.internal:8080/config.json", "http://10.2.3.4:9080/spec.yaml", "http://[::1]:8765/spec.json", "https://api.example:9443/spec.json"} {
		if e := RemoteURL(source); e != nil {
			t.Fatal(source, e)
		}
		origin, e := SourceOrigin(source)
		if e != nil {
			t.Fatal(e)
		}
		if e = ValidateSourceBinding(origin, SourceBinding{Header: "Authorization", Env: "SOURCE_HTTP_TEST"}); e != nil {
			t.Fatal(e)
		}
		if e = CatalogDestination(origin+"/api?q=x", source); e != nil {
			t.Fatal("same explicit origin refused", e)
		}
	}
	for _, target := range []string{"http://public.example/api", "https://public.example/api"} {
		if e := CatalogDestination(target, "http://source.example/config"); e != nil {
			t.Fatal(e)
		}
	}
	if CatalogDestination("http://10.2.3.5/api", "http://10.2.3.4/config") == nil {
		t.Fatal("downloaded config chose an unselected private origin")
	}
}

func TestHTTPSourceCredentialsStayOnDownloadOrigin(t *testing.T) {
	t.Setenv("SOURCE_HTTP_TEST", "synthetic-source")
	var downloads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-source" {
			t.Error("source auth missing")
		}
		downloads++
		fmt.Fprint(w, "spec")
	}))
	defer server.Close()
	source := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	access, e := NewSourceAccess(map[string]SourceBinding{source: {Header: "Authorization", Env: "SOURCE_HTTP_TEST"}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx := WithSourceAccess(context.Background(), access)
	if _, e = FetchSource(ctx, source+"/spec.json", 100, source+"/config.json"); e != nil {
		t.Fatal(e)
	}
	if downloads != 1 {
		t.Fatal(downloads)
	}
	// A different explicit spec origin may be reached, but cannot inherit the
	// original origin's locally bound credential.
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credential crossed source origin")
		}
		fmt.Fprint(w, "other")
	}))
	defer foreign.Close()
	if _, e = FetchSource(ctx, foreign.URL+"/spec", 100, server.URL+"/config"); e != nil {
		t.Fatal(e)
	}
}
