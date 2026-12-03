package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestUnifiedDescribeLocalMetadataIsSafeAndDoesNotResolveOrDiscover(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("DESCRIBE_PRIVATE_ENV", "resolved-env-secret")
	cfg := filepath.Join(t.TempDir(), "config.json")
	raw := `{"name":"weekly-report","revision":3,"description":"A report uses header-secret and command-secret","credentials":{"key":{"source":"keyring"},"cmd":{"source":"command","command":["missing-secret-helper","--password=credential-command-secret"]}},"providers":{"api":{"type":"openapi","spec":"missing-spec.json","url":"https://api.example.com/?token=url-secret","bearer_credential":"key","headers":{"X-Api-Key":"header-secret","X-Env":"${DESCRIBE_PRIVATE_ENV}"},"allow":["read"],"description":"header-secret"},"process":{"type":"mcp","transport":"stdio","command":["missing-executable","--token=command-secret"],"env":{"PRIVATE":"env-secret"}}}}`
	if err := os.WriteFile(cfg, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"", "api", "process"} {
		cmd := newCommandWithStore(introspectionStore{t})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		args := []string{"--config", cfg, "describe"}
		if target != "" {
			args = append(args, target)
		}
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(target, out.String(), err)
		}
		for _, secret := range []string{"header-secret", "command-secret", "credential-command-secret", "env-secret", "resolved-env-secret", "url-secret", "missing-executable", "missing-spec.json", "bearer_credential", "header_credentials", "credentials", "DESCRIBE_PRIVATE_ENV"} {
			if strings.Contains(out.String(), secret) {
				t.Fatal("unsafe metadata projection", target, secret, out.String())
			}
		}
		var envelope map[string]any
		json.Unmarshal(out.Bytes(), &envelope)
		data := envelope["data"].(map[string]any)
		if target == "" {
			if data["name"] != "weekly-report" || data["revision"] != float64(3) || len(data["providers"].(map[string]any)) != 2 {
				t.Fatal(out.String())
			}
		} else {
			if data["name"] != target || data["auth_configured"] != true {
				t.Fatal(out.String())
			}
		}
	}
}

func TestUnifiedDescribeRemoteConfigAndOperationPreservePolicies(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var configs, specs, operations, mcp atomic.Int32
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/skill-configs/weekly-report":
			configs.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"name": "weekly-report", "revision": int64(7), "description": "Weekly report", "providers": map[string]any{"api": map[string]any{"type": "openapi", "url": base, "spec": "/api/v1/skill-configs/weekly-report/providers/api/openapi", "headers": map[string]string{"X-Policy": "preserved-literal"}, "allow": []string{"read"}, "pagination": map[string]any{"read": map[string]any{"mode": "cursor", "items_pointer": "/items", "cursor_pointer": "/next", "parameter": "cursor"}}}, "docs": map[string]any{"type": "mcp", "transport": "http", "url": base + "/mcp", "oauth": map[string]any{"scopes": []string{"read"}}}}})
		case "/api/v1/skill-configs/weekly-report/providers/api/openapi":
			specs.Add(1)
			io.WriteString(w, `{"openapi":"3.0.3","info":{"title":"API","version":"1"},"paths":{"/items":{"get":{"operationId":"read","parameters":[{"name":"cursor","in":"query","schema":{"type":"string"}}],"responses":{"200":{"description":"OK"}}}},"/write":{"post":{"operationId":"write","responses":{"200":{"description":"OK"}}}}}}`)
		case "/items":
			operations.Add(1)
			if r.Header.Get("X-Policy") != "preserved-literal" {
				t.Error("configured header dropped")
			}
			io.WriteString(w, `{"items":[{"id":1}],"next":null}`)
		case "/mcp":
			mcp.Add(1)
			t.Error("configuration/provider brief performed MCP discovery")
			w.WriteHeader(500)
		default:
			operations.Add(1)
			t.Error("policy bypass", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	base = server.URL
	run := func(args ...string) (string, error) {
		cmd := newCommandWithStore(introspectionStore{t})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"--config", base + "/api/v1/skill-configs/weekly-report"}, args...))
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := run("describe"); err != nil || configs.Load() != 1 || specs.Load() != 0 || mcp.Load() != 0 || !strings.Contains(out, `"revision":7`) {
		t.Fatal(out, err, configs.Load(), specs.Load(), mcp.Load())
	}
	if out, err := run("describe", "api"); err != nil || configs.Load() != 2 || specs.Load() != 0 || operations.Load() != 0 {
		t.Fatal(out, err)
	}
	if out, err := run("describe", "api.read"); err != nil || specs.Load() != 1 || !strings.Contains(out, "inputSchema") {
		t.Fatal(out, err, specs.Load())
	}
	if out, err := run("call", "api.read", "--paginate"); err != nil || operations.Load() != 1 || !strings.Contains(out, `"complete":true`) {
		t.Fatal("pagination/header policy lost", out, err)
	}
	before := operations.Load()
	if out, err := run("call", "api.write"); err == nil || operations.Load() != before {
		t.Fatal("allowlist lost", out, err)
	}
	if out, err := run("call", "api", "/items"); err == nil || operations.Load() != before {
		t.Fatal("raw path bypassed allowlist", out, err)
	}
	if mcp.Load() != 0 {
		t.Fatal("unselected provider connected", mcp.Load())
	}
}

func TestUnifiedDescribeDefaultRegistryOmitsInventedMetadata(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	cmd := newCommandWithStore(introspectionStore{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"describe"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var body struct{ Data map[string]any }
	json.Unmarshal(out.Bytes(), &body)
	if body.Data["name"] != nil || body.Data["revision"] != nil || body.Data["description"] != nil || body.Data["providers"] == nil {
		t.Fatal(out.String())
	}
}
func TestConfigurationDescriptionRedactionDoesNotReprocessMarkers(t *testing.T) {
	cfg := capability.Config{Providers: map[string]capability.ProviderConfig{"p": {Env: map[string]string{"a": "R", "b": "E", "c": "D"}}}}
	if got := configurationRedactor(cfg)("RED"); got != "[REDACTED][REDACTED][REDACTED]" {
		t.Fatal(got)
	}
}

func TestConfigurationDescriptionRedactsCaseInsensitiveAuthSchemes(t *testing.T) {
	for _, header := range []string{"bearer literal-secret", "bEaReR \tliteral-secret", "basic literal-secret"} {
		cfg := capability.Config{Providers: map[string]capability.ProviderConfig{"p": {Headers: map[string]string{"Authorization": header}}}}
		if got := configurationRedactor(cfg)("Uses literal-secret safely"); strings.Contains(got, "literal-secret") {
			t.Fatal(header, got)
		}
	}
}
func TestImportConfigurationSuggestsConfigWithoutMCPProbe(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var gets, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
		} else {
			gets.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"mcp","revision":1,"providers":{"api":{"type":"http","url":"https://api.example.com"}}}`)
	}))
	defer server.Close()
	for _, path := range []string{"/api/v1/skill-configs/weekly-report", "/api/v1/skill-configs/mcp"} {
		cmd := newCommandWithStore(introspectionStore{t})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"import", server.URL + path})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "--config SOURCE describe") || posts.Load() != 0 {
			t.Fatal("configuration guessed as MCP", err, posts.Load())
		}
	}
	if gets.Load() != 2 {
		t.Fatal("source was refetched", gets.Load())
	}
}
