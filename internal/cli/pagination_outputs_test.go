package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPaginationPartialOutputRetainsFailureAndProfileScopedHandle(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	mustProfile(t, "config", "profiles", "create", "work")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[9007199254740993],"next":"two"}`))
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(config, []byte(`{"providers":{"api":{"type":"http","url":"`+server.URL+`","pagination":{"GET /records":{"mode":"cursor","items_pointer":"/items","cursor_pointer":"/next","parameter":"cursor"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := profileRun(t, testStore{}, "--profile", "work", "--config", config, "--select", "/items", "--store-result", "--max-output-bytes", "256", "call", "api", "/records", "-X", "GET", "--paginate", "--max-pages", "1")
	var envelope struct {
		OK   bool   `json:"ok"`
		Code string `json:"code"`
		Data struct {
			Ref string `json:"ref"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || err == nil || envelope.OK || envelope.Code != "PAGINATION_LIMIT" || envelope.Data.Ref == "" || len(raw) > 256 {
		t.Fatal(string(raw), err)
	}
	recovered, err := profileRun(t, testStore{}, "--profile", "work", "result", "get", envelope.Data.Ref)
	if err == nil || !bytes.Contains(recovered, []byte(`"PAGINATION_LIMIT"`)) || !bytes.Contains(recovered, []byte(`9007199254740993`)) {
		t.Fatal("stored partial result lost original error or numeric precision", string(recovered), err)
	}
	other, err := profileRun(t, testStore{}, "--profile", "default", "result", "get", envelope.Data.Ref)
	if err == nil || !bytes.Contains(other, []byte(`"NOT_FOUND"`)) {
		t.Fatal("stored pagination result crossed profiles", string(other), err)
	}
}
