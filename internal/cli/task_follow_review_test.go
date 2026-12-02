package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewFollowLostObservationResponseDoesNotRetryOrLoseID(t *testing.T) {
	var calls atomic.Int32
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req taskRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Action != "wait" || req.ID != followTestID {
			t.Error("not same task observation", req)
		}
		conn, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		conn.Close()
	}, true, time.Second, "")
	if err == nil || calls.Load() != 1 || !strings.Contains(out, followTestID) || !strings.Contains(out, "observation_stopped") {
		t.Fatal("lost response retried or recovery ID lost", calls.Load(), out, err)
	}
}

func TestReviewFollowServerWaitIsClampedToOverallDeadline(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("FOLLOW_TOKEN", strings.Repeat("x", 32))
	var calls atomic.Int32
	var wait atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req taskRequest
		json.NewDecoder(r.Body).Decode(&req)
		wait.Store(req.WaitMillis)
		w.WriteHeader(422)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TASK_PENDING", "error": "pending", "data": followFixture("running")})
	}))
	defer server.Close()
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--gateway", server.URL, "--gateway-token-env", "FOLLOW_TOKEN", "--timeout", "120ms", "task", "wait", followTestID, "--wait-timeout", "30s", "--follow"})
	err := cmd.Execute()
	if err == nil || calls.Load() != 1 || wait.Load() < 1 || wait.Load() > 120 || !strings.Contains(out.String(), "TIMEOUT") || !strings.Contains(out.String(), followTestID) {
		t.Fatal("wait exceeded deadline or recovery missing", wait.Load(), calls.Load(), out.String(), err)
	}
}

func TestReviewFollowRejectsFractionalGenerationWithoutPolling(t *testing.T) {
	var calls atomic.Int32
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fixture := followFixture("running")
		fixture["task"].(map[string]any)["generation"] = 1.5
		w.WriteHeader(422)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TASK_PENDING", "error": "pending", "data": fixture})
	}, true, time.Second, "")
	if err == nil || calls.Load() != 1 || !strings.Contains(out, followTestID) {
		t.Fatal("invalid observation accepted", calls.Load(), out, err)
	}
}

func TestReviewFollowRejectsGenerationChangeForSameTaskID(t *testing.T) {
	var calls atomic.Int32
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		fixture := followFixture("running")
		if n > 1 {
			fixture["task"].(map[string]any)["generation"] = 2
		}
		w.WriteHeader(422)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TASK_PENDING", "error": "pending", "data": fixture})
	}, true, time.Second, "")
	if err == nil || calls.Load() != 2 || !strings.Contains(out, followTestID) || !strings.Contains(out, "TASK_OUTCOME_UNKNOWN") {
		t.Fatal("sameID generation changed without stopping", calls.Load(), out, err)
	}
}

func TestReviewFollowBareUnauthorizedStopsWithRecoveryID(t *testing.T) {
	var calls atomic.Int32
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(401) }, true, time.Second, "")
	if err == nil || calls.Load() != 1 || !strings.Contains(out, followTestID) || !strings.Contains(out, "AUTH_FAILED") {
		t.Fatal("bare authentication refusal misclassified or retried", calls.Load(), out, err)
	}
}
