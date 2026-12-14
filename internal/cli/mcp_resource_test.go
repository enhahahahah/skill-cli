package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPResourceSeparationAndRead(t *testing.T) {
	const allowed = "file:///this-file-is-an-mcp-identifier"
	const denied = "resource://fixture/denied"
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	var reads atomic.Int32
	read := func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		reads.Add(1)
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: strings.Repeat("from MCP ", 128)}}}, nil
	}
	server.AddResource(&mcp.Resource{URI: allowed, Name: "Allowed"}, read)
	server.AddResource(&mcp.Resource{URI: denied, Name: "Denied"}, read)
	listener := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true}))
	defer listener.Close()
	dir := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", dir)
	file := filepath.Join(dir, "providers.json")
	cfg := map[string]any{"providers": map[string]any{"docs": map[string]any{
		"type": "mcp", "transport": "http", "url": listener.URL, "allow": []string{"tool-only"}, "allow_resources": []string{allowed},
	}}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out := registryRun(t, true, "--conf", file, "resource", "list", "docs"); !strings.Contains(out, allowed) || strings.Contains(out, denied) {
		t.Fatal(out)
	}
	if out := registryRun(t, false, "--conf", file, "resource", "read", "docs", denied); !strings.Contains(out, "PERMISSION_DENIED") || reads.Load() != 0 {
		t.Fatal(out)
	}
	if out := registryRun(t, true, "--conf", file, "resource", "read", "docs", allowed); !strings.Contains(out, "from MCP") || reads.Load() != 1 {
		t.Fatal(out)
	}
	if out := registryRun(t, false, "--max-bytes", "512", "--conf", file, "resource", "read", "docs", allowed); strings.Contains(out, "from MCP") || reads.Load() != 2 {
		t.Fatal(out)
	}
}
