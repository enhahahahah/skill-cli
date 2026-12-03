package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type projectionNoSecretStore struct{ t *testing.T }

func (s projectionNoSecretStore) Get(string) (string, error) {
	s.t.Fatal("summary resolved keyring")
	return "", nil
}
func (s projectionNoSecretStore) Set(string, string) error {
	s.t.Fatal("summary wrote keyring")
	return nil
}
func (s projectionNoSecretStore) Delete(string) error {
	s.t.Fatal("summary deleted keyring")
	return nil
}

func TestReviewUnifiedDescribeSafeBriefNoSecretResolution(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "config.json")
	raw := `{"name":"report","revision":4,"description":"header-sentinel cmd-sentinel env-sentinel","credentials":{"work":{"source":"keyring"}},"providers":{"api":{"type":"http","url":"https://api.example.com/private","headers":{"Authorization":"Bearer ${keyring:work}","X-Token":"header-sentinel"},"allow":["read"]},"local":{"type":"mcp","transport":"stdio","command":["does-not-exist","--secret=cmd-sentinel"],"env":{"K":"env-sentinel"}}}}`
	os.WriteFile(file, []byte(raw), 0600)
	for _, target := range []string{"", "api", "local"} {
		c := newCommandWithStore(projectionNoSecretStore{t})
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&bytes.Buffer{})
		args := []string{"--config", file, "describe"}
		if target != "" {
			args = append(args, target)
		}
		c.SetArgs(args)
		if e := c.Execute(); e != nil {
			t.Fatal(e, out.String())
		}
		for _, secret := range []string{"header-sentinel", "cmd-sentinel", "env-sentinel", "does-not-exist", "https://", "${keyring:"} {
			if strings.Contains(out.String(), secret) {
				t.Fatal("brief exposed raw value", secret, out.String())
			}
		}
		if target == "" && !strings.Contains(out.String(), `"revision":4`) {
			t.Fatal("metadata absent", out.String())
		}
	}
	plain := filepath.Join(t.TempDir(), "plain.json")
	os.WriteFile(plain, []byte(`{"providers":{}}`), 0600)
	output := registryRun(t, true, "--config", plain, "describe")
	if strings.Contains(output, `"revision"`) || strings.Contains(output, `"name"`) {
		t.Fatal("invented bundle identity", output)
	}
}

func TestReviewUnifiedRemoteConfigDirectCallPreservesPolicyAndSourceScope(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("REVIEW_CONFIG_SOURCE", "source-only-sentinel")
	var configs, specs, business, blocked atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/skill-configs/report":
			configs.Add(1)
			if r.Header.Get("X-Source-Key") != "source-only-sentinel" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"name": "report", "revision": 3, "description": "report", "providers": map[string]any{"api": map[string]any{"type": "openapi", "spec": server.URL + "/spec", "url": server.URL, "headers": map[string]string{"X-Tenant": "workspace"}, "allow": []string{"allowed"}}}})
		case "/spec":
			specs.Add(1)
			if r.Header.Get("X-Source-Key") != "source-only-sentinel" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"API","version":"1"},"paths":{"/allowed":{"get":{"operationId":"allowed","responses":{"200":{"description":"ok"}}}},"/blocked":{"post":{"operationId":"blocked","responses":{"200":{"description":"ok"}}}}}}`))
		case "/allowed":
			business.Add(1)
			if r.Header.Get("X-Tenant") != "workspace" || r.Header.Get("X-Source-Key") != "" {
				t.Error("lost policy or source token leaked into business", r.Header)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"value":7}`))
		case "/blocked":
			blocked.Add(1)
			w.Write([]byte(`{}`))
		default:
			t.Error("unexpected route", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	registryRun(t, true, "config", "source-auth", "set", server.URL, "--env", "REVIEW_CONFIG_SOURCE", "--header", "X-Source-Key")
	source := server.URL + "/api/v1/skill-configs/report"
	registryRun(t, true, "--config", source, "describe")
	registryRun(t, true, "--config", source, "describe", "api")
	if configs.Load() != 2 || specs.Load() != 0 || business.Load() != 0 {
		t.Fatal("brief fetched spec/business or loader cached", configs.Load(), specs.Load(), business.Load())
	}
	output := registryRun(t, true, "--config", source, "call", "api.allowed")
	if !strings.Contains(output, `"value":7`) || business.Load() != 1 {
		t.Fatal(output, business.Load())
	}
	registryRun(t, false, "--config", source, "call", "api.blocked")
	if blocked.Load() != 0 {
		t.Fatal("allowlist dropped")
	}
	if output = registryRun(t, true, "list"); strings.Contains(output, `"api"`) {
		t.Fatal("remote config installed provider", output)
	}
}
