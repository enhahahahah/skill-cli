package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestImportSelectedMCPEntryOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", dir)
	var network atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("offline import must not make an HTTP request")
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			network.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()

	source := filepath.Join(dir, "mcp.json")
	out := filepath.Join(dir, "providers.json")
	manifest := "\xef\xbb\xbf" + fmt.Sprintf(`{"mcpServers":{"ignored":{"command":"not-an-installed-program","env":{"TOKEN":"never print this"}},"docs":{"type":"sse","url":%q}},"other":true}`, srv.URL)
	if err := os.WriteFile(source, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	response := registryRun(t, true, "import", source, "--entry", "docs", "--name", "team-docs", "--out", out)
	if !strings.Contains(response, `"state":"exported"`) || !strings.Contains(response, `"verified":false`) || !strings.Contains(response, `"operation_count":null`) {
		t.Fatal(response)
	}
	cfg, err := loadDestination(out)
	if err != nil || len(cfg.Providers) != 1 || cfg.Providers["team-docs"].URL != srv.URL || cfg.Providers["team-docs"].Transport != "sse" {
		t.Fatalf("selected config: %#v, %v", cfg, err)
	}
	if got := registryRun(t, true, "list"); strings.Contains(got, "team-docs") {
		t.Fatal("export installed a provider", got)
	}
	for i := 0; i < 2; i++ {
		response = registryRun(t, true, "import", source, "--entry", "docs")
		if !strings.Contains(response, `"state":"installed"`) || !strings.Contains(response, `"provider":"docs"`) {
			t.Fatal(response)
		}
	}
	if got := registryRun(t, true, "list"); !strings.Contains(got, `"name":"docs"`) || strings.Contains(got, "ignored") {
		t.Fatal(got)
	}
	match, err := filepath.Glob(filepath.Join(dir, "profiles", "*", "providers", "docs.json"))
	if err != nil || len(match) != 1 {
		t.Fatalf("expected one installed provider: %v, %v", match, err)
	}
	raw, err := os.ReadFile(match[0])
	if err != nil {
		t.Fatal(err)
	}
	var stored installedProvider
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Capabilities != nil {
		t.Fatalf("offline import must postpone tools discovery: %+v, %v", stored, err)
	}
	if total := network.Load(); total != 0 {
		t.Fatalf("offline conversion opened %d connections", total)
	}
}

func TestRejectUnsafeSelectedMCPEntry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", dir)
	source := filepath.Join(dir, "mcp.json")
	for _, document := range []string{
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp","headers":{"Authorization":"hidden-token"}}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp","command":"echo"}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp","env":{"A":"B"}}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp","type":"stdio"}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp/${TOKEN}"}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp?token=hidden-token"}}}`,
		`{"mcpServers":{"docs":{"url":"https://hidden-token@example.com/mcp"}}}`,
		`{"mcpServers":{"docs":{"url":"http://example.com/mcp"}}}`,
		`{"mcpServers":{"docs":{"url":"https://example.com/mcp","url":"https://other.example/mcp"}}}`,
		`{"mcpServers":{"docs":{},"docs":{"url":"https://example.com/mcp"}}}`,
		`{"mcpServers":{"other":{"url":"https://example.com/mcp"}}}`,
	} {
		if err := os.WriteFile(source, []byte(document), 0600); err != nil {
			t.Fatal(err)
		}
		got := registryRun(t, false, "import", source, "--entry", "docs")
		if strings.Contains(got, "hidden-token") {
			t.Fatal("credential value reached error output")
		}
	}
	registryRun(t, false, "import", dir, "--entry", "docs")
	registryRun(t, false, "import", "https://example.invalid/mcp.json", "--entry", "docs")
	registryRun(t, false, "import", source, "--entry", "docs", "--transport", "sse")
	if got := registryRun(t, true, "list"); strings.Contains(got, `"name":"docs"`) {
		t.Fatal("failed imports changed the profile", got)
	}
}

func TestMCPEntryReplacementKeepsOperatorConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", dir)
	source := filepath.Join(dir, "mcp.json")
	out := filepath.Join(dir, "providers.json")
	initial := `{"providers":{"docs":{"type":"mcp","transport":"http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer ${MCP_ENTRY_TEST_TOKEN}"},"allow":["read"]}}}`
	if err := os.WriteFile(out, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	write := func(endpoint string) {
		t.Helper()
		raw := fmt.Sprintf(`{"mcpServers":{"docs":{"url":%q}}}`, endpoint)
		if err := os.WriteFile(source, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("https://different.example/mcp")
	registryRun(t, false, "import", source, "--entry", "docs", "--out", out, "--replace")
	body, err := os.ReadFile(out)
	if err != nil || string(body) != initial {
		t.Fatalf("failed import modified existing output: %s (%v)", body, err)
	}
	write("https://example.com/mcp")
	registryRun(t, true, "import", source, "--entry", "docs", "--out", out, "--replace")
	cfg, err := loadDestination(out)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["docs"]
	if p.Headers["Authorization"] != "Bearer ${MCP_ENTRY_TEST_TOKEN}" || len(p.Allow) != 1 || p.Allow[0] != "read" {
		encoded, _ := json.Marshal(p)
		t.Fatalf("operator policy changed after renewal: %s", encoded)
	}
}
