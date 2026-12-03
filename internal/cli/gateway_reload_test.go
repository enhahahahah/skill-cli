package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

const reloadTestToken = "invoke-token-01234567890123456789"
const reloadTestAdmin = "admin-token-98765432109876543210"

func reloadRequest(handler http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "http://127.0.0.1:7331/v1/admin/reload", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	return out
}

func TestGatewayReloadAtomicSwapDrainsOldRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"from":"A"}`)
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"from":"B"}`) }))
	defer b.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	config := func(url string) capability.Config {
		return capability.Config{Providers: map[string]capability.ProviderConfig{"rest": {Type: "http", URL: url}}}
	}
	write := func(url string) {
		raw, _ := json.Marshal(config(url))
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(a.URL)
	o := &options{configExplicit: true, timeout: time.Second * 3, maxBytes: 1 << 20}
	holder := newGatewayRuntime(newRuntime(config(a.URL), o))
	defer holder.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	old := holder.current
	handler := reloadableGatewayHandler(holder, o, reloadTestToken, reloadTestAdmin, "127.0.0.1:7331", path)
	done := make(chan error, 1)
	go func() {
		_, err := holder.Execute(context.Background(), capability.Request{Action: "request", Target: "rest", Method: "GET", Path: "/"})
		done <- err
	}()
	<-started
	write(b.URL)
	response := reloadRequest(handler, reloadTestAdmin, "{}")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	select {
	case <-old.done:
		t.Fatal("old runtime closed during in-flight request")
	default:
	}
	result, err := holder.Execute(context.Background(), capability.Request{Action: "request", Target: "rest", Method: "GET", Path: "/"})
	raw, _ := json.Marshal(result)
	if err != nil || !bytes.Contains(raw, []byte(`\"B\"`)) && !bytes.Contains(raw, []byte(`"B"`)) {
		t.Fatal("new request did not use B", string(raw), err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.done:
	case <-time.After(time.Second):
		t.Fatal("old runtime not closed after draining")
	}
	current := holder.current
	if err := os.WriteFile(path, []byte(`{"providers":{"bad":{"type":"mcp"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	response = reloadRequest(handler, reloadTestAdmin, "{}")
	if response.Code != 422 || holder.current != current {
		t.Fatal("invalid candidate replaced active runtime", response.Code)
	}
}

func TestGatewayReloadAuthenticationAndSourceBoundary(t *testing.T) {
	o := &options{configExplicit: true, timeout: time.Second, maxBytes: 1 << 20}
	holder := newGatewayRuntime(newRuntime(capability.Config{}, o))
	defer holder.Close()
	// A nonexistent pinned source proves all request validation precedes loading.
	handler := reloadableGatewayHandler(holder, o, reloadTestToken, reloadTestAdmin, "127.0.0.1:7331", filepath.Join(t.TempDir(), "missing.json"))
	for _, tc := range []struct {
		token, body string
		status      int
	}{
		{reloadTestToken, "{}", 401}, {"", "{}", 401}, {reloadTestAdmin, `{"config":"other.json"}`, 400},
		{reloadTestAdmin, "null", 400}, {reloadTestAdmin, "{} {}", 400}, {reloadTestAdmin, "", 400},
		{reloadTestAdmin, "{}", 422},
	} {
		response := reloadRequest(handler, tc.token, tc.body)
		if response.Code != tc.status {
			t.Errorf("%d != %d: %s", response.Code, tc.status, response.Body.String())
		}
	}
	for _, bad := range []string{"host", "origin", "method"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:7331/v1/admin/reload", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+reloadTestAdmin)
		want := 403
		switch bad {
		case "host":
			req.Host = "evil.example"
		case "origin":
			req.Header.Set("Origin", "https://evil.example")
		case "method":
			req.Method = "GET"
			want = 405
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatal(bad, out.Code)
		}
	}
	disabled := reloadableGatewayHandler(holder, o, reloadTestToken, "", "127.0.0.1:7331", "missing")
	if reloadRequest(disabled, reloadTestAdmin, "{}").Code != 404 {
		t.Fatal("reload enabled without an admin token")
	}
	if holder.serial != 1 {
		t.Fatal("rejected request changed generation")
	}
}

func TestGatewayReloadCLIUsesOnlyAdminCredential(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SKILL_CLI_GATEWAY_ADMIN_TOKEN", reloadTestAdmin)
	t.Setenv("SKILL_CLI_GATEWAY_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/admin/reload" || r.Header.Get("Authorization") != "Bearer "+reloadTestAdmin {
			t.Error("wrong admin endpoint/credential")
		}
		raw, _ := io.ReadAll(r.Body)
		if string(raw) != "{}" {
			t.Error("client sent a source override")
		}
		_, _ = io.WriteString(w, `{"ok":true,"data":{"reloaded":true,"generation":2}}`)
	}))
	defer srv.Close()
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--gateway", srv.URL, "gateway", "reload"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), `"reloaded":true`) {
		t.Fatal(out.String(), err)
	}
}
