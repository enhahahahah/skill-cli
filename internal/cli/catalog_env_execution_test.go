package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A configuration served beneath SKILL_CLI_CATALOG_URL may declare an
// execution policy: skill-cli then submits once and polls to a terminal state,
// both with --config and after import. The same configuration at another
// address, or without a selected catalog, is refused.
func TestCatalogEnvExecutionFromCatalogConfiguration(t *testing.T) {
	var submissions, reads atomic.Int32
	configuration := `{"name":"jobs","revision":1,"providers":{"jobs":{"type":"openapi","spec":"BASE/jobs/providers/jobs/openapi","url":"ORIGIN","headers":{"X-Skill-Target":"jobs/jobs"},"allow":["submit","getStatus"],"execution":{"submit":{"total_timeout":"5s","poll":{"operation":"getStatus","task_id_pointer":"/data/task_id","argument":"id","status_pointer":"/data/status","success":["succeed"],"failure":["failed"],"interval":"200ms"}}}}}}`
	spec := `{"openapi":"3.0.3","info":{"title":"Jobs","version":"1"},"paths":{` +
		`"/submit":{"post":{"operationId":"submit","responses":{"200":{"description":"ok"}}}},` +
		`"/status/{id}":{"get":{"operationId":"getStatus","parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`
	var srv *httptest.Server
	var other string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/skill-configs/jobs":
			_, _ = io.WriteString(w, configuration)
		case "/api/v1/other/jobs":
			_, _ = io.WriteString(w, other)
		case "/api/v1/skill-configs/jobs/providers/jobs/openapi", "/api/v1/other/jobs/providers/jobs/openapi":
			_, _ = io.WriteString(w, spec)
		case "/submit":
			if r.Method != http.MethodPost {
				t.Errorf("submission method: %s", r.Method)
			}
			submissions.Add(1)
			_, _ = io.WriteString(w, `{"data":{"task_id":"abc"}}`)
		case "/status/abc":
			if r.Method != http.MethodGet || r.Header.Get("X-Skill-Target") != "jobs/jobs" {
				t.Errorf("unexpected poll request: %s target=%q", r.Method, r.Header.Get("X-Skill-Target"))
			}
			reads.Add(1)
			_, _ = io.WriteString(w, `{"data":{"status":"succeed","result":{"url":"https://files.example/abc"}}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	for from, to := range map[string]string{"ORIGIN": srv.URL, "BASE": srv.URL + "/api/v1/skill-configs"} {
		configuration = strings.ReplaceAll(configuration, from, to)
	}
	other = strings.ReplaceAll(configuration, srv.URL+"/api/v1/skill-configs/", srv.URL+"/api/v1/other/")
	catalogURL := srv.URL + "/api/v1/skill-configs"
	isolateCatalog(t)
	t.Setenv(catalogURLEnv, catalogURL)
	t.Setenv(catalogTokenEnv, catalogCLIToken)

	assertPolled := func(out catalogOutput, err error) {
		t.Helper()
		if err != nil || !out.OK {
			t.Fatalf("call failed: %+v %v", out, err)
		}
		raw, _ := json.Marshal(out.Data)
		var result struct {
			State          string `json:"state"`
			UpstreamTaskID string `json:"upstream_task_id"`
		}
		if json.Unmarshal(raw, &result) != nil || result.State != "succeeded" || result.UpstreamTaskID != "abc" {
			t.Fatalf("unexpected result: %s", raw)
		}
	}

	// 1. With --config, the call submits once and polls to the terminal state.
	before := submissions.Load()
	assertPolled(runCatalog(t, "--config", catalogURL+"/jobs", "call", "jobs.submit", "--args", "{}"))
	if submissions.Load() != before+1 || reads.Load() == 0 {
		t.Fatalf("submissions=%d reads=%d, want one submission and at least one poll", submissions.Load()-before, reads.Load())
	}

	// 2. After import, the installed configuration polls the same way.
	if out, err := runCatalog(t, "import", catalogURL+"/jobs"); err != nil || !out.OK {
		t.Fatalf("import failed: %+v %v", out, err)
	}
	before, polled := submissions.Load(), reads.Load()
	assertPolled(runCatalog(t, "call", "jobs.submit", "--args", "{}"))
	if submissions.Load() != before+1 || reads.Load() <= polled {
		t.Fatalf("installed configuration did not poll: submissions=%d reads=%d", submissions.Load()-before, reads.Load()-polled)
	}

	// 3. The same policy outside the selected catalog is refused.
	for _, args := range [][]string{
		{"--config", srv.URL + "/api/v1/other/jobs", "describe"},
	} {
		if out, err := runCatalog(t, args...); err == nil || out.OK {
			t.Fatalf("execution policy outside the catalog was accepted: %+v %v", out, err)
		}
	}

	// 4. Without a selected catalog nothing gains execution policies, and the
	// installed configuration no longer loads.
	t.Setenv(catalogURLEnv, "")
	for _, args := range [][]string{
		{"--config", catalogURL + "/jobs", "describe"},
		{"list"},
	} {
		out, err := runCatalog(t, args...)
		if err == nil || out.OK || out.Code != "CONFIG_ERROR" {
			t.Fatalf("accepted without a selected catalog: %+v %v", out, err)
		}
	}
}
