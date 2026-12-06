package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/credentials"
)

func profileRun(t *testing.T, store credentials.Store, args ...string) ([]byte, error) {
	t.Helper()
	cmd := newCommandWithStore(store)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.Bytes(), err
}
func mustProfile(t *testing.T, args ...string) []byte {
	t.Helper()
	out, err := profileRun(t, testStore{}, args...)
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, out)
	}
	return out
}
func profileConfig(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"providers":{"`+name+`":{"type":"http","url":"https://example.com"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProfilesPreserveLegacyDefaultAndExplicitOverrides(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	p, _ := settingsPath()
	legacy := profileConfig(t, "legacy")
	personal := profileConfig(t, "personal")
	raw, _ := json.Marshal(settings{ConfigSource: legacy})
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	mustProfile(t, "config", "profiles", "create", "work")
	fresh, _, err := readSelectedSettings("work")
	if err != nil || fresh.ConfigSource != "" || fresh.CatalogCredential != "" {
		t.Fatal("new profile copied previous settings", fresh, err)
	}
	mustProfile(t, "--profile", "work", "--config", personal, "config", "validate")
	mustProfile(t, "--profile", "work", "catalog", "use", "https://gateway.example.com/api/v1/skills", "--credential", "work-token")
	mustProfile(t, "--profile", "work", "proxy", "set", "http://127.0.0.1:7890")
	mustProfile(t, "config", "profiles", "use", "work")
	selected, sel, err := readSelectedSettings("")
	if err != nil || sel.Name != "work" || selected.Proxy == "" || selected.CatalogSource == "" {
		t.Fatal(selected, sel, err)
	}
	out := mustProfile(t, "--profile", "default", "--config", legacy, "list")
	if !bytes.Contains(out, []byte(`"legacy"`)) {
		t.Fatal(string(out))
	}
	out = mustProfile(t, "--config", personal, "list")
	if !bytes.Contains(out, []byte(`"personal"`)) {
		t.Fatal("explicit config did not override saved catalog", string(out))
	}
	// Explicit loopback gateway must bypass this profile's saved catalog too.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true,"data":[]}`)) }))
	defer server.Close()
	t.Setenv("SKILL_CLI_GATEWAY_TOKEN", strings.Repeat("g", 32))
	mustProfile(t, "--gateway", server.URL, "list")
	if _, err := profileRun(t, testStore{}, "--catalog", "https://gateway.example.com/api/v1/skills", "--config", legacy, "list"); err == nil {
		t.Fatal("ambiguous modes accepted")
	}
	def, _, err := readSelectedSettings("default")
	if err != nil || def.ConfigSource != legacy || def.Proxy != "" || def.CatalogSource != "" {
		t.Fatal("legacy default modified", def, err)
	}
	// Explicit one-command profile selection does not change the saved active one.
	_, active, _ := readSelectedSettings("")
	if active.Name != "work" {
		t.Fatal(active)
	}
}

func TestProfilesValidationDeletionAndPinnedConcurrentWrites(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	for _, name := range []string{"../bad", "A", "", strings.Repeat("a", 33), "a/b"} {
		if _, err := profileRun(t, testStore{}, "config", "profiles", "create", name); err == nil {
			t.Fatal("bad name accepted", name)
		}
	}
	if _, err := profileRun(t, testStore{}, "--profile", "missing", "version"); err == nil {
		t.Fatal("unknown explicit profile ignored")
	}
	mustProfile(t, "config", "profiles", "create", "a")
	mustProfile(t, "config", "profiles", "create", "b")
	_, a, _ := readSelectedSettings("a")
	_, b, _ := readSelectedSettings("b")
	var wg sync.WaitGroup
	failures := make(chan error, 3)
	for _, sel := range []profileSelection{a, b} {
		wg.Add(1)
		go func(sel profileSelection) {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				if err := editSelectedSettings(sel, func(s *settings) error { s.NoProxy = sel.Name; return nil }); err != nil {
					failures <- err
					return
				}
			}
		}(sel)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			if err := editSettingsDocument(func(d *settingsDocument) error { d.ActiveProfile = "b"; return nil }); err != nil {
				failures <- err
				return
			}
		}
	}()
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	for _, sel := range []profileSelection{a, b} {
		s, _, err := readSelectedSettings(sel.Name)
		if err != nil || s.NoProxy != sel.Name {
			t.Fatal("concurrent write crossed profiles", s, err)
		}
	}
	if _, err := profileRun(t, testStore{}, "config", "profiles", "delete", "b"); err == nil {
		t.Fatal("active profile deleted")
	}
	if _, err := profileRun(t, testStore{}, "config", "profiles", "delete", "default"); err == nil {
		t.Fatal("default deleted")
	}
	store := testStore{"keep": "synthetic-secret"}
	if _, err := profileRun(t, store, "config", "profiles", "delete", "a"); err != nil {
		t.Fatal(err)
	}
	mustProfile(t, "config", "profiles", "create", "a")
	_, again, _ := readSelectedSettings("a")
	if again.ID == a.ID {
		t.Fatal("recreated profile reused OAuth identity")
	}
	if err := editSelectedSettings(a, func(s *settings) error { s.Proxy = "http://bad.example"; return nil }); err == nil {
		t.Fatal("stale command wrote into recreated profile")
	}
	if store["keep"] != "synthetic-secret" {
		t.Fatal("profile delete touched credentials")
	}
}

type profileStore struct {
	values testStore
	last   string
}

func (s *profileStore) Get(k string) (string, error) { s.last = k; return s.values.Get(k) }
func (s *profileStore) Set(k, v string) error        { return s.values.Set(k, v) }
func (s *profileStore) Delete(k string) error        { return s.values.Delete(k) }

func TestProfilesOAuthSessionAndRuntimeIsolation(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	mustProfile(t, "config", "profiles", "create", "a")
	mustProfile(t, "config", "profiles", "create", "b")
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { auth = r.Header.Get("Authorization"); w.WriteHeader(401) }))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "oauth.json")
	if err := os.WriteFile(file, []byte(`{"providers":{"docs":{"type":"mcp","transport":"http","url":"`+server.URL+`","oauth":{}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := capability.LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	store := &profileStore{values: testStore{}}
	getOptions := func(name string) *options {
		_, sel, err := readSelectedSettings(name)
		if err != nil {
			t.Fatal(err)
		}
		return &options{profile: sel.Name, profileID: sel.ID, credentialStore: store, maxBytes: 1 << 20}
	}
	a, b, def := getOptions("a"), getOptions("b"), getOptions("default")
	keys := map[string]string{}
	for _, o := range []*options{a, b, def} {
		m, err := capability.OAuthManager("docs", o.oauthProvider("docs", cfg.Providers["docs"]), store)
		if err != nil {
			t.Fatal(err)
		}
		status, err := m.Status(context.Background())
		if err != nil || status.State != "logged_out" {
			t.Fatal(status, err)
		}
		keys[o.profile] = store.last
	}
	if keys["a"] == keys["b"] || keys["a"] == keys["default"] {
		t.Fatal("OAuth identities crossed profiles", keys)
	}
	const generation = "0123456789abcdef0123456789abcdef"
	session := map[string]any{"version": 1, "resource": server.URL, "audience": server.URL, "issuer": server.URL, "oauth": map[string]any{"ClientID": "fixture", "Endpoint": map[string]any{"TokenURL": server.URL + "/token"}}, "token": map[string]any{"access_token": "synthetic-a", "token_type": "Bearer", "expiry": time.Now().Add(time.Hour).Format(time.RFC3339)}}
	raw, _ := json.Marshal(session)
	encoded := base64.StdEncoding.EncodeToString(raw)
	store.values[keys["a"]] = `{"generation":"` + generation + `","chunks":1}`
	store.values[keys["a"]+"."+generation+".0"] = encoded
	out, err := profileRun(t, store, "--profile", "a", "--config", file, "auth", "status", "docs", "--oauth")
	if err != nil || !bytes.Contains(out, []byte(`"ready"`)) {
		t.Fatal(string(out), err)
	}
	out, err = profileRun(t, store, "--profile", "b", "--config", file, "auth", "status", "docs", "--oauth")
	if err != nil || !bytes.Contains(out, []byte(`"logged_out"`)) {
		t.Fatal("B consumed A session", string(out), err)
	}
	// Runtime must receive the same namespace as explicit auth commands.
	r := newRuntime(cfg, a)
	_, err = r.Execute(context.Background(), capability.Request{Action: "call", Target: "docs.echo"})
	r.Close()
	if auth != "Bearer synthetic-a" {
		t.Fatal("runtime did not use selected OAuth namespace", auth, err)
	}
	auth = ""
	r = newRuntime(cfg, b)
	_, err = r.Execute(context.Background(), capability.Request{Action: "call", Target: "docs.echo"})
	r.Close()
	code, _ := capability.ErrorDetails(err)
	if code != "AUTH_REQUIRED" || auth != "" {
		t.Fatal("B sent A token", code, auth)
	}
	// Named namespace injection does not mutate the caller's original config.
	if cfg.Providers["docs"].OAuthProfile == a.oauthProvider("docs", cfg.Providers["docs"]).OAuthProfile {
		t.Fatal("original config was mutated")
	}
}
