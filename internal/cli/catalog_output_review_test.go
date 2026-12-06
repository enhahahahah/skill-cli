package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func TestReviewBoundedStoredReceiptRetainsGatewayInvocationID(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	const id = "inv_0123456789abcdef0123456789abcdef"
	o := &options{maxBytes: 4096, maxOutputBytes: 256, storeResult: true, resultTTL: time.Hour, resultQuota: 1 << 20, invocationAttempted: true}
	var out bytes.Buffer
	c := &cobra.Command{Use: "call"}
	c.SetContext(context.Background())
	c.SetOut(&out)
	e := printResult(c, o, capability.WithMetadata{Data: strings.Repeat("payload", 100), Meta: map[string]any{"gateway": map[string]any{"invocation_id": id, "deduplication": "recorded", "invocation_attempted": true}}}, nil)
	var envelope map[string]any
	if json.Unmarshal(out.Bytes(), &envelope) != nil {
		t.Fatal(out.String())
	}
	if e == nil || len(out.Bytes()) > 256 || !strings.Contains(out.String(), id) || !strings.Contains(out.String(), "result_") {
		t.Fatal("output-limit fallback discarded recovery handles", out.String(), e)
	}
}

func TestReviewStaleContractNeverReadsApprovalCredential(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	t.Setenv("REVIEW_CATALOG_TOKEN", "temporary-broker-token")
	store := &approvalScopeStore{}
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			posts++
			t.Error("stale contract dispatched")
			return
		}
		if r.Header.Get("X-Skill-Approval-Token") != "" || r.Header.Get("X-Skill-Invocation-ID") != "" {
			t.Error("execution-only headers leaked to schema acquisition")
		}
		json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "visibility_id": "v", "id": "demo", "revision": "1", "name": "demo", "description": "math", "operations": []any{map[string]any{"id": "add", "description": "sum", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "number"}}, "required": []string{"a"}}}}})
	}))
	defer server.Close()
	command := newCommandWithStore(store)
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetArgs([]string{"--catalog", server.URL + "/api/v1/skills", "--catalog-token-env", "REVIEW_CATALOG_TOKEN", "call", "demo.add", "a=2", "--expect-contract", "sha256:" + strings.Repeat("0", 64), "--approval-credential", "approval"})
	e := command.Execute()
	if e == nil || store.reads != 0 || posts != 0 || !strings.Contains(out.String(), "CONTRACT_CHANGED") {
		t.Fatal("approval read before validated current contract", out.String(), e, store.reads, posts)
	}
}
