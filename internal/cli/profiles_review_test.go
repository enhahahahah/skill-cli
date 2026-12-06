package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProfileReviewInvalidMetadataStopsBeforeSourceFetch(t *testing.T) {
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); fmt.Fprint(w, `{"providers":{}}`) }))
	defer server.Close()
	for _, profiles := range []string{
		`"alpha":{"id":"` + strings.Repeat("a", 32) + `","config_source":"%s"},"beta":{"id":"` + strings.Repeat("a", 32) + `"}`,
		`"alpha":{"id":"../../credential","config_source":"%s"}`,
	} {
		home := t.TempDir()
		t.Setenv("SKILL_CLI_HOME", home)
		doc := `{"active_profile":"alpha","profiles":{` + fmt.Sprintf(profiles, server.URL) + `}}`
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		c := NewCommand()
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetArgs([]string{"list"})
		if err := c.Execute(); err == nil {
			t.Fatal("invalid profile identity accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid profile caused network access")
	}
}
