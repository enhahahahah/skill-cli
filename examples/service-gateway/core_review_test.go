package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCoreReviewAggregateSchemaBoundStopsSelectedSkill(t *testing.T) {
	var descriptions atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		descriptions.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"description": strings.Repeat("x", 9<<20), "inputSchema": map[string]any{"type": "object"}}})
	}))
	defer backend.Close()
	g, e := newGateway(config{BackendURL: backend.URL, Skills: []registration{{ID: "many", Revision: "1", Operations: []mapping{{"one", "api.one"}, {"two", "api.two"}, {"three", "api.three"}}}}}, frontToken, backToken)
	if e != nil {
		t.Fatal(e)
	}
	defer g.client.CloseIdleConnections()
	search := request(g, "GET", "/api/v1/skills", "", true)
	if search.Code != 200 || descriptions.Load() != 0 {
		t.Fatal("search eagerly contacted backend", search.Code, descriptions.Load())
	}
	response := request(g, "GET", "/api/v1/skills/many", "", true)
	if response.Code != 502 || !strings.Contains(response.Body.String(), "SCHEMA_TOO_LARGE") || descriptions.Load() != 2 || response.Body.Len() > 4096 {
		t.Fatal("aggregate budget not bounded", response.Code, descriptions.Load(), response.Body.Len())
	}
}

func TestCoreReviewTruncatedBusinessResponseNeverReplays(t *testing.T) {
	var calls atomic.Int32
	schema := map[string]any{"id": "demo.echo", "description": "read", "inputSchema": map[string]any{"type": "object"}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+backToken {
			t.Error("wrong credential")
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		switch in["action"] {
		case "describe":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": schema})
		case "plan":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"contract": schema, "contractHash": "sha256:" + strings.Repeat("a", 64)}})
		case "call":
			calls.Add(1)
			conn, buf, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Length: 1000\r\nContent-Type: application/json\r\n\r\n{\"ok\":true")
			buf.Flush()
			conn.Close()
		default:
			t.Error("unknown action")
		}
	}))
	defer backend.Close()
	g, e := newGateway(config{BackendURL: backend.URL, Skills: []registration{{ID: "demo", Revision: "1", Operations: []mapping{{"echo", "demo.echo"}}}}}, frontToken, backToken)
	if e != nil {
		t.Fatal(e)
	}
	defer g.client.CloseIdleConnections()
	rev := revision(t, g)
	input, _ := json.Marshal(map[string]any{"operation": "echo", "revision": rev, "arguments": map[string]any{}})
	response := request(g, "POST", "/api/v1/skills/demo/invoke", string(input), true)
	if response.Code != 502 || calls.Load() != 1 || strings.Contains(response.Body.String(), backToken) {
		t.Fatal("truncated mutation replayed or leaked", response.Code, calls.Load(), response.Body.String())
	}
}
