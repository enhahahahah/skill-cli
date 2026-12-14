package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOpenAPIJSONFirstAndYAMLMetadata(t *testing.T) {
	documents := []string{
		`{"openapi":"3.0.3","info":{"title":"Escaped \ud83d\udc4d","version":"1"},"paths":{}}`,
		`{openapi: '3.0.3', info: {title: Escaped 👍, version: '1'}, paths: {}}`,
	}
	for _, data := range documents {
		metadata, err := InspectOpenAPI([]byte(data))
		if err != nil || metadata.Info.Title != "Escaped 👍" {
			t.Fatalf("metadata = %+v, error = %v", metadata, err)
		}
		spec, err := loadOpenAPIDocument(context.Background(), []byte(data))
		if err != nil || spec.Info.Title != metadata.Info.Title {
			t.Fatalf("spec = %+v, error = %v", spec, err)
		}
	}
	_, err := InspectOpenAPI([]byte(`{"openapi":"3.0.3","info":{"title":"broken"`))
	if code, _ := ErrorDetails(err); code != "OPENAPI_PARSE_ERROR" || !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("expected JSON parse fault, got %v", err)
	}
}

func TestOpenAPIConsumesScopedServerBases(t *testing.T) {
	var mu sync.Mutex
	var got []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer local-provider-token" {
			t.Error("provider header missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer target.Close()
	spec := filepath.Join(t.TempDir(), "scopes.json")
	data := fmt.Sprintf(`{
  "openapi":"3.0.3", "info":{"title":"scopes","version":"1"},
  "servers":[{"url":%q}],
  "paths":{
    "/first":{"get":{"operationId":"first","responses":{"200":{"description":"ok"}}}},
    "/second":{"servers":[{"url":"/path"}],"get":{"operationId":"second","responses":{"200":{"description":"ok"}}}},
    "/third":{"servers":[{"url":"/ignored"}],"get":{"operationId":"third","servers":[{"url":"operation"}],"responses":{"200":{"description":"ok"}}}}
  }
}`, target.URL+"/root")
	if err := os.WriteFile(spec, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	config := ProviderConfig{Type: "openapi", Spec: spec, SpecBaseURL: target.URL + "/docs/scopes.json", Headers: map[string]string{"Authorization": "Bearer local-provider-token"}}
	check := func(config ProviderConfig, expected string) {
		t.Helper()
		runtime := New(Config{Providers: map[string]ProviderConfig{"scopes": config}}, 1<<20)
		defer runtime.Close()
		mu.Lock()
		got = nil
		mu.Unlock()
		for _, id := range []string{"first", "second", "third"} {
			plan, err := runtime.Execute(ctx, Request{Action: "plan", Target: "scopes." + id})
			if err != nil {
				t.Fatal(err)
			}
			_, err = runtime.Execute(ctx, Request{Action: "call", Target: "scopes." + id, ExpectedContract: plan.(CallPlan).ContractHash})
			if err != nil {
				t.Fatal(err)
			}
		}
		mu.Lock()
		paths := strings.Join(got, ",")
		mu.Unlock()
		if paths != expected {
			t.Fatalf("paths = %q, want %q", paths, expected)
		}
	}
	check(config, "/root/first,/path/second,/docs/operation/third")
	config.URL = target.URL + "/override"
	check(config, "/override/first,/override/second,/override/third")
}

func TestOpenAPIRootlessServerAndOriginPinning(t *testing.T) {
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/read" {
			t.Error("unexpected business route")
		}
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer origin.Close()
	const untrusted = "https://other-origin.invalid"
	spec := filepath.Join(t.TempDir(), "rootless.json")
	write := func(server string) {
		t.Helper()
		data := fmt.Sprintf(`{
 "openapi":"3.1.0","info":{"title":"rootless","version":"1"},
 "paths":{"/read":{"servers":[{"url":%q},{"url":%q}],"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}
}`, server, untrusted)
		if err := os.WriteFile(spec, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(origin.URL + "/v1")
	cfg := Config{Providers: map[string]ProviderConfig{"rootless": {Type: "openapi", Spec: spec}}}
	ctx := context.Background()
	runtime := New(cfg, 1<<20)
	defer runtime.Close()
	if _, err := runtime.Execute(ctx, Request{Action: "request", Target: "rootless", Method: "GET", Path: "/read"}); err == nil {
		t.Fatal("raw request selected an arbitrary operation base")
	}
	old, err := runtime.Execute(ctx, Request{Action: "plan", Target: "rootless.read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Execute(ctx, Request{Action: "call", Target: "rootless.read"}); err != nil || calls.Load() != 1 {
		t.Fatalf("calls = %d, error = %v", calls.Load(), err)
	}
	write(origin.URL + "/v2")
	_, err = runtime.Execute(ctx, Request{Action: "call", Target: "rootless.read", ExpectedContract: old.(CallPlan).ContractHash})
	if code, _ := ErrorDetails(err); code != "CONTRACT_CHANGED" || calls.Load() != 1 {
		t.Fatalf("changed scoped base accepted, calls = %d, error = %v", calls.Load(), err)
	}
	badSpec := fmt.Sprintf(`{
 "openapi":"3.1.0","info":{"title":"pinned","version":"1"},"servers":[{"url":%q}],
 "paths":{
   "/blocked":{"get":{"operationId":"blocked","servers":[{"url":%q}],"responses":{"200":{"description":"ok"}}}},
   "/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}
 }
}`, origin.URL+"/v1", untrusted)
	if err := os.WriteFile(spec, []byte(badSpec), 0600); err != nil {
		t.Fatal(err)
	}
	other := New(cfg, 1<<20)
	defer other.Close()
	data, err := other.Execute(ctx, Request{Action: "list", Target: "rootless"})
	if err != nil {
		t.Fatal(err)
	}
	operations, _ := data.([]Capability)
	if len(operations) != 2 || operations[0].ID != "rootless.blocked" || operations[0].UnavailableCode != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
		t.Fatalf("list failed to preserve blocked operation: %+v", operations)
	}
	data, err = other.Execute(ctx, Request{Action: "search", Target: "rootless", Query: "blocked"})
	if err != nil || len(data.([]Capability)) != 0 {
		t.Fatalf("search returned blocked operation: %+v, error = %v", data, err)
	}
	described, err := other.Execute(ctx, Request{Action: "describe", Target: "rootless.blocked"})
	if err != nil || described.(Capability).UnavailableCode != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
		t.Fatalf("describe = %+v, error = %v", described, err)
	}
	_, err = other.Execute(ctx, Request{Action: "call", Target: "rootless.blocked"})
	if code, _ := ErrorDetails(err); code != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
		t.Fatalf("cross-origin operation accepted, error = %v", err)
	}
	if _, err := other.Execute(ctx, Request{Action: "call", Target: "rootless.read"}); err != nil || calls.Load() != 2 {
		t.Fatalf("healthy operation failed, calls = %d, error = %v", calls.Load(), err)
	}
	const template = `{
 "openapi":"3.1.0","info":{"title":"rootless cross origin","version":"1"},
 "paths":{
   "/first":{"servers":[{"url":%q}],"get":{"operationId":"first","responses":{"200":{"description":"ok"}}}},
   "/second":{"servers":[{"url":%q}],"get":{"operationId":"second","responses":{"200":{"description":"ok"}}}}
 }
}`
	if err := os.WriteFile(spec, []byte(fmt.Sprintf(template, origin.URL, untrusted)), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = newOpenAPI(ctx, cfg.Providers["rootless"], 1<<20)
	if code, _ := ErrorDetails(err); code != "OPENAPI_SERVER_ORIGIN_MISMATCH" {
		t.Fatalf("ambiguous rootless origins accepted, error = %v", err)
	}
}

func TestOpenAPIManagedPollUsesBothScopedBases(t *testing.T) {
	var submissions, reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/submit/jobs":
			submissions.Add(1)
			w.WriteHeader(202)
			_, _ = fmt.Fprint(w, `{"data":{"task":{"id":"job-1"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/status/jobs/job-1":
			reads.Add(1)
			_, _ = fmt.Fprint(w, `{"status":"done"}`)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer upstream.Close()
	const scopes = `{
 "openapi":"3.0.3","info":{"title":"jobs","version":"1"},
 "paths":{
  "/jobs":{"post":{"servers":[{"url":"/submit"}],"operationId":"submit","responses":{"202":{"description":"accepted"}}}},
  "/jobs/{id}":{"servers":[{"url":"/status"}],"get":{"operationId":"status","parameters":[{"in":"path","name":"id","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"status"}}}}
 }
}`
	spec := filepath.Join(t.TempDir(), "jobs.json")
	if err := os.WriteFile(spec, []byte(scopes), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := New(Config{Providers: map[string]ProviderConfig{"jobs": {
		Type: "openapi", Spec: spec, SpecBaseURL: upstream.URL + "/docs/spec",
		Execution: map[string]ExecutionPolicy{"submit": pollPolicy()},
	}}}, 4096)
	defer runtime.Close()
	ctx := WithArtifactDirectory(context.Background(), t.TempDir())
	result, err := runtime.Execute(ctx, Request{Action: "call", Target: "jobs.submit"})
	if err != nil || result.(ExecutionPollResult).State != "succeeded" || submissions.Load() != 1 || reads.Load() != 1 {
		t.Fatalf("result = %+v, error = %v, submits = %d, reads = %d", result, err, submissions.Load(), reads.Load())
	}
}
