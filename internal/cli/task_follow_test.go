package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const followTestID = "task_0123456789abcdef0123456789abcdef_0123456789abcdef0123456789abcdef"

func followFixture(state string) map[string]any {
	return map[string]any{"task": map[string]any{"id": followTestID, "state": state, "generation": 1, "invocation_attempted": state != "queued", "result_available": state == "succeeded" || state == "failed"}, "result": map[string]any{"sum": 5}}
}
func runFollow(t *testing.T, ctx context.Context, handler http.HandlerFunc, follow bool, timeout time.Duration, selectPath string) (string, error) {
	t.Helper()
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("FOLLOW_TOKEN", strings.Repeat("x", 32))
	server := httptest.NewServer(handler)
	defer server.Close()
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(ctx)
	args := []string{"--gateway", server.URL, "--gateway-token-env", "FOLLOW_TOKEN", "--timeout", timeout.String(), "task", "wait", followTestID, "--wait-timeout", "1ms"}
	if follow {
		args = append(args, "--follow")
	}
	if selectPath != "" {
		args = append(args, "--select", selectPath)
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}
func TestTaskFollowPendingToTerminalSingleOutputAndCadence(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failure], func(t *testing.T) {
			var mu sync.Mutex
			var times []time.Time
			out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
				var req taskRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Action != "wait" || req.ID != followTestID {
					t.Error("restarted or retargeted task", req)
				}
				mu.Lock()
				times = append(times, time.Now())
				n := len(times)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					w.WriteHeader(422)
					json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TASK_PENDING", "error": "pending", "data": followFixture("running")})
					return
				}
				if failure {
					w.WriteHeader(422)
					json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TOOL_ERROR", "error": "original tool error", "data": followFixture("failed")})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": followFixture("succeeded")})
			}, true, 3*time.Second, "")
			if failure != (err != nil) || strings.Count(strings.TrimSpace(out), "\n") != 0 || strings.Contains(out, "TASK_PENDING") {
				t.Fatal(out, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(times) != 2 || times[1].Sub(times[0]) < taskFollowInterval {
				t.Fatal("unbounded cadence or extra calls", times)
			}
			if failure && !strings.Contains(out, "original tool error") {
				t.Fatal(out)
			}
		})
	}
}
func TestTaskFollowStopsResumablyWithoutReplay(t *testing.T) {
	for _, kind := range []string{"default_pending", "unknown", "auth", "mismatch", "missing_generation", "cancel_before_response", "timeout", "select"} {
		t.Run(kind, func(t *testing.T) {
			var calls int
			ctx := context.Background()
			timeout := 2 * time.Second
			if kind == "timeout" {
				timeout = 80 * time.Millisecond
			}
			if kind == "cancel_before_response" {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			out, err := runFollow(t, ctx, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var req taskRequest
				json.NewDecoder(r.Body).Decode(&req)
				if req.Action != "wait" {
					t.Error(req)
				}
				data := followFixture("running")
				code := "TASK_PENDING"
				status := 422
				switch kind {
				case "unknown":
					code = "TASK_UNKNOWN"
					data = nil
				case "auth":
					code = "AUTH_FAILED"
					status = 401
					data = nil
				case "mismatch":
					data["task"].(map[string]any)["id"] = "wrong"
				case "missing_generation":
					delete(data["task"].(map[string]any), "generation")
				case "select":
					json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": followFixture("succeeded")})
					return
				}
				w.WriteHeader(status)
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": code, "error": code, "data": data})
			}, kind != "default_pending", timeout, map[bool]string{true: "/absent", false: ""}[kind == "select"])
			if err == nil {
				t.Fatal("expected failure", out)
			}
			if kind != "default_pending" && !strings.Contains(out, followTestID) {
				t.Fatal("lost recovery ID", out)
			}
			if calls > 1 {
				t.Fatal("replayed", calls)
			}
			if kind == "timeout" && !strings.Contains(out, "TIMEOUT") {
				t.Fatal(out)
			}
		})
	}
}
func TestTaskFollowTerminalPendingRace(t *testing.T) {
	calls := 0
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(422)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TASK_PENDING", "error": "pending", "data": followFixture("succeeded")})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": followFixture("succeeded")})
	}, true, 2*time.Second, "")
	if err != nil || calls != 2 || !strings.Contains(out, "sum") {
		t.Fatal(out, err, calls)
	}
}
func TestTaskFollowDeadlineBeforeFirstResponseKeepsID(t *testing.T) {
	var waitMillis int64
	out, err := runFollow(t, context.Background(), func(w http.ResponseWriter, r *http.Request) {
		var req taskRequest
		json.NewDecoder(r.Body).Decode(&req)
		waitMillis = req.WaitMillis
		<-r.Context().Done()
	}, true, 100*time.Millisecond, "")
	if err == nil || !strings.Contains(out, "TIMEOUT") || !strings.Contains(out, followTestID) || strings.Contains(out, "last_observed_task") || waitMillis < 1 {
		t.Fatal(out, err, waitMillis)
	}
}
func TestTaskFollowCapabilitiesAndValidation(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"capabilities", "task", "wait"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), `"follow"`) || !strings.Contains(out.String(), `"wait-timeout"`) {
		t.Fatal(out.String(), err)
	}
	for _, wait := range []string{"0s", "31s"} {
		cmd := NewCommand()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"task", "wait", followTestID, "--follow", "--wait-timeout", wait})
		if cmd.Execute() == nil {
			t.Fatal("accepted invalid wait", wait)
		}
	}
}
