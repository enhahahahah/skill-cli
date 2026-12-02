package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/credentials"
)

func TestServersOriginChangeInvalidatesGuardAndKeepsBusinessAuthSeparate(t *testing.T) {
	var calls atomic.Int32
	newAPI := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Header.Get("Authorization") != "Bearer business-only" {
				t.Error("business authentication missing")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"value":1}`)
		}))
	}
	first, second := newAPI(), newAPI()
	defer first.Close()
	defer second.Close()
	file := filepath.Join(t.TempDir(), "api.json")
	write := func(target string) {
		t.Helper()
		body := fmt.Sprintf(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"servers":[{"url":%q}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`, target)
		if e := os.WriteFile(file, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(first.URL)
	r := New(Config{Providers: map[string]ProviderConfig{"image": {Type: "openapi", Spec: file, Headers: map[string]string{"Authorization": "Bearer business-only"}}}}, 1<<20)
	defer r.Close()
	plan, e := r.Execute(context.Background(), Request{Action: "plan", Target: "image.read"})
	if e != nil {
		t.Fatal(e)
	}
	write(second.URL)
	_, e = r.Execute(context.Background(), Request{Action: "call", Target: "image.read", ExpectedContract: plan.(CallPlan).ContractHash})
	code, _ := ErrorDetails(e)
	if code != "CONTRACT_CHANGED" || calls.Load() != 0 {
		t.Fatal("changed servers bypassed guard", e, calls.Load())
	}
	if _, e = r.Execute(context.Background(), Request{Action: "call", Target: "image.read"}); e != nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
}

func TestKeyringBusinessBindingOnHTTPDomainResolvedFromServers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer keyring-business-only" {
			t.Error("keyring business binding missing")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "api.json")
	origin := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	data := fmt.Sprintf(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"servers":[{"url":%q}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`, origin)
	os.WriteFile(file, []byte(data), 0600)
	cfg := Config{Providers: map[string]ProviderConfig{"image": {Type: "openapi", Spec: file, Headers: map[string]string{"Authorization": "Bearer ${keyring:work}"}}}}
	r := NewWithCredentials(cfg, 1<<20, credentials.New(nil, &credentialFixture{token: "keyring-business-only"}))
	defer r.Close()
	if _, err := r.Execute(context.Background(), Request{Action: "call", Target: "image.read"}); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestUsableServerSelectionAndVariableDefaults(t *testing.T) {
	file := filepath.Join(t.TempDir(), "api.json")
	os.WriteFile(file, []byte(`{"openapi":"3.0.3","info":{"title":"fixture","version":"1"},"servers":[{"url":"ftp://invalid"},{"url":"http://{host}:{port}/v1","variables":{"host":{"default":"service.internal"},"port":{"default":"8089"}}}],"paths":{}}`), 0600)
	p, e := newOpenAPI(context.Background(), ProviderConfig{Type: "openapi", Spec: file}, 1<<20)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	if p.(*openAPIProvider).cfg.URL != "http://service.internal:8089/v1" {
		t.Fatal(p)
	}
}
