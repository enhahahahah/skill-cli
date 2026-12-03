package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSourceAuthBindingsFollowPinnedSelectedProfile(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("PROFILE_SOURCE_A", "synthetic-source-alpha")
	t.Setenv("PROFILE_SOURCE_B", "synthetic-source-beta")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := ""
		switch r.Header.Get("Authorization") {
		case "Bearer synthetic-source-alpha":
			name = "alpha"
		case "Bearer synthetic-source-beta":
			name = "beta"
		default:
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"providers": map[string]any{name: map[string]any{"type": "http", "url": "https://example.com"}}})
	}))
	defer server.Close()
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := newCommandWithStore(testStore{})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if (err == nil) != ok {
			t.Fatalf("%v %s %v", args, out.String(), err)
		}
		if strings.Contains(out.String(), "synthetic-source-") {
			t.Fatal("secret in output")
		}
		return out.String()
	}
	for _, name := range []string{"alpha", "beta"} {
		run(true, "config", "profiles", "create", name)
		environment := "PROFILE_SOURCE_A"
		if name == "beta" {
			environment = "PROFILE_SOURCE_B"
		}
		run(true, "--profile", name, "config", "source-auth", "set", server.URL, "--env", environment)
		run(true, "--profile", name, "--config", server.URL+"/config", "config", "validate")
	}
	run(true, "config", "profiles", "use", "beta")
	if output := run(true, "--profile", "alpha", "--config", server.URL+"/config", "list"); !strings.Contains(output, `"name":"alpha"`) || strings.Contains(output, `"name":"beta"`) {
		t.Fatal("explicit profile lost to active selection", output)
	}
	if output := run(true, "--config", server.URL+"/config", "list"); !strings.Contains(output, `"name":"beta"`) {
		t.Fatal("active source binding lost", output)
	}
	if output := run(true, "--profile", "alpha", "config", "source-auth", "list"); !strings.Contains(output, "PROFILE_SOURCE_A") || strings.Contains(output, "PROFILE_SOURCE_B") {
		t.Fatal("profile bindings mixed", output)
	}
	run(true, "--profile", "alpha", "config", "source-auth", "delete", server.URL)
	if output := run(true, "--profile", "beta", "config", "source-auth", "list"); !strings.Contains(output, "PROFILE_SOURCE_B") {
		t.Fatal("deleting alpha removed beta binding", output)
	}
	run(false, "--profile", "alpha", "--config", server.URL+"/config", "list")
	if output := run(true, "--profile", "beta", "--config", server.URL+"/config", "list"); !strings.Contains(output, `"name":"beta"`) {
		t.Fatal("other profile auth changed", output)
	}
}
