package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/outputs"
	"github.com/wolvever/skill-cli/internal/resultstore"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

func addOutputFlags(root *cobra.Command, o *options) {
	f := root.PersistentFlags()
	f.StringArrayVar(&o.selectPaths, "select", nil, "Select an explicit JSON pointer relative to result data; repeat for multiple paths")
	f.StringVar(&o.outputFile, "output-file", "", "Atomically save the selected JSON envelope; no overwrite by default")
	f.BoolVar(&o.overwriteOutput, "overwrite", false, "Explicitly replace --output-file if it is a regular file")
	f.BoolVar(&o.storeResult, "store-result", false, "Save selected envelope in the private local expiring result store; print an opaque handle")
	f.Int64Var(&o.maxOutputBytes, "max-output-bytes", 0, "Whole printed JSON byte limit after selection; 0 inherits max-bytes, explicit minimum256")
	f.DurationVar(&o.resultTTL, "result-ttl", resultstore.DefaultTTL, "Stored result lifetime (1s to7d); only used with store-result")
	f.Int64Var(&o.resultQuota, "result-quota", resultstore.DefaultQuota, "Per-profile result store byte quota (1 to1073741824)")
}
func validateOutput(o *options) error {
	if outputs.ValidatePaths(o.selectPaths) != nil {
		return capability.InvalidArgument("select requires at most32 distinct RFC6901 pointers, depth32, total4096 bytes; no wildcard or expressions")
	}
	if o.maxOutputBytes != 0 && (o.maxOutputBytes < 256 || o.maxOutputBytes > 1<<30) {
		return capability.InvalidArgument("max-output-bytes must be0 or256 to1073741824")
	}
	if o.maxOutputBytes == 0 && o.maxBytes > 0 && o.maxBytes < 256 {
		return capability.InvalidArgument("max-bytes below256 requires an explicit max-output-bytes of at least256")
	}
	if o.outputFile != "" && o.storeResult {
		return capability.InvalidArgument("output-file and store-result cannot combine")
	}
	if o.overwriteOutput && o.outputFile == "" && (o.transfer == nil || o.transfer.download == "") {
		return capability.InvalidArgument("overwrite requires output-file or download")
	}
	if o.outputFile != "" {
		if e := outputs.CheckFile(o.outputFile, o.overwriteOutput); e != nil {
			return capability.InvalidArgument(e.Error())
		}
	}
	if o.storeResult && (o.resultTTL < time.Second || o.resultTTL > 7*24*time.Hour || o.resultQuota < 1 || o.resultQuota > 1<<30) {
		return capability.InvalidArgument("result TTL must be1s to7d and quota1 to1073741824 bytes")
	}
	return nil
}
func preflightOutput(ctx context.Context, o *options) error {
	if e := validateOutput(o); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if o.outputFile != "" {
		if e := outputs.ProbeFile(o.outputFile, o.overwriteOutput); e != nil {
			return capability.InvalidArgument(e.Error())
		}
	}
	if o.storeResult {
		store, e := resultStore(o)
		if e != nil {
			return resultStoreFault(e)
		}
		if e = store.Probe(ctx); e != nil {
			return resultStoreFault(e)
		}
	}
	return nil
}
func resultStore(o *options) (*resultstore.Store, error) {
	base := os.Getenv("SKILL_CLI_HOME")
	if base == "" {
		var e error
		if base, e = hostutil.CacheRoot(); e != nil {
			return nil, e
		}
	}
	ttl, quota := o.resultTTL, o.resultQuota
	if ttl == 0 {
		ttl = resultstore.DefaultTTL
	}
	if quota == 0 {
		quota = resultstore.DefaultQuota
	}
	return resultstore.New(resultstore.Options{Dir: filepath.Join(base, "results"), Profile: o.profileID, TTL: ttl, Quota: quota, MaxBytes: o.maxBytes})
}
func storedFault(raw []byte) error {
	var e capability.Envelope
	if json.Unmarshal(raw, &e) != nil {
		return capability.NewFault("RESULT_CORRUPT", "stored envelope is invalid", "Delete the invalid result handle.", nil)
	}
	if !e.OK {
		return capability.NewFault(e.Code, e.Error, e.Hint, nil)
	}
	return nil
}
func outputFault(original error, message string) error {
	hint := "Execution may already have completed. Inspect the original outcome; do not replay a mutation to recover its output."
	if original != nil {
		code, oldHint := capability.ErrorDetails(original)
		return capability.NewFault(code, original.Error(), oldHint+" Output delivery failed: "+message+" "+hint, nil)
	}
	return capability.NewFault("RESULT_OUTPUT_FAILED", message, hint, nil)
}
func printOutput(c *cobra.Command, o *options, raw []byte, original error) error {
	if original == nil {
		original = storedFault(raw)
	}
	var sourceEnvelope capability.Envelope
	_ = json.Unmarshal(raw, &sourceEnvelope)
	encode := func(data any, err error) []byte {
		return capability.Encode(capability.WithMetadata{Data: data, Meta: sourceEnvelope.Meta}, err)
	}
	originalOK := original == nil
	originalCode := "OK"
	if original != nil {
		originalCode, _ = capability.ErrorDetails(original)
	}
	receipt := map[string]any{}
	fail := func(message string) {
		original = outputFault(original, message)
		receipt = map[string]any{"invocation_attempted": o.invocationAttempted, "outcome": map[string]any{"ok": originalOK, "code": originalCode}}
		if taskqueue.ValidID(o.taskRecoveryID) {
			receipt["task_id"] = o.taskRecoveryID
		}
		raw = encode(receipt, original)
	}
	selected, e := outputs.Select(raw, o.selectPaths, o.maxBytes)
	if e != nil {
		fail(e.Error())
	} else {
		raw = selected
		if o.outputFile != "" {
			fileBytes, formatErr := outputs.Format(raw, o.pretty, o.maxBytes-1)
			if formatErr != nil {
				fail("formatted output file exceeds max-bytes")
			} else if e = outputs.WriteFile(o.outputFile, append(fileBytes, '\n'), o.overwriteOutput); e != nil {
				fail(e.Error())
			} else {
				receipt = map[string]any{"saved": true, "bytes": len(fileBytes) + 1}
				if taskqueue.ValidID(o.taskRecoveryID) {
					receipt["task_id"] = o.taskRecoveryID
				}
				raw = encode(receipt, original)
			}
		} else if o.storeResult {
			store, e := resultStore(o)
			if e != nil {
				fail("result store is unavailable")
			} else {
				meta, e := store.Put(c.Context(), raw)
				if e != nil {
					fail(e.Error())
				} else {
					receipt = map[string]any{"ref": meta.Ref, "bytes": meta.Bytes, "created_at": meta.Created, "expires_at": meta.Expires}
					if taskqueue.ValidID(o.taskRecoveryID) {
						receipt["task_id"] = o.taskRecoveryID
					}
					raw = encode(receipt, original)
				}
			}
		}
	}
	limit := o.maxOutputBytes
	if limit == 0 {
		limit = o.maxBytes
	}
	b, formatErr := outputs.Format(raw, o.pretty, limit-1)
	if formatErr != nil {
		original = outputFault(original, "printed JSON exceeds max-output-bytes")
		code, _ := capability.ErrorDetails(original)
		if len(code) > 32 {
			code = "UPSTREAM_ERROR"
		}
		compact := map[string]any{"invocation_attempted": o.invocationAttempted, "outcome_ok": originalOK}
		if taskqueue.ValidID(o.taskRecoveryID) {
			compact["task_id"] = o.taskRecoveryID
		}
		if gateway, ok := sourceEnvelope.Meta["gateway"].(map[string]any); ok {
			if id, ok := gateway["invocation_id"].(string); ok && len(id) == 36 {
				compact["invocation_id"] = id
			}
		}
		if ref, ok := receipt["ref"]; ok {
			compact["ref"] = ref
		}
		b, _ = json.Marshal(map[string]any{"ok": false, "code": code, "data": compact, "hint": "Inspect the outcome; do not replay a mutation."})
		if int64(len(b))+1 > limit {
			// Prioritize recovery handles and the original outcome over prose.
			b, _ = json.Marshal(map[string]any{"ok": false, "code": code, "data": compact})
		}
		if int64(len(b))+1 > limit {
			// IDs are fixed-size, but caller-supplied fault codes may be long.
			b, _ = json.Marshal(map[string]any{"ok": false, "code": "RESULT_OUTPUT_FAILED", "data": compact})
		}
		if int64(len(b))+1 > limit && taskqueue.ValidID(o.taskRecoveryID) && compact["ref"] != nil {
			// A future composite response can contain three IDs. Prioritize the
			// newly created task and local result handles over prior invocation ID.
			delete(compact, "invocation_id")
			b, _ = json.Marshal(map[string]any{"ok": false, "code": "RESULT_OUTPUT_FAILED", "data": compact})
		}
		if int64(len(b))+1 > limit {
			b = []byte(`{"ok":false,"code":"RESPONSE_TOO_LARGE"}`)
		}
		if int64(len(b))+1 > limit {
			b = []byte(`{"ok":false}`)
		}
	}
	if _, e = fmt.Fprintln(c.OutOrStdout(), string(b)); e != nil {
		return &printedError{outputFault(original, "stdout write failed")}
	}
	if original != nil {
		return &printedError{original}
	}
	return nil
}

func resultCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "result", Short: "Read or delete explicit local, profile-scoped expiring results"}
	root.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		store, e := resultStore(o)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		data, e := store.List(c.Context())
		return printResult(c, o, data, resultStoreFault(e))
	}})
	root.AddCommand(&cobra.Command{Use: "get <ref>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		store, e := resultStore(o)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		raw, e := store.Get(c.Context(), a[0])
		if e != nil {
			return printResult(c, o, nil, resultStoreFault(e))
		}
		return printOutput(c, o, raw, storedFault(raw))
	}})
	root.AddCommand(&cobra.Command{Use: "delete <ref>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		store, e := resultStore(o)
		if e != nil {
			return printResult(c, o, nil, e)
		}
		e = store.Delete(c.Context(), a[0])
		return printResult(c, o, map[string]any{"deleted": e == nil}, resultStoreFault(e))
	}})
	return root
}
func resultStoreFault(e error) error {
	if e == nil {
		return nil
	}
	code := "RESULT_STORE_FAILED"
	switch {
	case errors.Is(e, resultstore.ErrNotFound):
		code = "NOT_FOUND"
	case errors.Is(e, resultstore.ErrCorrupt):
		code = "RESULT_CORRUPT"
	case errors.Is(e, resultstore.ErrTooLarge):
		code = "RESPONSE_TOO_LARGE"
	case errors.Is(e, resultstore.ErrQuota):
		code = "RESULT_QUOTA_EXCEEDED"
	}
	return capability.NewFault(code, e.Error(), "Use result list/delete; increase explicit limits only if needed. Stored files do not revoke upstream access.", nil)
}
