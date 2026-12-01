package catalog_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
)

const invocation = "inv_0123456789abcdef0123456789abcdef"

func TestInvocationContractAckAndCredentialScope(t *testing.T) {
	for _, ack := range []string{"", "recorded", "replayed", "mismatch", "bad"} {
		t.Run(ack, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/api/v1/skills/demo/invoke" || r.Header.Get("X-Skill-Invocation-ID") != invocation || r.Header.Get("X-Skill-Approval-Token") != "approval-secret" {
					t.Error("bad invocation headers")
				}
				if ack != "" {
					w.Header().Set("X-Skill-Invocation-ID", invocation)
					w.Header().Set("X-Skill-Deduplication", ack)
				}
				if ack == "mismatch" {
					w.Header().Set("X-Skill-Invocation-ID", "inv_ffffffffffffffffffffffffffffffff")
					w.Header().Set("X-Skill-Deduplication", "recorded")
				}
				fmt.Fprint(w, `{"ok":true,"data":{"revision":"7","result":{"sum":5,"reflected":"synthetic-token approval-secret"}}}`)
			}))
			defer s.Close()
			c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
			data, err := c.InvokeDetailed(context.Background(), "demo", "add", "7", nil, catalog.InvocationOptions{ID: invocation, ApprovalToken: "approval-secret"})
			raw := capability.Encode(data, err)
			if calls.Load() != 1 || strings.Contains(string(raw), "synthetic-token") || strings.Contains(string(raw), "approval-secret") {
				t.Fatalf("replayed or reflected: %s", raw)
			}
			var env struct {
				OK   bool           `json:"ok"`
				Data map[string]any `json:"data"`
				Meta struct {
					Gateway map[string]any `json:"gateway"`
				} `json:"meta"`
			}
			if json.Unmarshal(raw, &env) != nil {
				t.Fatal(string(raw))
			}
			bad := ack == "bad" || ack == "mismatch"
			if env.OK == bad || env.Meta.Gateway["invocation_id"] != invocation {
				t.Fatal(string(raw))
			}
			want := ack
			if want == "" || bad {
				want = "not_confirmed"
			}
			if env.Meta.Gateway["deduplication"] != want {
				t.Fatal(string(raw))
			}
		})
	}
}
func TestInvocationRateApprovalAndUnknownNoRetry(t *testing.T) {
	for _, status := range []int{401, 403, 409, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "17")
				w.Header().Set("X-Skill-Approval-Request-ID", "approval_123")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"code":"APPROVAL_REQUIRED","error":"approval-secret","hint":"synthetic-token"}`)
			}))
			defer s.Close()
			c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
			data, err := c.InvokeDetailed(context.Background(), "demo", "add", "7", nil, catalog.InvocationOptions{ID: invocation, ApprovalToken: "approval-secret"})
			if err == nil || calls.Load() != 1 {
				t.Fatal(err, calls.Load())
			}
			raw := string(capability.Encode(data, err))
			if strings.Contains(raw, "approval-secret") || strings.Contains(raw, "synthetic-token") || !strings.Contains(raw, `"retry_after_seconds":17`) || !strings.Contains(raw, `"approval_request_id":"approval_123"`) || !strings.Contains(raw, `"deduplication":"not_confirmed"`) {
				t.Fatal(raw)
			}
		})
	}
}
func TestInvocationInvalidInputsDoNotDispatchAndMetadataDoesNotLeak(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Skill-Approval-Token") != "" || r.Header.Get("X-Skill-Invocation-ID") != "" {
			t.Error("invocation credentials leaked to metadata")
		}
		fmt.Fprint(w, `{"schema_version":1,"visibility_id":"v","items":[],"next_cursor":null}`)
	}))
	defer s.Close()
	c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
	for _, o := range []catalog.InvocationOptions{{ID: "secret\r\nX:a"}, {ID: invocation, ApprovalToken: "bad\nheader"}} {
		if _, err := c.InvokeDetailed(context.Background(), "demo", "add", "7", nil, o); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("dispatched invalid input")
	}
	_, err := c.Search(context.Background(), "", 5, "")
	if err != nil || calls.Load() != 1 {
		t.Fatal(err)
	}
}
func TestInvocationDisconnectIsUnknownAndGeneratedID(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !catalog.ValidInvocationID(r.Header.Get("X-Skill-Invocation-ID")) {
			t.Error("no generated ID")
		}
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer s.Close()
	c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	v, err := c.InvokeDetailed(ctx, "demo", "add", "7", nil, catalog.InvocationOptions{})
	raw := string(capability.Encode(v, err))
	if err == nil || calls.Load() != 1 || !strings.Contains(raw, `"invocation_attempted":true`) || !strings.Contains(raw, `"deduplication":"not_confirmed"`) {
		t.Fatal(raw, calls.Load())
	}
}
func TestRevisionRejectionRequiresHTTP409(t *testing.T) {
	for _, status := range []int{200, 409, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				fmt.Fprint(w, `{"ok":false,"code":"REVISION_CHANGED","data":{"note":"provider already attempted work"}}`)
			}))
			defer s.Close()
			c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
			v, err := c.InvokeDetailed(context.Background(), "demo", "add", "7", nil, catalog.InvocationOptions{ID: invocation})
			code, _ := capability.ErrorDetails(err)
			if err == nil || calls.Load() != 1 {
				t.Fatal(err)
			}
			if (code == "REVISION_CHANGED") != (status == 409) {
				t.Fatal("misrepresented unknown outcome as revision rejection", code, string(capability.Encode(v, err)))
			}
		})
	}
}
func TestInvocationAcknowledgmentMustBeUnambiguous(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("X-Skill-Invocation-ID", invocation)
		w.Header().Add("X-Skill-Invocation-ID", "inv_ffffffffffffffffffffffffffffffff")
		w.Header().Set("X-Skill-Deduplication", "recorded")
		fmt.Fprint(w, `{"ok":true,"data":{"revision":"7","result":{"sum":5}}}`)
	}))
	defer s.Close()
	c := newClient(t, s.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
	v, err := c.InvokeDetailed(context.Background(), "demo", "add", "7", nil, catalog.InvocationOptions{ID: invocation})
	raw := string(capability.Encode(v, err))
	if err == nil || !strings.Contains(raw, `"deduplication":"not_confirmed"`) {
		t.Fatal(raw)
	}
}
