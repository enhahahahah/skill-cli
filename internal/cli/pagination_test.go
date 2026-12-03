package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestCLIPaginationFlagsPartialStatusAndGateway(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[1],"next":"again"}`))
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "config.json")
	raw := `{"providers":{"api":{"type":"http","url":"` + server.URL + `","pagination":{"GET /records":{"mode":"cursor","items_pointer":"/items","cursor_pointer":"/next","parameter":"cursor"}}}}}`
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--max-pages", "--max-items"} {
		cmd := NewCommand()
		cmd.SetArgs([]string{"--config", file, "call", "api", "/records", "-X", "GET", flag, "2"})
		if err := cmd.Execute(); err == nil || calls.Load() != 0 {
			t.Fatal("budget without paginate invoked", err, calls.Load())
		}
	}
	cmd := NewCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--config", file, "call", "api", "/records", "-X", "GET", "--paginate", "--max-pages", "1"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("partial result returned success")
	}
	var envelope struct {
		OK   bool                  `json:"ok"`
		Code string                `json:"code"`
		Data capability.PageResult `json:"data"`
	}
	if json.Unmarshal(out.Bytes(), &envelope) != nil || envelope.OK || envelope.Code != "PAGINATION_LIMIT" || envelope.Data.Complete || envelope.Data.Pages != 1 || len(envelope.Data.Items) != 1 {
		t.Fatal(out.String())
	}
	cfg, err := capability.LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	runtime := capability.New(cfg, 4096)
	defer runtime.Close()
	token := strings.Repeat("g", 32)
	o := &options{maxBytes: 4096, timeout: time.Second}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHandler(runtime, o, token, r.Host).ServeHTTP(w, r)
	}))
	defer gateway.Close()
	t.Setenv("SKILL_CLI_GATEWAY_TOKEN", token)
	cmd = NewCommand()
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--gateway", gateway.URL, "call", "api", "/records", "-X", "GET", "--paginate", "--max-pages", "1"})
	if err := cmd.Execute(); err == nil || !bytes.Contains(out.Bytes(), []byte(`"PAGINATION_LIMIT"`)) {
		t.Fatal("gateway pagination lost partial error", out.String(), err)
	}
}

func TestCatalogPaginationRejectedBeforeCredentialsOrNetwork(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	cmd := newCommandWithStore(introspectionStoreForPagination{t})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--catalog", "https://127.0.0.1:1/api/v1/skills", "--catalog-credential", "must-not-read", "call", "api.list", "--paginate"})
	if err := cmd.Execute(); err == nil || !bytes.Contains(out.Bytes(), []byte(`"INVALID_ARGUMENT"`)) {
		t.Fatal(out.String(), err)
	}
}

type introspectionStoreForPagination struct{ t *testing.T }

func (s introspectionStoreForPagination) Get(string) (string, error) {
	s.t.Fatal("pagination rejection read credentials")
	return "", nil
}
func (s introspectionStoreForPagination) Set(string, string) error {
	s.t.Fatal("unexpected credential write")
	return nil
}
func (s introspectionStoreForPagination) Delete(string) error {
	s.t.Fatal("unexpected credential delete")
	return nil
}
