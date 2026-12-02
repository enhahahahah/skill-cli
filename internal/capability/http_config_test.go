package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wolvever/skill-cli/internal/hostutil"
)

func TestHTTPDomainConfigRelativeSpecAndIndependentBusinessAuth(t *testing.T) {
	t.Setenv("SOURCE_BOUND_TOKEN", "source-fixture")
	var downloaded, invoked int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dir/config.json":
			if r.Header.Get("Authorization") != "Bearer source-fixture" {
				t.Error("configuration credential missing")
			}
			downloaded++
			fmt.Fprint(w, `{"providers":{"image":{"type":"openapi","spec":"../defs/api.json","headers":{"Authorization":"Bearer business-fixture"}}}}`)
		case "/defs/api.json":
			if r.Header.Get("Authorization") != "Bearer source-fixture" {
				t.Error("spec credential missing")
			}
			downloaded++
			fmt.Fprint(w, `{"openapi":"3.0.3","info":{"title":"image","version":"1"},"servers":[{"url":"/business"}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`)
		case "/business/read":
			if r.Header.Get("Authorization") != "Bearer business-fixture" {
				t.Error("business used download credential", r.Header.Get("Authorization"))
			}
			invoked++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"value":1}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	origin := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	access, e := hostutil.NewSourceAccess(map[string]hostutil.SourceBinding{origin: {Header: "Authorization", Env: "SOURCE_BOUND_TOKEN"}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx := hostutil.WithSourceAccess(context.Background(), access)
	cfg, e := LoadConfigContext(ctx, origin+"/dir/config.json")
	if e != nil {
		t.Fatal(e)
	}
	if cfg.Providers["image"].Spec != origin+"/defs/api.json" {
		t.Fatal(cfg)
	}
	runtime := New(cfg, 1<<20)
	defer runtime.Close()
	if _, e = runtime.Execute(ctx, Request{Action: "call", Target: "image.read"}); e != nil {
		t.Fatal(e)
	}
	if downloaded != 2 || invoked != 1 {
		t.Fatal(downloaded, invoked)
	}
}
