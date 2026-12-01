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

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/resultstore"
)

func captureOutput(t *testing.T, o *options, data any, original error) ([]byte, error) {
	t.Helper()
	var out bytes.Buffer
	c := &cobra.Command{Use: "call"}
	c.SetContext(context.Background())
	c.SetOut(&out)
	e := printResult(c, o, data, original)
	return out.Bytes(), e
}
func TestOutputProjectionErrorIntegrityAndBudget(t *testing.T) {
	o := &options{maxBytes: 1 << 20, maxOutputBytes: 256, selectPaths: []string{"/wanted"}, invocationAttempted: true, pretty: true}
	raw, e := captureOutput(t, o, map[string]any{"wanted": map[string]any{"n": 42}, "large": strings.Repeat("discard", 1000)}, nil)
	if e != nil || strings.Contains(string(raw), "discard") || !bytes.Contains(raw, []byte(`"n": 42`)) {
		t.Fatal(string(raw), e)
	}
	original := capability.NewFault("TOOL_ERROR", "format invalid", "correct the number string", nil)
	raw, e = captureOutput(t, o, map[string]any{"wanted": "guidance", "other": "hidden"}, original)
	if e == nil || !bytes.Contains(raw, []byte(`"ok": false`)) || !bytes.Contains(raw, []byte(`TOOL_ERROR`)) {
		t.Fatal(string(raw), e)
	}
	o.selectPaths = []string{"/missing"}
	raw, e = captureOutput(t, o, map[string]any{"wanted": "x"}, nil)
	if e == nil || strings.Contains(string(raw), `"ok":true`) || !bytes.Contains(raw, []byte(`invocation_attempted`)) || !bytes.Contains(raw, []byte(`do not replay`)) {
		t.Fatal(string(raw), e)
	}
	o.selectPaths = nil
	raw, e = captureOutput(t, o, strings.Repeat("large", 2000), nil)
	if e == nil || len(raw) > 256 {
		t.Fatal("whole output exceeds budget", len(raw), e)
	}
}
func TestOutputFilesStoreAndPostInvokeFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	o := &options{maxBytes: 1 << 20, outputFile: filepath.Join(home, "out.json"), selectPaths: []string{"/value"}, invocationAttempted: true}
	if e := preflightOutput(context.Background(), o); e != nil {
		t.Fatal(e)
	}
	// Simulate a destination appearing after preflight and a business invocation.
	if e := os.WriteFile(o.outputFile, []byte("existing"), 0600); e != nil {
		t.Fatal(e)
	}
	raw, e := captureOutput(t, o, map[string]any{"value": 42}, nil)
	if e == nil || !bytes.Contains(raw, []byte("invocation_attempted")) || !bytes.Contains(raw, []byte("do not replay")) {
		t.Fatal(string(raw), e)
	}
	saved, _ := os.ReadFile(o.outputFile)
	if string(saved) != "existing" {
		t.Fatal("clobbered competing writer")
	}
	o.overwriteOutput = true
	raw, e = captureOutput(t, o, map[string]any{"value": 42}, nil)
	if e != nil {
		t.Fatal(e, string(raw))
	}
	saved, _ = os.ReadFile(o.outputFile)
	if !bytes.Contains(saved, []byte(`"data":42`)) {
		t.Fatal(string(saved))
	}
	o.outputFile = ""
	o.overwriteOutput = false
	o.storeResult = true
	o.resultTTL = time.Hour
	o.resultQuota = resultstore.DefaultQuota
	o.selectPaths = nil
	original := capability.NewFault("TOOL_ERROR", "failed as designed", "fix arguments", nil)
	raw, e = captureOutput(t, o, map[string]any{"number": "42"}, original)
	if e == nil {
		t.Fatal("stored tool failure turned success")
	}
	var envelope struct {
		OK   bool
		Data struct {
			Ref string `json:"ref"`
		}
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.OK || envelope.Data.Ref == "" {
		t.Fatal(string(raw))
	}
	store, e := resultStore(o)
	if e != nil {
		t.Fatal(e)
	}
	payload, e := store.Get(context.Background(), envelope.Data.Ref)
	if e != nil || storedFault(payload) == nil {
		t.Fatal("stored failure lost", string(payload), e)
	}
	o.profileID = "another-profile"
	other, _ := resultStore(o)
	if _, e = other.Get(context.Background(), envelope.Data.Ref); e == nil {
		t.Fatal("cross profile result read")
	}
}
