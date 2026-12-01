package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestIntegratedTaskGatewayMetadataAndRecoveryHandles(t *testing.T) {
	const taskID = "task_0123456789abcdef0123456789abcdef_0123456789abcdef0123456789abcdef"
	const invocationID = "inv_0123456789abcdef0123456789abcdef"
	for _, kind := range []string{"gateway", "task", "composite"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("SKILL_CLI_HOME", t.TempDir())
			o := &options{profileID: "immutable-selected-profile", maxBytes: 8192, maxOutputBytes: 256, storeResult: true, resultTTL: time.Hour, resultQuota: 1 << 20, pretty: true, invocationAttempted: true}
			meta := map[string]any{}
			if kind != "task" {
				meta["gateway"] = map[string]any{"invocation_id": invocationID, "deduplication": "recorded", "invocation_attempted": true}
			}
			if kind != "gateway" {
				o.taskRecoveryID = taskID
			}
			data := map[string]any{"id": taskID, "payload": strings.Repeat("body", 100)}
			raw, e := captureOutput(t, o, capability.WithMetadata{Data: data, Meta: meta}, nil)
			if e == nil || len(raw) > 256 || !bytes.Contains(raw, []byte("result_")) {
				t.Fatal("bounded recovery receipt invalid", string(raw), e)
			}
			if kind != "gateway" && !bytes.Contains(raw, []byte(taskID)) {
				t.Fatal("new task ID lost", string(raw))
			}
			if kind == "gateway" && !bytes.Contains(raw, []byte(invocationID)) {
				t.Fatal("gateway ID lost", string(raw))
			}
			var envelope struct {
				Data map[string]any `json:"data"`
			}
			if json.Unmarshal(raw, &envelope) != nil {
				t.Fatal(string(raw))
			}
			ref, _ := envelope.Data["ref"].(string)
			store, e := resultStore(o)
			if e != nil {
				t.Fatal(e)
			}
			saved, e := store.Get(context.Background(), ref)
			if e != nil {
				t.Fatal(e)
			}
			if kind != "task" && !bytes.Contains(saved, []byte(invocationID)) {
				t.Fatal("metadata lost from stored original envelope", string(saved))
			}
			o.profileID = "other-immutable-profile"
			other, _ := resultStore(o)
			if _, e = other.Get(context.Background(), ref); e == nil {
				t.Fatal("result profile scope lost")
			}
		})
	}
}

func TestIntegratedTaskContractIsProgressivelyInspectable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	if e := os.WriteFile(filepath.Join(home, "settings.json"), []byte("broken-private-settings"), 0600); e != nil {
		t.Fatal(e)
	}
	cmd := newCommandWithStore(noCredentialReads{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--profile", "missing-profile", "--catalog-credential", "private-alias", "capabilities", "task", "start"})
	if e := cmd.Execute(); e != nil {
		t.Fatal(e, out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"command":"skill-cli task start"`)) || !bytes.Contains(out.Bytes(), []byte(`"name":"expect-contract"`)) || bytes.Contains(out.Bytes(), []byte("private-alias")) {
		t.Fatal("task command contract read settings/credentials or missed registered flags", out.String())
	}
}
