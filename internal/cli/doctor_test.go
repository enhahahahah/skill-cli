package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func TestDoctorDefaultDoesNotExecuteOrReadCredentials(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte(`{}`)) }))
	defer s.Close()
	cfg := filepath.Join(t.TempDir(), "providers.json")
	os.WriteFile(cfg, []byte(`{"providers":{"rest":{"type":"http","url":"`+s.URL+`","headers":{"Authorization":"${keyring:sentinel}"}},"api":{"type":"openapi","url":"`+s.URL+`","spec":"`+s.URL+`/spec"}}}`), 0600)
	c := newCommandWithStore(noCredentialReads{t})
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"--config", cfg, "doctor"})
	if e := c.Execute(); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 0 || !strings.Contains(out.String(), "not_checked") || strings.Contains(out.String(), "sentinel") {
		t.Fatal(out.String(), calls.Load())
	}
}

type noCredentialReads struct{ t *testing.T }

func (s noCredentialReads) Get(string) (string, error) {
	s.t.Fatal("doctor resolved secret without connect")
	return "", nil
}
func (s noCredentialReads) Set(string, string) error { s.t.Fatal("unexpected set"); return nil }
func (s noCredentialReads) Delete(string) error      { s.t.Fatal("unexpected delete"); return nil }
func TestDoctorConnectLoadsSpecButNeverBusinessAPI(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var spec, business atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/spec" {
			business.Add(1)
			t.Error("business call")
			return
		}
		spec.Add(1)
		w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"demo","version":"1"},"paths":{"/pets":{"get":{"operationId":"listPets","responses":{"200":{"description":"ok"}}}}}}`))
	}))
	defer s.Close()
	cfg := filepath.Join(t.TempDir(), "providers.json")
	os.WriteFile(cfg, []byte(`{"providers":{"pets":{"type":"openapi","url":"`+s.URL+`","spec":"`+s.URL+`/spec"}}}`), 0600)
	c := NewCommand()
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"--config", cfg, "doctor", "pets", "--connect"})
	if e := c.Execute(); e != nil {
		t.Fatal(e)
	}
	if spec.Load() != 1 || business.Load() != 0 || !strings.Contains(out.String(), `"ready":true`) {
		t.Fatal(out.String(), spec.Load())
	}
}
func TestDoctorMissingProgramAndRemoteNoProbe(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	cfg := filepath.Join(t.TempDir(), "providers.json")
	os.WriteFile(cfg, []byte(`{"providers":{"bad":{"type":"mcp","transport":"stdio","command":["skill-cli-fixture-does-not-exist-123"]}}}`), 0600)
	c := NewCommand()
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"--config", cfg, "doctor"})
	if e := c.Execute(); e == nil || !strings.Contains(out.String(), "COMMAND_NOT_FOUND") {
		t.Fatal(e, out.String())
	}
	c = newCommandWithStore(noCredentialReads{t})
	out.Reset()
	c.SetOut(&out)
	c.SetArgs([]string{"--catalog", "https://gateway.example/api/v1/skills", "--catalog-credential", "sentinel", "doctor"})
	if e := c.Execute(); e != nil || !strings.Contains(out.String(), "not_checked") {
		t.Fatal(e, out.String())
	}
}
func TestGatewayForwardsOnlyValidatedTraceID(t *testing.T) {
	token := strings.Repeat("a", 32)
	for _, input := range []string{strings.Repeat("b", 32), strings.Repeat("B", 32), strings.Repeat("z", 32), "provider-secret", "abcd", strings.Repeat("f", 10000)} {
		var propagated string
		h := invocationHandler(func(ctx context.Context, r capability.Request) (any, error) {
			req, _ := http.NewRequestWithContext(ctx, "GET", "https://upstream.example", nil)
			hostutil.SetRequestID(req)
			propagated = req.Header.Get("X-Skill-CLI-Request-ID")
			return map[string]bool{"ready": true}, nil
		}, &options{maxBytes: 4096, timeout: time.Second}, token, "127.0.0.1")
		r := httptest.NewRequest("POST", "http://127.0.0.1/v1/invoke", strings.NewReader(`{"action":"list"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Skill-CLI-Request-ID", input)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || len(propagated) != 32 || w.Header().Get("X-Skill-CLI-Request-ID") != propagated {
			t.Fatal(w.Code, w.Body.String(), propagated)
		}
		valid := hostutil.RequestID(hostutil.WithRequestID(context.Background(), input)) != ""
		if valid && input != propagated {
			t.Fatal("lost valid correlation")
		}
		if !valid && input == propagated {
			t.Fatal("reflected arbitrary correlation")
		}
	}
}
func TestDoctorGatewayConnectUsesMetadataOnly(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	token := strings.Repeat("t", 32)
	t.Setenv("SKILL_CLI_GATEWAY_TOKEN", token)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req capability.Request
		json.NewDecoder(r.Body).Decode(&req)
		if req.Action != "list" {
			t.Error(req.Action)
		}
		calls.Add(1)
		w.Write([]byte(`{"ok":true,"data":[]}`))
	}))
	defer s.Close()
	c := NewCommand()
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"--gateway", s.URL, "doctor", "--connect"})
	if e := c.Execute(); e != nil || calls.Load() != 1 {
		t.Fatal(e, out.String(), calls.Load())
	}
}
