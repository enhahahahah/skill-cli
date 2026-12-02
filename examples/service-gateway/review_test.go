package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReviewRegistryRevisionCannotReflectBackendCredential(t *testing.T) {
	const front = "front-synthetic-token-1234567890"
	const back = "back-synthetic-secret-1234567890"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"id": "docs.read", "description": "read", "inputSchema": map[string]any{"type": "object"}}})
	}))
	defer backend.Close()
	g, err := newGateway(config{BackendURL: backend.URL, Skills: []registration{{ID: "docs", Name: "Docs", Description: "read", Revision: back, Operations: []mapping{{ID: "read", Target: "docs.read"}}}}}, front, back)
	if err != nil {
		return
	} // Rejecting this registry at startup is also safe.
	req := httptest.NewRequest("GET", "/api/v1/skills/docs", nil)
	req.Header.Set("Authorization", "Bearer "+front)
	response := httptest.NewRecorder()
	g.handler().ServeHTTP(response, req)
	if strings.Contains(response.Body.String(), back) {
		t.Fatal("backend credential leaked in constructed revision", response.Body.String())
	}
}

func TestReviewFrontendCallerCannotReplaceBackendSourceOrCredential(t *testing.T) {
	const front = "front-synthetic-token-1234567890"
	const back = "back-synthetic-token-12345678901"
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+back || r.URL.Path != "/v1/invoke" || r.Header.Get("X-Skill-Approval-Token") != "" {
			t.Error("caller credentials or endpoint forwarded", r.Header, r.URL)
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"id": "docs.read", "description": "read", "inputSchema": map[string]any{"type": "object"}}})
	}))
	defer backend.Close()
	g, err := newGateway(config{BackendURL: backend.URL, Skills: []registration{{ID: "docs", Name: "Docs", Description: "read", Revision: "1", Operations: []mapping{{ID: "read", Target: "docs.read"}}}}}, front, back)
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"", "Bearer " + front} {
		req := httptest.NewRequest("GET", "/api/v1/skills/docs", nil)
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Skill-Approval-Token", "foreign-approval")
		req.Header.Set("X-Backend-URL", "http://169.254.169.254")
		rec := httptest.NewRecorder()
		g.handler().ServeHTTP(rec, req)
		if auth == "" && rec.Code != 401 {
			t.Fatal(rec.Code)
		}
	}
	if requests.Load() != 1 {
		t.Fatal("unauthorized call reached backend", requests.Load())
	}
}

func TestReviewBusinessFailureUsesClientPreservedEnvelope(t *testing.T) {
	g, f := newFixture(t)
	rev := revision(t, g)
	f.fail = "call"
	raw, _ := json.Marshal(map[string]any{"operation": "echo", "revision": rev, "arguments": map[string]any{"text": "hello"}})
	response := request(g, "POST", "/api/v1/skills/demo/invoke", string(raw), true)
	var body map[string]any
	json.Unmarshal(response.Body.Bytes(), &body)
	if response.Code != 200 || body["ok"] != false || body["code"] != "TOOL_ERROR" || body["data"] == nil {
		t.Fatal("catalog client cannot retain corrective failure details", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), backToken) {
		t.Fatal("backend token leaked")
	}
}
