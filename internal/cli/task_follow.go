package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

const taskFollowInterval = 250 * time.Millisecond

// taskExchange performs one observation or explicit lifecycle request. It never
// retries: only the caller's validated TASK_PENDING path can issue another wait.
func taskExchange(ctx context.Context, client *http.Client, o *options, token string, raw []byte) (capability.Envelope, int, error) {
	var envelope capability.Envelope
	request, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(o.gateway, "/")+"/v1/tasks", bytes.NewReader(raw))
	if err != nil {
		return envelope, 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	hostutil.SetRequestID(request)
	response, err := client.Do(request)
	if err != nil {
		return envelope, 0, capability.NewFault("TASK_OUTCOME_UNKNOWN", "task gateway request failed", "The task may already be accepted or completed. Wait/status failures do not cancel work; inspect the existing task and do not submit a duplicate mutation.", nil)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		code := "AUTH_FAILED"
		if response.StatusCode == http.StatusForbidden {
			code = "PERMISSION_DENIED"
		}
		return capability.Envelope{OK: false, Code: code, Error: "task gateway request was not authorized"}, response.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, o.maxBytes+1))
	if err != nil || int64(len(body)) > o.maxBytes {
		return envelope, response.StatusCode, capability.NewFault("TASK_OUTCOME_UNKNOWN", "task response unavailable or too large", "The task may already be accepted or completed. Do not start a duplicate mutation.", nil)
	}
	var marker struct {
		OK *bool `json:"ok"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if json.Unmarshal(body, &marker) != nil || marker.OK == nil || decoder.Decode(&envelope) != nil || decoder.Decode(new(any)) != io.EOF {
		return envelope, response.StatusCode, invalidTaskObservation()
	}
	return envelope, response.StatusCode, nil
}

func followTaskSnapshot(value any, id string) (map[string]any, bool) {
	data, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	task, ok := data["task"].(map[string]any)
	if !ok || task["id"] != id {
		return nil, false
	}
	state, ok := task["state"].(string)
	if !ok {
		return nil, false
	}
	switch state {
	case "queued", "running", "cancelling", "succeeded", "failed", "cancelled", "unknown":
	default:
		return nil, false
	}
	generation, ok := task["generation"].(json.Number)
	if !ok {
		return nil, false
	}
	number, err := strconv.ParseUint(generation.String(), 10, 64)
	if err != nil || number == 0 {
		return nil, false
	}
	if _, ok := task["invocation_attempted"].(bool); !ok {
		return nil, false
	}
	if _, ok := task["result_available"].(bool); !ok {
		return nil, false
	}
	return task, true
}
func terminalFollowState(state string) bool {
	return state == "succeeded" || state == "failed" || state == "cancelled" || state == "unknown"
}
func invalidTaskObservation() error {
	return capability.NewFault("TASK_OUTCOME_UNKNOWN", "invalid or mismatched task observation response", "Inspect the existing task ID; no replacement task was started.", nil)
}
func taskFollowPause(ctx context.Context) error {
	timer := time.NewTimer(taskFollowInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func printFollowObservation(c *cobra.Command, o *options, id string, last map[string]any, cause error) error {
	code, hint := capability.ErrorDetails(cause)
	message := cause.Error()
	if errors.Is(cause, context.Canceled) {
		code = "CANCELLED"
		message = "task observation was interrupted"
	} else if errors.Is(cause, context.DeadlineExceeded) {
		code = "TIMEOUT"
		message = "total task observation timeout reached"
	}
	data := map[string]any{"task_id": id, "observation_stopped": true}
	if last != nil {
		data["last_observed_task"] = last
	}
	return printResult(c, o, data, capability.NewFault(code, message, hint+" Observation only stopped; this client did not cancel or restart the task. Resume wait with the same task_id.", cause))
}
