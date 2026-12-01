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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReviewDoctorRejectsInvalidRemoteSetupWithoutNetwork(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	for _, args := range [][]string{{"--catalog", "not-a-url", "doctor"}, {"--config", "http://public.example/config.json", "doctor"}, {"--config", "https://user:PRIVATE@public.example/config.json", "doctor"}} {
		cmd := newCommandWithStore(noCredentialReads{t})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !bytes.Contains(out.Bytes(), []byte(`"ready":false`)) || bytes.Contains(out.Bytes(), []byte("PRIVATE")) {
			t.Fatal(args, out.String(), err)
		}
	}
}

func TestReviewDoctorDefaultDoesNotLaunchStdioOrCredentialCommand(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	t.Setenv("SKILL_CLI_DOCTOR_REVIEW_HELPER", marker)
	t.Setenv("DOCTOR_PRIVATE", "PRIVATE-ENV-SENTINEL")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{binary, "-test.run=TestReviewDoctorProcessHelper"}
	cfg := map[string]any{"credentials": map[string]any{"exec": map[string]any{"source": "command", "command": command}}, "providers": map[string]any{"stdio": map[string]any{"type": "mcp", "transport": "stdio", "command": command}, "rest": map[string]any{"type": "http", "url": "https://example.com", "headers": map[string]string{"X-Secret": "${DOCTOR_PRIVATE}"}, "bearer_credential": "exec"}}}
	raw, _ := json.Marshal(cfg)
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newCommandWithStore(noCredentialReads{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--config", file, "doctor"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(out.String(), err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("doctor launched a configured program", err)
	}
	if bytes.Contains(out.Bytes(), []byte("PRIVATE-ENV-SENTINEL")) {
		t.Fatal("doctor resolved/reflected credential environment")
	}
}
func TestReviewDoctorProcessHelper(t *testing.T) {
	if marker := os.Getenv("SKILL_CLI_DOCTOR_REVIEW_HELPER"); marker != "" {
		_ = os.WriteFile(marker, []byte("executed"), 0600)
		os.Exit(0)
	}
}

func TestReviewDoctorConnectOnlyReadsMCPMetadata(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var invocations atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "review", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "must_not_invoke"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		invocations.Add(1)
		return nil, map[string]any{}, nil
	})
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer httpServer.Close()
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"`+httpServer.URL+`"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--config", file, "doctor", "docs", "--connect"})
	if err := cmd.Execute(); err != nil || invocations.Load() != 0 || !strings.Contains(out.String(), `"ready":true`) {
		t.Fatal(invocations.Load(), out.String(), err)
	}
}
