package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// Explicit business URL keeps both the contract destination and credentials pinned
// when a live specification changes its advertised server.
func TestReviewExplicitBusinessURLPinsRecipientAcrossSpecChange(t *testing.T) {
	var selected, unselected atomic.Int32
	pinned := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		selected.Add(1)
		if r.Header.Get("Authorization") != "Bearer review-business" {
			t.Error("business credential missing")
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer pinned.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { unselected.Add(1); fmt.Fprint(w, `{}`) }))
	defer other.Close()
	file := filepath.Join(t.TempDir(), "api.json")
	write := func(server string) {
		t.Helper()
		data := fmt.Sprintf(`{"openapi":"3.0.3","info":{"title":"review","version":"1"},"servers":[{"url":%q}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`, server)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(pinned.URL)
	runtime := New(Config{Providers: map[string]ProviderConfig{"review": {Type: "openapi", Spec: file, URL: pinned.URL, Headers: map[string]string{"Authorization": "Bearer review-business"}}}}, 1<<20)
	defer runtime.Close()
	plan, err := runtime.Execute(context.Background(), Request{Action: "plan", Target: "review.read"})
	if err != nil {
		t.Fatal(err)
	}
	write(other.URL)
	if _, err = runtime.Execute(context.Background(), Request{Action: "call", Target: "review.read", ExpectedContract: plan.(CallPlan).ContractHash}); err != nil {
		t.Fatal(err)
	}
	if selected.Load() != 1 || unselected.Load() != 0 {
		t.Fatalf("selected=%d unselected=%d", selected.Load(), unselected.Load())
	}
}

func TestReviewDownloadedSpecCannotChooseAnotherPrivateBusinessOrigin(t *testing.T) {
	var invoked atomic.Int32
	business := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { invoked.Add(1); fmt.Fprint(w, `{}`) }))
	defer business.Close()
	file := filepath.Join(t.TempDir(), "api.json")
	data := fmt.Sprintf(`{"openapi":"3.0.3","info":{"title":"review","version":"1"},"servers":[{"url":%q}],"paths":{"/read":{"get":{"operationId":"read","responses":{"200":{"description":"ok"}}}}}}`, business.URL)
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := New(Config{Providers: map[string]ProviderConfig{"review": {Type: "openapi", Spec: file, CatalogSource: "https://config.example/spec.json"}}}, 1<<20)
	defer runtime.Close()
	if _, err := runtime.Execute(context.Background(), Request{Action: "call", Target: "review.read"}); err == nil {
		t.Fatal("unselected private destination accepted")
	}
	if invoked.Load() != 0 {
		t.Fatal("private business destination reached")
	}
}
