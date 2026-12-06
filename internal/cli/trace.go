package cli

import (
	"encoding/json"
	"github.com/wolvever/skill-cli/internal/capability"
	"io"
	"time"
)

func writeTrace(w io.Writer, id, action string, elapsed time.Duration, err error) {
	// Deliberately omit target and error text: both can contain user secrets.
	code := "OK"
	if err != nil {
		code, _ = capability.ErrorDetails(err)
		code = traceCode(code)
	}
	_ = json.NewEncoder(w).Encode(struct {
		RequestID string  `json:"request_id"`
		Action    string  `json:"action"`
		Code      string  `json:"code"`
		Duration  float64 `json:"duration_ms"`
	}{id, action, code, float64(elapsed) / float64(time.Millisecond)})
}

func traceCode(code string) string {
	switch code {
	case "PAGINATION_LIMIT", "PAGINATION_LOOP", "PAGINATION_INVALID", "OK", "INVALID_ARGUMENT", "AUTH_FAILED", "CONFIG_ERROR", "NOT_FOUND", "PERMISSION_DENIED", "TIMEOUT", "CANCELLED", "PROVIDER_UNAVAILABLE", "SCHEMA_UNSUPPORTED", "TOOL_ERROR", "RATE_LIMITED", "CONTRACT_CHANGED", "REVISION_CHANGED", "RUNTIME_CLOSED", "RESPONSE_TOO_LARGE", "CONNECTION_LOST", "UPSTREAM_ERROR":
		return code
	case "STREAM_STARTUP_TIMEOUT", "STREAM_IDLE_TIMEOUT", "STREAM_CONTENT_TYPE_MISMATCH", "STREAM_EVENT_TOO_LARGE", "STREAM_WRITE_ERROR", "STREAM_INTERRUPTED":
		return code
	}
	return "UPSTREAM_ERROR"
}
