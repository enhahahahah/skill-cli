package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReviewPaginationOpaqueURLCursorCannotChangeAuthority(t *testing.T) {
	var calls, foreignCalls atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignCalls.Add(1) }))
	defer foreign.Close()
	cursor := foreign.URL + "/steal?token=opaque&x=1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("X-API-Key") != "synthetic-key" {
			t.Error("provider auth missing")
		}
		if n == 1 {
			json.NewEncoder(w).Encode(map[string]any{"items": []int{1}, "next": cursor})
		} else {
			if r.URL.Query().Get("cursor") != cursor {
				t.Error("opaque URL cursor changed")
			}
			io.WriteString(w, `{"items":[2],"next":null}`)
		}
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	value, err := runtime.Execute(context.Background(), pageRequest())
	if err != nil || !value.(PageResult).Complete || calls.Load() != 2 || foreignCalls.Load() != 0 {
		t.Fatal("cursor interpreted as target", err, calls.Load(), foreignCalls.Load())
	}
}

func TestReviewPaginationEncodedInitialCredentialsAndDuplicateCursorRejected(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	for _, query := range []string{"cursor=a&%63ursor=b", "%74oken=secret", "%61ccess_token=secret", "X-Amz-Signature=secret"} {
		req := pageRequest()
		req.Path = "/records?" + query
		if _, err := runtime.Execute(context.Background(), req); err == nil {
			t.Error("unsafe initial query accepted", query)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unsafe query reached provider", calls.Load())
	}
}

func TestReviewPaginationLinkKeepsOriginalWireAndRejectsEscapedPathAlias(t *testing.T) {
	for _, alias := range []bool{false, true} {
		t.Run(fmt.Sprint(alias), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if !strings.HasPrefix(r.URL.RawQuery, "filter=a%2Cb,c&other=1&other=2") {
					t.Error("original encoding/order changed", r.URL.RawQuery)
				}
				if n == 1 {
					target := "?filter=a%2Cb%2Cc&other=1&other=2&page=two"
					if alias {
						target = "/v1/%72ecords" + target
					}
					w.Header().Set("Link", "<"+target+">; rel=\"next\"")
					w.Header().Set("Set-Cookie", "unexpected=secret")
				} else if r.Header.Get("Cookie") != "" {
					t.Error("response cookie became ambient authentication")
				}
				io.WriteString(w, `{"items":[1]}`)
			}))
			defer server.Close()
			runtime := paginationRuntime(server.URL, PaginationRule{Mode: "link", ItemsPointer: "/items", Parameter: "page"}, 4096)
			defer runtime.Close()
			req := pageRequest()
			req.Path = "/records?filter=a%2Cb,c&other=1&other=2"
			value, err := runtime.Execute(context.Background(), req)
			if alias {
				code, _ := ErrorDetails(err)
				if code != "PAGINATION_INVALID" || calls.Load() != 1 {
					t.Fatal("escaped-path alias followed", code, calls.Load())
				}
			} else if err != nil || !value.(PageResult).Complete || calls.Load() != 2 {
				t.Fatal(value, err, calls.Load())
			}
		})
	}
}

func TestReviewPaginationNumericZeroCursorContinuesAndFirstOversizeOmitsPage(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Has("cursor") {
			if r.URL.Query().Get("cursor") != "0" {
				t.Error("zero cursor changed")
			}
			io.WriteString(w, `{"items":[2],"next":null}`)
		} else {
			io.WriteString(w, `{"items":[1],"next":0}`)
		}
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	value, err := runtime.Execute(context.Background(), pageRequest())
	if err != nil || calls.Load() != 2 || !value.(PageResult).Complete {
		t.Fatal("zero treated as terminal", err, calls.Load())
	}
	small := paginationRuntime(server.URL, cursorRule(), 10)
	defer small.Close()
	before := calls.Load()
	value, err = small.Execute(context.Background(), pageRequest())
	page := value.(PageResult)
	code, _ := ErrorDetails(err)
	if code != "PAGINATION_LIMIT" || page.Complete || page.Pages != 0 || len(page.Items) != 0 || calls.Load() != before+1 {
		t.Fatal("first oversized page accepted or retried", page, err, calls.Load())
	}
}

func TestReviewPaginationDoesNotReplayGETAfterLostResponse(t *testing.T) {
	var calls, secondPage atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("cursor") == "" {
			io.WriteString(w, `{"items":[1],"next":"two"}`)
			return
		}
		if secondPage.Add(1) == 1 {
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			connection.Close()
			return
		}
		io.WriteString(w, `{"items":[2],"next":null}`)
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	_, err := runtime.Execute(context.Background(), pageRequest())
	if err == nil || secondPage.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("page GET replayed after upstream received it: calls=%d secondPage=%d err=%v", calls.Load(), secondPage.Load(), err)
	}
}
