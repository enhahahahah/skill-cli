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

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

func TestReviewOutputDeliveryRetainsOriginalToolFailure(t *testing.T) {
	for _, failure := range []string{"missing_selection", "file_race"} {
		t.Run(failure, func(t *testing.T) {
			o := &options{maxBytes: 4096, maxOutputBytes: 4096, invocationAttempted: true}
			if failure == "missing_selection" {
				o.selectPaths = []string{"/absent"}
			} else {
				o.outputFile = filepath.Join(t.TempDir(), "raced.json")
				if err := os.WriteFile(o.outputFile, []byte("winner"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := &cobra.Command{}
			var out bytes.Buffer
			cmd.SetOut(&out)
			original := capability.NewFault("TOOL_ERROR", "original tool failure", "correct the original arguments", nil)
			err := printResult(cmd, o, map[string]any{"secret": "large data"}, original)
			var envelope capability.Envelope
			if json.Unmarshal(out.Bytes(), &envelope) != nil {
				t.Fatal(out.String())
			}
			if err == nil || envelope.OK || envelope.Code != "TOOL_ERROR" || envelope.Error != "original tool failure" || !strings.Contains(envelope.Hint, "Output delivery failed") {
				t.Fatal(out.String(), err)
			}
			if bytes.Contains(out.Bytes(), []byte("large data")) {
				t.Fatal("delivery failure exposed unselected payload", out.String())
			}
			if failure == "file_race" {
				raw, _ := os.ReadFile(o.outputFile)
				if string(raw) != "winner" {
					t.Fatal("raced file overwritten")
				}
			}
		})
	}
}

func TestReviewBoundedOutputNeverFallsBackToWholePayload(t *testing.T) {
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := printResult(cmd, &options{maxBytes: 1 << 20, maxOutputBytes: 256, invocationAttempted: true}, map[string]any{"payload": strings.Repeat("PRIVATE", 1000)}, nil)
	if err == nil || out.Len() > 256 || !json.Valid(out.Bytes()) || bytes.Contains(out.Bytes(), []byte("PRIVATE")) {
		t.Fatal(out.Len(), out.String(), err)
	}
	var result struct {
		Code string         `json:"code"`
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(out.Bytes(), &result)
	if result.Code != "RESULT_OUTPUT_FAILED" || result.Data["invocation_attempted"] != true {
		t.Fatal(out.String())
	}
}

func TestReviewKnownOutputStorageErrorsPreventBusinessCall(t *testing.T) {
	for _, failure := range []string{"full_quota", "store_path_file", "existing_output", "tiny_budget"} {
		t.Run(failure, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("SKILL_CLI_HOME", home)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = w.Write([]byte(`{"done":true}`)) }))
			defer server.Close()
			cfg := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(cfg, []byte(`{"providers":{"rest":{"type":"http","url":"`+server.URL+`"}}}`), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"--config", cfg}
			switch failure {
			case "full_quota":
				args = append(args, "--store-result", "--result-quota", "1")
			case "store_path_file":
				if err := os.WriteFile(filepath.Join(home, "results"), []byte("block"), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--store-result")
			case "existing_output":
				file := filepath.Join(t.TempDir(), "existing.json")
				if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--output-file", file)
			case "tiny_budget":
				args = append(args, "--max-bytes", "128")
			}
			args = append(args, "call", "rest", "/mutate", "-X", "POST")
			cmd := NewCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil || calls.Load() != 0 {
				t.Fatal("known output failure reached business endpoint", calls.Load(), out.String(), err)
			}
		})
	}
}

func TestReviewMissingSelectAfterBusinessSuccessNeverReplays(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"receipt":"upstream-success-private"}`))
	}))
	defer server.Close()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"providers":{"rest":{"type":"http","url":"`+server.URL+`"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--config", cfg, "--select", "/absent", "call", "rest", "/mutate", "-X", "POST"})
	err := cmd.Execute()
	var envelope struct {
		OK   bool   `json:"ok"`
		Code string `json:"code"`
		Hint string `json:"hint"`
		Data struct {
			Attempted bool `json:"invocation_attempted"`
			Outcome   struct {
				OK   bool   `json:"ok"`
				Code string `json:"code"`
			} `json:"outcome"`
		} `json:"data"`
	}
	if json.Unmarshal(out.Bytes(), &envelope) != nil || err == nil || calls.Load() != 1 || envelope.OK || envelope.Code != "RESULT_OUTPUT_FAILED" || !envelope.Data.Outcome.OK || envelope.Data.Outcome.Code != "OK" || !strings.Contains(envelope.Hint, "do not replay") {
		t.Fatal(calls.Load(), out.String(), err)
	}
	if bytes.Contains(out.Bytes(), []byte("upstream-success-private")) {
		t.Fatal("missing selection exposed full response")
	}
}
