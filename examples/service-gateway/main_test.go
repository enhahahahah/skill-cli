package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const frontToken = "frontend-fixture-01234567890123456789"
const backToken = "backend-fixture-012345678901234567890"

type fixture struct {
	mu       sync.Mutex
	actions  []string
	schema   map[string]any
	fail     string
	drift    bool
	expected string
}

func newFixture(t *testing.T) (*gateway, *fixture) {
	t.Helper()
	f := &fixture{schema: map[string]any{"id": "demo.echo", "description": "Read fixture", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}}}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+backToken {
			t.Error("backend auth missing")
			w.WriteHeader(401)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		action, _ := body["action"].(string)
		f.actions = append(f.actions, action)
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "describe":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": f.schema})
		case "plan":
			if f.fail == "plan" {
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "INVALID_ARGUMENT", "error": backToken})
				return
			}
			contract := f.schema
			if f.drift {
				contract = map[string]any{"inputSchema": map[string]any{"type": "object"}, "description": "changed"}
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"contract": contract, "contractHash": "sha256:" + strings.Repeat("a", 64)}})
		case "call":
			f.expected, _ = body["expectedContract"].(string)
			if f.fail == "call" {
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TOOL_ERROR", "error": backToken, "data": map[string]any{"token": backToken}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"text": "hello"}})
		default:
			t.Error("unexpected action", action)
		}
	}))
	t.Cleanup(s.Close)
	g, e := newGateway(config{BackendURL: s.URL, Skills: []registration{{ID: "demo", Name: "Demo", Revision: "1", Operations: []mapping{{"echo", "demo.echo"}}}}}, frontToken, backToken)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { g.client.CloseIdleConnections() })
	return g, f
}
func request(g *gateway, method, path, body string, auth bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth {
		r.Header.Set("Authorization", "Bearer "+frontToken)
	}
	r.Header.Set("X-Skill-Invocation-ID", "inv_"+strings.Repeat("a", 32))
	w := httptest.NewRecorder()
	g.handler().ServeHTTP(w, r)
	return w
}
func revision(t *testing.T, g *gateway) string {
	t.Helper()
	w := request(g, "GET", "/api/v1/skills/demo", "", true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var d document
	if json.Unmarshal(w.Body.Bytes(), &d) != nil {
		t.Fatal("invalid document")
	}
	return d.Revision
}
func TestLazySearchAndAuthorization(t *testing.T) {
	g, f := newFixture(t)
	for _, path := range []string{"/api/v1/skills", "/api/v1/skills/demo"} {
		if w := request(g, "GET", path, "", false); w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	w := request(g, "GET", "/api/v1/skills?q=Demo&limit=1", "", true)
	if w.Code != 200 || len(f.actions) != 0 || strings.Contains(w.Body.String(), "inputSchema") {
		t.Fatal(w.Code, w.Body.String(), f.actions)
	}
	revision(t, g)
	if strings.Join(f.actions, ",") != "describe" {
		t.Fatal(f.actions)
	}
}

func TestMetadataFailureNeverReturnsSuccessfulDocumentStatus(t *testing.T) {
	g, _ := newFixture(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "TIMEOUT", "error": backToken})
	}))
	defer backend.Close()
	g.cfg.BackendURL = backend.URL
	w := request(g, "GET", "/api/v1/skills/demo", "", true)
	if w.Code != http.StatusGatewayTimeout || strings.Contains(w.Body.String(), backToken) {
		t.Fatal("metadata failure represented as successful document", w.Code, w.Body.String())
	}
	// The same metadata failure before an invocation is also not a business
	// envelope: no usable contract has been loaded and no operation ran.
	w = request(g, "POST", "/api/v1/skills/demo/invoke", `{"operation":"echo","revision":"old","arguments":{}}`, true)
	if w.Code != http.StatusGatewayTimeout {
		t.Fatal("metadata failure represented as business result", w.Code, w.Body.String())
	}
}
func TestRevisionPlanAndExactlyOneDispatch(t *testing.T) {
	for _, mode := range []string{"ok", "stale", "drift", "plan", "call"} {
		t.Run(mode, func(t *testing.T) {
			g, f := newFixture(t)
			rev := revision(t, g)
			f.actions = nil
			switch mode {
			case "stale":
				rev = "old"
			case "drift":
				f.drift = true
			case "plan", "call":
				f.fail = mode
			}
			raw, _ := json.Marshal(map[string]any{"operation": "echo", "revision": rev, "arguments": map[string]any{"text": "hello"}})
			w := request(g, "POST", "/api/v1/skills/demo/invoke", string(raw), true)
			expected := map[string]int{"ok": 200, "stale": 409, "drift": 409, "plan": 200, "call": 200}[mode]
			if w.Code != expected || strings.Contains(w.Body.String(), backToken) {
				t.Fatal(w.Code, w.Body.String())
			}
			count := 0
			for _, a := range f.actions {
				if a == "call" {
					count++
				}
			}
			if mode == "ok" || mode == "call" {
				if count != 1 || f.expected != "sha256:"+strings.Repeat("a", 64) {
					t.Fatal(f.actions, f.expected)
				}
			} else if count != 0 {
				t.Fatal("unexpected invocation", f.actions)
			}
			if w.Header().Get("X-Skill-Invocation-ID") != "" {
				t.Fatal("must not claim durable deduplication")
			}
		})
	}
}
func TestETagStillRequiresAuthAndUpstreamValidation(t *testing.T) {
	g, f := newFixture(t)
	w := request(g, "GET", "/api/v1/skills/demo", "", true)
	etag := w.Header().Get("ETag")
	r := httptest.NewRequest("GET", "/api/v1/skills/demo", nil)
	r.Header.Set("If-None-Match", etag)
	unauth := httptest.NewRecorder()
	g.handler().ServeHTTP(unauth, r)
	if unauth.Code != 401 || len(f.actions) != 1 {
		t.Fatal(unauth.Code, f.actions)
	}
	r.Header.Set("Authorization", "Bearer "+frontToken)
	cached := httptest.NewRecorder()
	g.handler().ServeHTTP(cached, r)
	if cached.Code != 304 || len(f.actions) != 2 {
		t.Fatal(cached.Code, f.actions)
	}
	f.schema["description"] = "changed"
	changed := httptest.NewRecorder()
	g.handler().ServeHTTP(changed, r)
	if changed.Code != 200 || changed.Header().Get("ETag") == etag {
		t.Fatal(changed.Code)
	}
}
func TestCursorBindingsAndNoRedirectCredentials(t *testing.T) {
	g, _ := newFixture(t)
	c := g.encodeCursor(0, "first")
	if w := request(g, "GET", "/api/v1/skills?q=second&cursor="+c, "", true); w.Code != 400 {
		t.Fatal(w.Code)
	}
	reached := false
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer foreign.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, foreign.URL, 307) }))
	defer redirect.Close()
	g.cfg.BackendURL = redirect.URL
	w := request(g, "GET", "/api/v1/skills/demo", "", true)
	b, _ := io.ReadAll(w.Result().Body)
	if reached || w.Code != 502 || strings.Contains(string(b), backToken) {
		t.Fatal(reached, w.Code, string(b))
	}
}
