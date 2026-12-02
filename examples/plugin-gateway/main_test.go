package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
)

const testToken = "synthetic-gateway-token-12345678"

func TestCatalogClientEndToEnd(t *testing.T) {
	handler, err := newHandler(testToken)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := catalog.New(catalog.Options{BaseURL: server.URL + "/api/v1/skills", Token: testToken, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	found, err := client.Search(ctx, "add", 5, "")
	if err != nil || len(found.Items) != 1 || found.NextCursor != nil {
		t.Fatal(found, err)
	}
	doc, err := client.Get(ctx, "demo")
	if err != nil || len(doc.Operations) != 2 {
		t.Fatal(doc, err)
	}
	// The second client request exercises conditional GET against the disk cache.
	if _, err = client.Get(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	value, err := client.InvokeDetailed(ctx, "demo", "add", "1", map[string]any{"a": 2, "b": 3}, catalog.InvocationOptions{})
	var result struct {
		OK   bool
		Data struct{ Sum int }
		Meta struct {
			Gateway struct{ Deduplication string }
		}
	}
	if json.Unmarshal(capability.Encode(value, err), &result) != nil || !result.OK || result.Data.Sum != 5 || result.Meta.Gateway.Deduplication != "not_confirmed" {
		t.Fatal(value, err)
	}
	_, err = client.Invoke(ctx, "demo", "add", "old", nil)
	// Bare Invoke has no invocation ID; the wire-level cases below test 409.
	if err == nil {
		t.Fatal("accepted missing invocation ID")
	}
}

func TestAuthenticationETagAndInvocationErrors(t *testing.T) {
	handler, err := newHandler(testToken)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body, token, etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("If-None-Match", etag)
		req.Header.Set("X-Skill-Invocation-ID", "inv_0123456789abcdef0123456789abcdef")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	first := request("GET", "/api/v1/skills/demo", "", testToken, "")
	etag := first.Header().Get("ETag")
	if first.Code != 200 || etag == "" {
		t.Fatal(first.Code)
	}
	cached := request("GET", "/api/v1/skills/demo", "", testToken, etag)
	if cached.Code != 304 || cached.Body.Len() != 0 || cached.Header().Get("X-Skill-Visibility-ID") == "" {
		t.Fatal(cached.Code, cached.Body.String())
	}
	if unauth := request("GET", "/api/v1/skills/demo", "", "", etag); unauth.Code != 401 {
		t.Fatal("304 bypassed authentication", unauth.Code)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"add","revision":"old","arguments":{"a":2,"b":3}}`, 409, "REVISION_CHANGED"},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"add","revision":"1","arguments":{"a":"2","b":3}}`, 422, "INVALID_ARGUMENT"},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"add","revision":"1","arguments":{"a":2,"b":3,"extra":0}}`, 422, "INVALID_ARGUMENT"},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"echo","revision":"1","arguments":{"text":"hello"}}`, 200, ""},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"add","revision":"1","arguments":{"a":1.0,"b":3}}`, 200, ""},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"add","revision":"1","arguments":{"a":1000000001,"b":3}}`, 422, "INVALID_ARGUMENT"},
		{"POST", "/api/v1/skills/demo/invoke", `{} {}`, 400, "INVALID_ARGUMENT"},
		{"POST", "/api/v1/skills/demo/invoke", `{"operation":"absent","revision":"1","arguments":{}}`, 404, "NOT_FOUND"},
		{"GET", "/api/v1/skills/absent", "", 404, "SKILL_NOT_AVAILABLE"},
		{"GET", "/api/v1/skills?limit=51", "", 400, "INVALID_ARGUMENT"},
		{"GET", "/api/v1/skills?cursor=old", "", 400, "CURSOR_EXPIRED"},
		{"DELETE", "/api/v1/skills/demo", "", 405, "INVALID_ARGUMENT"},
		{"POST", "/api/v1/skills/demo/invoke", strings.Repeat(" ", 1<<20) + `{}`, 400, "INVALID_ARGUMENT"},
	} {
		w := request(tc.method, tc.path, tc.body, testToken, "")
		var envelope struct{ Code string }
		if w.Code != tc.status || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope.Code != tc.code {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
		if bytes.Contains(w.Body.Bytes(), []byte(testToken)) {
			t.Fatal("token reflected")
		}
	}
	// Each request has its own limit parser; shared handlers remain race-free.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := request("GET", "/api/v1/skills?limit=1", "", testToken, ""); w.Code != 200 {
				t.Error(w.Code)
			}
		}()
	}
	wg.Wait()
}

func TestEmptyTokenRejected(t *testing.T) {
	if _, err := newHandler(""); err == nil {
		t.Fatal("anonymous startup allowed")
	}
}
