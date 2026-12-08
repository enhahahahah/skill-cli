package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func paginationRuntime(server string, rule PaginationRule, maxBytes int64) *Runtime {
	return New(Config{Providers: map[string]ProviderConfig{"api": {Type: "http", URL: server + "/v1", Headers: map[string]string{"X-API-Key": "synthetic-key"}, Pagination: map[string]PaginationRule{"GET /records": rule}}}}, maxBytes)
}
func cursorRule() PaginationRule {
	return PaginationRule{Mode: "cursor", ItemsPointer: "/items", CursorPointer: "/next", Parameter: "cursor"}
}
func pageRequest() Request {
	return Request{Action: "request", Target: "api", Method: "GET", Path: "/records?tags=a%7Cb|c", Paginate: true}
}

func TestPaginationCursorPreservesWireQueryAndNumbers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/records" || !strings.HasPrefix(r.URL.RawQuery, "tags=a%7Cb|c") || r.Header.Get("X-API-Key") != "synthetic-key" {
			t.Error("authority, query encoding or auth changed", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			_, _ = w.Write([]byte(`{"items":[9007199254740993],"next":"two & /"}`))
		} else {
			if r.URL.Query().Get("cursor") != "two & /" {
				t.Error("cursor encoding")
			}
			_, _ = w.Write([]byte(`{"items":[2],"next":null}`))
		}
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	value, err := runtime.Execute(context.Background(), pageRequest())
	if err != nil {
		t.Fatal(err)
	}
	page := value.(PageResult)
	if !page.Complete || page.Pages != 2 || len(page.Items) != 2 || page.Items[0].(json.Number).String() != "9007199254740993" || calls.Load() != 2 {
		t.Fatal(page, calls.Load())
	}
}

func TestPaginationOneShotTransportUsesHTTP1EvenWhenHTTP2Offered(t *testing.T) {
	var protocol atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protocol.Store(int32(r.ProtoMajor))
		_, _ = w.Write([]byte(`{}`))
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client, err := httpClientWithPolicy(ProviderConfig{URL: server.URL}, 4096, true)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	transport := client.Transport.(*authTransport).next.(*http.Transport)
	if !transport.DisableKeepAlives || transport.Protocols == nil || !transport.Protocols.HTTP1() || transport.Protocols.HTTP2() {
		t.Fatal("pagination transport can reuse or negotiate retrying protocol")
	}
	// Trust the test CA without replacing the cloned transport's ALPN list.
	transport.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if protocol.Load() != 1 {
		t.Fatal("pagination unexpectedly negotiated HTTP2", protocol.Load())
	}
}

func TestPaginationBudgetsLoopsAndPartialErrors(t *testing.T) {
	cases := []struct {
		name, second, code   string
		limits               PaginationLimits
		bytes                int64
		wantCalls, wantItems int
	}{
		{name: "pages", second: `{"items":[3,4],"next":null}`, code: "PAGINATION_LIMIT", limits: PaginationLimits{MaxPages: 1}, bytes: 4096, wantCalls: 1, wantItems: 2},
		{name: "items", second: `{"items":[3,4],"next":null}`, code: "PAGINATION_LIMIT", limits: PaginationLimits{MaxItems: 3}, bytes: 4096, wantCalls: 2, wantItems: 3},
		{name: "bytes", second: `{"items":[3,4],"next":null}`, code: "PAGINATION_LIMIT", bytes: 40, wantCalls: 2, wantItems: 2},
		{name: "loop", second: `{"items":[3],"next":"two"}`, code: "PAGINATION_LOOP", bytes: 4096, wantCalls: 2, wantItems: 3},
		{name: "missing", second: `{"items":[3]}`, code: "PAGINATION_INVALID", bytes: 4096, wantCalls: 2, wantItems: 3},
		{name: "wrongcursor", second: `{"items":[3],"next":true}`, code: "PAGINATION_INVALID", bytes: 4096, wantCalls: 2, wantItems: 3},
		{name: "rate", code: "RATE_LIMITED", bytes: 4096, wantCalls: 2, wantItems: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n == 1 {
					_, _ = w.Write([]byte(`{"items":[1,2],"next":"two"}`))
					return
				}
				if tc.name == "rate" {
					w.WriteHeader(429)
					_, _ = w.Write([]byte(`{"error":"limited"}`))
					return
				}
				_, _ = w.Write([]byte(tc.second))
			}))
			defer server.Close()
			runtime := paginationRuntime(server.URL, cursorRule(), tc.bytes)
			defer runtime.Close()
			req := pageRequest()
			req.Pagination = tc.limits
			value, err := runtime.Execute(context.Background(), req)
			code, _ := ErrorDetails(err)
			page := value.(PageResult)
			if code != tc.code || page.Complete || page.Reason != tc.code || int(calls.Load()) != tc.wantCalls || len(page.Items) != tc.wantItems {
				t.Fatal(code, page, calls.Load(), err)
			}
			if tc.name == "rate" && (page.PageError == nil || page.PageError.Status != 429) {
				t.Fatal("upstream failure details lost")
			}
		})
	}
}

func TestPaginationLinkRestrictsOriginPathAndQueryAuthority(t *testing.T) {
	var foreignCalls atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignCalls.Add(1) }))
	defer foreign.Close()
	for _, target := range []string{foreign.URL + "/v1/records?tags=a%7Cb|c&page=2", "/admin?tags=a%7Cb|c&page=2", "?tags=changed&page=2", "?tags=a%7Cb|c&page=2&X-Amz-Signature=secret", "?tags=a%7Cb|c&page=2#fragment", "http://user:secret@127.0.0.1:1/v1/records?page=2"} {
		t.Run(target, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Link", "<"+target+">; rel=\"next\"")
				_, _ = w.Write([]byte(`{"items":[1]}`))
			}))
			defer server.Close()
			runtime := paginationRuntime(server.URL, PaginationRule{Mode: "link", ItemsPointer: "/items", Parameter: "page"}, 4096)
			defer runtime.Close()
			_, err := runtime.Execute(context.Background(), pageRequest())
			code, _ := ErrorDetails(err)
			if code != "PAGINATION_INVALID" || calls.Load() != 1 || foreignCalls.Load() != 0 {
				t.Fatal(code, calls.Load(), foreignCalls.Load(), err)
			}
		})
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", `<?tags=a%7Cb|c&page=2>; rel="next"`)
		}
		if !strings.HasPrefix(r.URL.RawQuery, "tags=a%7Cb|c") {
			t.Error("nonpagination query wire encoding changed")
		}
		_, _ = w.Write([]byte(`{"items":[1]}`))
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, PaginationRule{Mode: "link", ItemsPointer: "/items", Parameter: "page"}, 4096)
	defer runtime.Close()
	value, err := runtime.Execute(context.Background(), pageRequest())
	if err != nil || !value.(PageResult).Complete || calls.Load() != 2 {
		t.Fatal(value, err)
	}
}

func TestPaginationRejectsUnsafeInvocationBeforeAnyBusinessRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	for _, req := range []Request{{Action: "request", Target: "api", Method: "POST", Path: "/records", Paginate: true}, {Action: "request", Target: "api", Method: "GET", Path: "/records", Body: json.RawMessage(`null`), Paginate: true}, {Action: "request", Target: "api", Method: "GET", Path: "/unconfigured", Paginate: true}, {Action: "request", Target: "api", Method: "GET", Path: "/records?access_token=synthetic", Paginate: true}, {Action: "request", Target: "api", Method: "GET", Path: "/records", Paginate: true, Pagination: PaginationLimits{MaxPages: 101}}} {
		if _, err := runtime.Execute(context.Background(), req); err == nil {
			t.Fatal("unsafe pagination accepted", req)
		}
	}
	mcpRuntime := New(Config{Providers: map[string]ProviderConfig{"mcp": {Type: "mcp", Transport: "stdio", Command: []string{"must-not-start"}}}}, 4096)
	defer mcpRuntime.Close()
	if _, err := mcpRuntime.Execute(context.Background(), Request{Action: "call", Target: "mcp.add", Paginate: true}); err == nil {
		t.Fatal("MCP pagination inferred")
	}
	if calls.Load() != 0 {
		t.Fatal("preflight sent business request", calls.Load())
	}
}

func TestPaginationCancellationReturnsCollectedPrefix(t *testing.T) {
	var calls atomic.Int32
	secondPage := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"items":[1],"next":"two"}`))
			return
		}
		close(secondPage)
		<-r.Context().Done()
	}))
	defer server.Close()
	runtime := paginationRuntime(server.URL, cursorRule(), 4096)
	defer runtime.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-secondPage:
			cancel()
		case <-time.After(3 * time.Second):
			cancel()
		}
	}()
	value, err := runtime.Execute(ctx, pageRequest())
	if err == nil || len(value.(PageResult).Items) != 1 || value.(PageResult).Complete {
		t.Fatal(value, err)
	}
}

func TestOpenAPIPaginationUsesSchemaAndDryRunBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("page") == "" {
			_, _ = w.Write([]byte(`{"items":[1],"next":2}`))
		} else {
			if r.URL.Query().Get("page") != "2" {
				t.Error("next integer invalid")
			}
			_, _ = w.Write([]byte(`{"items":[2],"next":null}`))
		}
	}))
	defer server.Close()
	spec := fmt.Sprintf(`{"openapi":"3.1.0","info":{"title":"Pages","version":"1"},"paths":{"/records":{"get":{"operationId":"listRecords","parameters":[{"name":"page","in":"query","schema":{"type":"integer","minimum":1}},{"name":"tags","in":"query","style":"pipeDelimited","explode":false,"schema":{"type":"array","items":{"type":"string"}}}],"responses":{"200":{"description":"ok"}}}}}}`)
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := New(Config{Providers: map[string]ProviderConfig{"api": {Type: "openapi", Spec: path, URL: server.URL, Pagination: map[string]PaginationRule{"listRecords": {Mode: "cursor", ItemsPointer: "/items", CursorPointer: "/next", Parameter: "page"}}}}}, 1<<20)
	defer runtime.Close()
	req := Request{Action: "plan", Target: "api.listRecords", Paginate: true, Args: map[string]any{"tags": []any{"a|b", "c"}}}
	planned, err := runtime.Execute(context.Background(), req)
	if err != nil || calls.Load() != 0 || planned.(CallPlan).Pagination == nil {
		t.Fatal(planned, err, calls.Load())
	}
	req.Action = "call"
	req.ExpectedContract = planned.(CallPlan).ContractHash
	value, err := runtime.Execute(context.Background(), req)
	if err != nil || !value.(PageResult).Complete || calls.Load() != 2 {
		t.Fatal(value, err, calls.Load())
	}
}
