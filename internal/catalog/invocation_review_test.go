package catalog_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
)

func TestReviewContradictoryInvocationHeadersNeverConfirmDedup(t *testing.T) {
	for _, kind := range []string{"id", "dedup"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Add("X-Skill-Invocation-ID", invocation)
				w.Header().Add("X-Skill-Deduplication", "recorded")
				if kind == "id" {
					w.Header().Add("X-Skill-Invocation-ID", "inv_ffffffffffffffffffffffffffffffff")
				} else {
					w.Header().Add("X-Skill-Deduplication", "replayed")
				}
				fmt.Fprint(w, `{"ok":true,"data":{"revision":"7","result":{"sum":5}}}`)
			}))
			defer server.Close()
			client := newClient(t, server.URL+"/api/v1/skills", "synthetic-token", t.TempDir(), 0)
			data, e := client.InvokeDetailed(context.Background(), "demo", "add", "7", nil, catalog.InvocationOptions{ID: invocation})
			out := string(capability.Encode(data, e))
			if e == nil || !strings.Contains(out, `"deduplication":"not_confirmed"`) || calls.Load() != 1 {
				t.Fatal("contradictory headers confirmed deduplication", out, e, calls.Load())
			}
		})
	}
}
