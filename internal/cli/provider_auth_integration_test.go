package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/oauthclient"
)

func writeProviderAuthFixture(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMCPDeviceHandoffCLI(t *testing.T) {
	catalogAuthTestHome(t)
	var polls atomic.Int32
	var expiresIn atomic.Int32
	expiresIn.Store(60)
	const deviceCode = "private-device-for-cli-test"
	const accessToken = "private-access-for-cli-test"
	const refreshToken = "private-refresh-for-cli-test"
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resource := server.URL + "/mcp"
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer resource_metadata=%q", server.URL+"/resource"))
			w.WriteHeader(http.StatusUnauthorized)
		case "/resource":
			json.NewEncoder(w).Encode(map[string]any{
				"resource": resource, "authorization_servers": []string{server.URL},
			})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(map[string]any{
				"issuer": server.URL, "authorization_endpoint": server.URL + "/authorize",
				"token_endpoint": server.URL + "/token", "device_authorization_endpoint": server.URL + "/device",
				"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
				"token_endpoint_auth_methods_supported": []string{"none"},
			})
		case "/device":
			if r.FormValue("client_id") != "cli-device-fixture" {
				t.Error("device request omitted the configured client ID")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": deviceCode, "user_code": "TEST-CODE",
				"verification_uri": server.URL + "/verify", "expires_in": expiresIn.Load(), "interval": 1,
			})
		case "/token":
			polls.Add(1)
			if r.FormValue("device_code") != deviceCode || r.FormValue("resource") != resource {
				t.Error("poll omitted the device code or resource")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"access_token": accessToken, "refresh_token": refreshToken, "token_type": "Bearer", "expires_in": 300,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	cfg := writeProviderAuthFixture(t, "device.json", fmt.Sprintf(`{
		"providers": {"demo": {"type": "mcp", "transport": "http", "url": %q, "oauth": {
			"issuer": %q, "client_id": "cli-device-fixture", "redirect_url": "http://127.0.0.1:9876/callback"
		}}}
	}`, server.URL+"/mcp", server.URL))
	store := testStore{}
	run := func(args ...string) oauthclient.DeviceHandoff {
		t.Helper()
		out, err := profileRun(t, store, append([]string{"--config", cfg, "auth"}, args...)...)
		for _, secret := range []string{deviceCode, accessToken, refreshToken} {
			if strings.Contains(string(out), secret) {
				t.Fatal("command output contained a private OAuth credential")
			}
		}
		var envelope struct {
			OK   bool
			Data oauthclient.DeviceHandoff
		}
		if jsonErr := json.Unmarshal(out, &envelope); err != nil || jsonErr != nil || !envelope.OK {
			t.Fatalf("auth %v failed: %v / %v / %s", args, err, jsonErr, out)
		}
		return envelope.Data
	}
	begin := run("login", "demo", "--handoff")
	if begin.ID == "" || begin.Status != "user_action_required" || begin.URI != server.URL+"/verify" ||
		begin.UserCode != "TEST-CODE" || begin.PollAfterSeconds != 1 || !begin.ExpiresAt.After(time.Now()) || polls.Load() != 0 {
		t.Fatalf("unexpected start result: %+v, polls=%d", begin, polls.Load())
	}
	pending := run("status", "demo", "--flow", begin.ID)
	if pending.ID != begin.ID || pending.Status != "pending" || pending.PollAfterSeconds != 1 || polls.Load() != 0 {
		t.Fatalf("early status unexpectedly polled the server: %+v, polls=%d", pending, polls.Load())
	}
	time.Sleep(time.Duration(pending.PollAfterSeconds) * time.Second)
	authorized := run("status", "demo", "--flow", begin.ID)
	again := run("status", "demo", "--flow", begin.ID)
	if authorized.Status != "authorized" || again.Status != "authorized" || polls.Load() != 1 {
		t.Fatalf("unexpected finish or duplicate poll: %+v / %+v, polls=%d", authorized, again, polls.Load())
	}
	expiresIn.Store(1)
	short := run("login", "demo", "--handoff")
	if short.ID == begin.ID || short.Status != "user_action_required" {
		t.Fatalf("expected a new device flow: %+v", short)
	}
	time.Sleep(time.Until(short.ExpiresAt) + time.Millisecond)
	expired := run("status", "demo", "--flow", short.ID)
	if expired.Status != "expired" || polls.Load() != 1 {
		t.Fatalf("expired flow contacted the token endpoint: %+v, polls=%d", expired, polls.Load())
	}
}

func TestOpenAPIBoundAuthCLI(t *testing.T) {
	catalogAuthTestHome(t)
	type observation struct{ path, partner, backup string }
	calls := make(chan observation, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- observation{r.URL.Path, r.Header.Get("X-Partner-Key"), r.Header.Get("X-Backup-Key")}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"received":true}`)
	}))
	t.Cleanup(server.Close)
	spec := writeProviderAuthFixture(t, "api.yaml", `openapi: 3.0.3
info: {title: API, version: '1'}
security:
  - PartnerKey: []
components:
  securitySchemes:
    PartnerKey: {type: apiKey, in: header, name: X-Partner-Key}
    BackupKey: {type: apiKey, in: header, name: X-Backup-Key}
paths:
  /secured:
    get:
      operationId: secured
      responses: {'200': {description: OK}}
  /combined:
    get:
      operationId: combined
      security:
        - PartnerKey: []
          BackupKey: []
      responses: {'200': {description: OK}}
  /alternative:
    get:
      operationId: alternative
      security:
        - PartnerKey: []
        - BackupKey: []
      responses: {'200': {description: OK}}
  /public:
    get:
      operationId: public
      security: []
      responses: {'200': {description: OK}}
`)
	config := fmt.Sprintf(`{
		"credentials": {
			"partner": {"source":"env", "env":"TEST_SKILL_CLI_PARTNER_KEY"},
			"backup": {"source":"env", "env":"TEST_SKILL_CLI_BACKUP_KEY"}
		},
		"providers": {"api": {
			"type": "openapi", "url": %q, "spec": %q,
			"auth_bindings": {
				"PartnerKey": {"credential": "partner"},
				"BackupKey": {"credential": "backup"}
			}
		}}
	}`, server.URL, filepath.ToSlash(spec))
	cfg := writeProviderAuthFixture(t, "api.json", config)
	const partner = "private-partner-key-for-test"
	const backup = "private-backup-key-for-test"
	t.Setenv("TEST_SKILL_CLI_PARTNER_KEY", partner)
	t.Setenv("TEST_SKILL_CLI_BACKUP_KEY", backup)
	run := func(wantError bool, args ...string) []byte {
		t.Helper()
		out, err := profileRun(t, testStore{}, append([]string{"--config", cfg}, args...)...)
		for _, secret := range []string{partner, backup} {
			if strings.Contains(string(out), secret) {
				t.Fatal("API key appeared in CLI output")
			}
		}
		if (err != nil) != wantError {
			t.Fatalf("%v: unexpected result %v %s", args, err, out)
		}
		return out
	}
	describe := run(false, "describe", "api.combined")
	var description struct {
		Data struct {
			Security struct {
				Managed      bool
				Requirements []map[string][]string
			}
		}
	}
	if err := json.Unmarshal(describe, &description); err != nil || !description.Data.Security.Managed ||
		len(description.Data.Security.Requirements) != 1 || len(description.Data.Security.Requirements[0]) != 2 {
		t.Fatalf("describe did not expose the AND requirement: %v %s", err, describe)
	}
	run(false, "call", "api.secured")
	run(false, "call", "api.combined")
	run(false, "call", "api.public")
	run(true, "call", "api.alternative")
	run(true, "call", "api", "/secured", "-X", "GET")
	cfg = writeProviderAuthFixture(t, "api.json", strings.Replace(config, `"auth_bindings":`, `"auth_preference": ["BackupKey"], "auth_bindings":`, 1))
	run(false, "call", "api.alternative")
	t.Setenv("TEST_SKILL_CLI_BACKUP_KEY", "")
	run(true, "call", "api.combined")
	run(true, "call", "api.alternative")
	for i, want := range []observation{
		{"/secured", partner, ""}, {"/combined", partner, backup}, {"/public", "", ""}, {"/alternative", "", backup},
	} {
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("business request %d used the wrong path or credential binding", i+1)
			}
		default:
			t.Fatalf("business request %d was missing", i+1)
		}
	}
	if len(calls) != 0 {
		t.Fatal("authentication failure sent a business request")
	}
}
