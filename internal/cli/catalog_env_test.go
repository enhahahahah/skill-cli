package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

const catalogCLIToken = "catalog-cli-fixture-token"

// catalogGateway imitates the catalog service for one skill,
// image-generation-super: the two endpoints it exposes.
type catalogGateway struct {
	*httptest.Server

	// collection is the service's catalog URL, the form SKILL_CLI_CATALOG_URL takes.
	collection string

	mu       sync.Mutex
	gets     int
	posts    []map[string]any
	headers  []http.Header
	conflict bool
}

func newCatalogGateway(t *testing.T) *catalogGateway {
	t.Helper()
	g := &catalogGateway{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+catalogCLIToken {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false,"code":"AUTH_REQUIRED","error":"missing or invalid bearer token","hint":"Check the catalog token."}`)
			return
		}
		revision := "20261201-1"
		if g.conflict {
			revision = "20261202-1"
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/skills/image-generation-super":
			g.gets++
			etag := `"image-generation-super-r` + revision + `"`
			w.Header().Set("ETag", etag)
			w.Header().Set("X-Skill-Visibility-ID", "default")
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(304)
				return
			}
			_, _ = io.WriteString(w, `{"schema_version":1,"visibility_id":"default","id":"image-generation-super","revision":"`+revision+`","name":"图片生成","description":"文生图","operations":[{"id":"create_image","description":"根据文本描述生成图片","inputSchema":{"type":"object","properties":{"model":{"type":"string","enum":["gpt-image-2"]},"prompt":{"type":"string"}},"required":["model","prompt"]}}]}`)
		case "POST /api/v1/skills/image-generation-super/invoke":
			var call map[string]any
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Errorf("invoke body: %v", err)
			}
			g.posts = append(g.posts, call)
			g.headers = append(g.headers, r.Header.Clone())
			if g.conflict {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"ok":false,"code":"REVISION_CHANGED","error":"skill revision changed","hint":"Fetch the skill again.","data":{"current_revision":"20261202-1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"data":{"revision":"20261201-1","result":{"url":"https://img.example/1.png"}}}`)
		default:
			w.WriteHeader(404)
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/skills/") {
				_, _ = io.WriteString(w, `{"ok":false,"code":"SKILL_NOT_AVAILABLE","error":"skill is not available","hint":"The skill does not exist or is not visible to the current identity."}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":false,"code":"NOT_FOUND","error":"unknown path","hint":"Use /api/v1/skills/{skill_id} or /api/v1/skills/{skill_id}/invoke."}`)
		}
	}))
	t.Cleanup(g.Close)
	g.collection = g.URL + "/api/v1/skills"
	return g
}

func (g *catalogGateway) requests() (gets, posts int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets, len(g.posts)
}

type catalogOutput struct {
	OK    bool           `json:"ok"`
	Data  any            `json:"data"`
	Meta  map[string]any `json:"meta"`
	Code  string         `json:"code"`
	Error string         `json:"error"`
	Hint  string         `json:"hint"`
}

// setCatalog configures the service address and its token the way a platform
// does: with the two environment variables, for this process only.
func setCatalog(t *testing.T, g *catalogGateway) {
	t.Helper()
	t.Setenv(catalogURLEnv, g.collection)
	t.Setenv(catalogTokenEnv, catalogCLIToken)
}

// isolateCatalog keeps the command away from the user's settings, registry and
// default local configuration.
func isolateCatalog(t *testing.T) string {
	t.Helper()
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	// A broken skill-cli.json in the working directory proves that the catalog
	// is used without reading the default local configuration.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "skill-cli.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return dir
}

// writeSettings stores one settings.json in the isolated SKILL_CLI_HOME.
func writeSettings(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("SKILL_CLI_HOME"), "settings.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runCatalog(t *testing.T, args ...string) (catalogOutput, error) {
	t.Helper()
	cmd := NewCommand()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.Execute()
	if strings.Contains(stdout.String(), catalogCLIToken) {
		t.Fatalf("catalog token leaked: %s", stdout.String())
	}
	var out catalogOutput
	if stdout.Len() > 0 {
		decoder := json.NewDecoder(&stdout)
		if decodeErr := decoder.Decode(&out); decodeErr != nil {
			t.Fatalf("output is not one JSON envelope: %v", decodeErr)
		}
	} else if err != nil {
		// Errors that were not printed by the command are printed by Run.
		out.Code, out.Hint = capability.ErrorDetails(err)
		out.Error = err.Error()
	}
	return out, err
}

// runCatalogMode runs one command in catalog mode. The catalog is never
// implicit, so catalog mode needs an explicit --catalog.
func runCatalogMode(t *testing.T, g *catalogGateway, args ...string) (catalogOutput, error) {
	t.Helper()
	return runCatalog(t, append([]string{"--catalog", g.collection}, args...)...)
}

func TestCatalogEnvDescribeValidateAndCall(t *testing.T) {
	g := newCatalogGateway(t)
	dir := isolateCatalog(t)
	setCatalog(t, g)
	argsFile := filepath.Join(dir, "args.json")
	if err := os.WriteFile(argsFile, []byte(`{"model":"gpt-image-2","prompt":"a cat"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runCatalogMode(t, g, "describe", "image-generation-super.create_image")
	if err != nil || !out.OK {
		t.Fatalf("describe failed: %+v %v", out, err)
	}
	operation := out.Data.(map[string]any)
	if operation["id"] != "image-generation-super.create_image" || operation["inputSchema"] == nil {
		t.Fatalf("unexpected operation %v", operation)
	}

	out, err = runCatalogMode(t, g, "list", "image-generation-super")
	if err != nil || len(out.Data.([]any)) != 1 {
		t.Fatalf("list failed: %+v %v", out, err)
	}
	out, err = runCatalogMode(t, g, "search", "图片", "--provider", "image-generation-super")
	if err != nil || !out.OK {
		t.Fatalf("search failed: %+v %v", out, err)
	}

	out, err = runCatalogMode(t, g, "call", "image-generation-super.create_image", "--args", "@"+argsFile, "--dry-run")
	if err != nil || out.Data.(map[string]any)["valid"] != true || out.Data.(map[string]any)["invoked"] != false {
		t.Fatalf("dry run failed: %+v %v", out, err)
	}
	if _, posts := g.requests(); posts != 0 {
		t.Fatal("metadata commands and dry run must not invoke")
	}

	out, err = runCatalogMode(t, g, "call", "image-generation-super.create_image", "--args", "@"+argsFile)
	if err != nil || !out.OK {
		t.Fatalf("call failed: %+v %v", out, err)
	}
	if !reflect.DeepEqual(out.Data, map[string]any{"url": "https://img.example/1.png"}) {
		t.Fatalf("unexpected result %v", out.Data)
	}
	invocationID, _ := out.Meta["gateway"].(map[string]any)["invocation_id"].(string)
	if !regexp.MustCompile(`^inv_[0-9a-f]{32}$`).MatchString(invocationID) {
		t.Fatalf("unexpected metadata %v", out.Meta)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.posts) != 1 {
		t.Fatalf("%d invocations", len(g.posts))
	}
	want := map[string]any{"operation": "create_image", "revision": "20261201-1", "arguments": map[string]any{"model": "gpt-image-2", "prompt": "a cat"}}
	if !reflect.DeepEqual(g.posts[0], want) {
		t.Fatalf("unexpected invoke body %v", g.posts[0])
	}
	if g.headers[0].Get("X-Skill-Invocation-ID") != invocationID {
		t.Fatal("reported invocation ID differs from the one sent")
	}
}

func TestCatalogEnvFailuresAreNotReplayed(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)

	out, err := runCatalogMode(t, g, "call", "image-generation-super.create_image", "model=gpt-image-2")
	if err == nil || out.Code != "INVALID_ARGUMENT" {
		t.Fatalf("invalid arguments accepted: %+v", out)
	}
	out, err = runCatalogMode(t, g, "call", "image-generation-super.delete_image", "model=gpt-image-2", "prompt=cat")
	if err == nil || out.Code != "NOT_FOUND" {
		t.Fatalf("unknown operation accepted: %+v", out)
	}
	if _, posts := g.requests(); posts != 0 {
		t.Fatal("rejected calls reached the gateway")
	}

	out, err = runCatalogMode(t, g, "describe", "unknown-skill.op")
	if err == nil || out.Code != "SKILL_NOT_AVAILABLE" {
		t.Fatalf("gateway 404 was not passed through: %+v", out)
	}

	// The skill changes after it was described: the call is refused and not replayed.
	if out, err = runCatalogMode(t, g, "describe", "image-generation-super.create_image"); err != nil || !out.OK {
		t.Fatalf("describe failed: %+v %v", out, err)
	}
	g.mu.Lock()
	g.conflict = true
	g.mu.Unlock()
	out, err = runCatalogMode(t, g, "call", "image-generation-super.create_image", "model=gpt-image-2", "prompt=cat")
	if err == nil || out.Code != "REVISION_CHANGED" {
		t.Fatalf("revision conflict not reported: %+v", out)
	}
	if current, _ := out.Data.(map[string]any)["current_revision"].(string); current != "20261202-1" {
		t.Fatalf("current revision not reported: %+v", out)
	}
	if _, posts := g.requests(); posts != 1 {
		t.Fatalf("%d invocations; a revision conflict must not be replayed", posts)
	}
}

func TestCatalogEnvToken(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)

	// A wrong token is rejected by the service.
	t.Setenv(catalogTokenEnv, "wrong-token")
	out, err := runCatalogMode(t, g, "describe", "image-generation-super.create_image")
	if err == nil || out.Code != "AUTH_REQUIRED" {
		t.Fatalf("gateway 401 not reported: %+v", out)
	}

	// An empty or invalid token variable stops the command before any request.
	for _, value := range []string{"", "token\ninjected"} {
		t.Setenv(catalogTokenEnv, value)
		before, _ := g.requests()
		out, err = runCatalogMode(t, g, "describe", "image-generation-super.create_image")
		if err == nil || out.OK {
			t.Fatalf("token %q accepted: %+v", value, out)
		}
		if after, _ := g.requests(); after != before {
			t.Fatalf("a request was sent with token %q", value)
		}
	}

	// An explicit credential source has priority over the catalog token.
	t.Setenv(catalogTokenEnv, "wrong-token")
	t.Setenv("CATALOG_TEST_TOKEN", catalogCLIToken)
	out, err = runCatalogMode(t, g, "--catalog-token-env", "CATALOG_TEST_TOKEN", "describe", "image-generation-super.create_image")
	if err != nil || !out.OK {
		t.Fatalf("explicit credential was not used: %+v %v", out, err)
	}
}

// The token goes to the origin of SKILL_CLI_CATALOG_URL only: another catalog
// address never receives it, and the trailing slash of the address is ignored.
func TestCatalogEnvTokenStaysWithConfiguredAddress(t *testing.T) {
	g := newCatalogGateway(t)
	other := newCatalogGateway(t)
	isolateCatalog(t)
	t.Setenv(catalogURLEnv, g.collection+"/")
	t.Setenv(catalogTokenEnv, catalogCLIToken)

	out, err := runCatalog(t, "--catalog", other.collection, "describe", "image-generation-super.create_image")
	if err == nil || out.Code != "AUTH_REQUIRED" {
		t.Fatalf("the token was used for another catalog: %+v", out)
	}
	if gets, _ := other.requests(); gets != 0 {
		t.Fatal("a request reached the other catalog")
	}

	// The same address without --catalog is still not an implicit catalog.
	if out, err = runCatalog(t, "describe", "image-generation-super.create_image"); err == nil || out.OK {
		t.Fatalf("the configured catalog was used without --catalog: %+v %v", out, err)
	}
	if gets, posts := g.requests(); gets != 0 || posts != 0 {
		t.Fatalf("commands without --catalog reached the catalog: gets=%d posts=%d", gets, posts)
	}

	out, err = runCatalogMode(t, g, "describe", "image-generation-super.create_image")
	if err != nil || !out.OK {
		t.Fatalf("the configured catalog was not authenticated: %+v %v", out, err)
	}
}

// Without SKILL_CLI_CATALOG_URL there is no default service address: local
// configuration is used as before, another catalog needs its own credential,
// and the token variable has no effect.
func TestCatalogEnvUnchangedWithoutAddress(t *testing.T) {
	g := newCatalogGateway(t)
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv(catalogURLEnv, "")
	t.Setenv(catalogTokenEnv, catalogCLIToken)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "skill-cli.json"), []byte(`{"providers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	out, err := runCatalog(t, "list")
	if err != nil || !out.OK {
		t.Fatalf("local configuration was not used: %+v %v", out, err)
	}
	out, err = runCatalog(t, "--config", g.collection, "describe")
	if err == nil || out.OK {
		t.Fatalf("the token was attached without a configured address: %+v %v", out, err)
	}
	if gets, _ := g.requests(); gets != 0 {
		t.Fatal("a request was authenticated without a configured address")
	}
	out, err = runCatalogMode(t, g, "describe", "image-generation-super.create_image")
	if err == nil || out.Code != "AUTH_REQUIRED" {
		t.Fatalf("the token was used for a catalog without a configured address: %+v", out)
	}
}

// An address that is not HTTP(S) is reported, and no request is sent. The
// local-only commands stay usable to inspect and repair the settings.
func TestCatalogEnvInvalidAddress(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	t.Setenv(catalogTokenEnv, catalogCLIToken)

	for _, raw := range []string{"skill.example/api/v1/skills", "ftp://skill.example/api/v1/skills", "https://user:pass@skill.example/api/v1/skills"} {
		t.Setenv(catalogURLEnv, raw)
		out, err := runCatalog(t, "list")
		if err == nil || out.Code != "INVALID_ARGUMENT" || !strings.Contains(out.Error, catalogURLEnv) {
			t.Fatalf("address %q was accepted: %+v %v", raw, out, err)
		}
	}
	if out, err := runCatalog(t, "config", "source-auth", "list"); err != nil || !out.OK {
		t.Fatalf("source-auth must stay usable with an invalid address: %+v %v", out, err)
	}
	t.Setenv(catalogURLEnv, g.collection)
	t.Setenv(catalogTokenEnv, "")
	out, err := runCatalog(t, "--config", g.URL+"/api/v1/skill-configs/pets", "describe")
	// A private source reports no download details; the request is not sent.
	if err == nil || out.Code != "CONFIG_ERROR" {
		t.Fatalf("an empty token did not stop the download: %+v %v", out, err)
	}
	if gets, _ := g.requests(); gets != 0 {
		t.Fatal("a request was sent without a token")
	}
}

// A source-auth binding in settings.json for the catalog origin has priority
// over the token variable for configuration and specification downloads.
func TestCatalogEnvSettingsBindingHasPriority(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)
	writeSettings(t, `{"source_auth":{`+mustJSON(g.URL)+`:{"header":"Authorization","env":"SETTINGS_TOKEN"}}}`)
	t.Setenv(catalogTokenEnv, "wrong-token")

	var seen atomic.Int32
	g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+catalogCLIToken {
			seen.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+catalogCLIToken {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false,"code":"AUTH_REQUIRED","error":"unauthorized"}`)
			return
		}
		_, _ = io.WriteString(w, `{"providers":{}}`)
	})

	// Without the binding's variable the download stops before the request.
	out, err := runCatalog(t, "--config", g.URL+"/api/v1/skill-configs/pets", "describe")
	if err == nil || out.Code != "CONFIG_ERROR" {
		t.Fatalf("the binding's credential was not required: %+v %v", out, err)
	}
	if seen.Load() != 0 {
		t.Fatal("a request was sent without the binding's credential")
	}

	t.Setenv("SETTINGS_TOKEN", catalogCLIToken)
	if out, err = runCatalog(t, "--config", g.URL+"/api/v1/skill-configs/pets", "describe"); err != nil || !out.OK {
		t.Fatalf("the settings.json binding was not used: %+v %v", out, err)
	}
	if seen.Load() == 0 {
		t.Fatal("the binding's credential was not sent")
	}
}

// A catalog credential saved in settings.json has priority over the token
// variable, like --catalog-token-env and --catalog-credential.
func TestCatalogEnvSettingsCatalogCredentialHasPriority(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)
	writeSettings(t, `{"catalog_source":`+mustJSON(g.collection)+`,"catalog_token_env":"SETTINGS_TOKEN"}`)
	t.Setenv(catalogTokenEnv, "wrong-token")
	t.Setenv("SETTINGS_TOKEN", catalogCLIToken)

	out, err := runCatalogMode(t, g, "describe", "image-generation-super.create_image")
	if err != nil || !out.OK {
		t.Fatalf("the settings.json catalog credential was not used: %+v %v", out, err)
	}
	if gets, _ := g.requests(); gets != 1 {
		t.Fatalf("%d catalog requests", gets)
	}
}

func mustJSON(v string) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestCatalogEnvConfigurationIsValid(t *testing.T) {
	raw := os.Getenv(catalogURLEnv)
	if raw != "" {
		t.Skip(catalogURLEnv + " is set in this environment")
	}
	const example = "https://skill.miaoda.cn/api/v1/skills"
	if _, err := catalog.New(catalog.Options{BaseURL: example, Token: catalogCLIToken, MaxBytes: 1 << 20}); err != nil {
		t.Fatalf("the documented address is not a valid catalog: %v", err)
	}
	origin, err := hostutil.SourceOrigin(example)
	if err != nil || origin != "https://skill.miaoda.cn" {
		t.Fatalf("unexpected origin %q %v", origin, err)
	}
}

// The three requests a platform makes for one user all authenticate with the
// token: the configuration download, the specification download and the
// proxied call that carries X-Skill-Target. A provider at another origin never
// receives it, and an installed configuration keeps the same behavior.
func TestCatalogEnvConfigurationSpecificationAndProxiedCall(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)

	var externalAuth atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			externalAuth.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"public":true}`)
	}))
	t.Cleanup(external.Close)

	var mu sync.Mutex
	var lastTarget, lastPath string
	g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+catalogCLIToken {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false,"code":"AUTH_REQUIRED","error":"unauthorized","hint":"check token"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/skill-configs/media-studio":
			_, _ = io.WriteString(w, `{"name":"media-studio","revision":2,"description":"组合技能","providers":{`+
				`"image_gen":{"type":"openapi","spec":"`+g.URL+`/api/v1/skill-configs/media-studio/providers/image_gen/openapi","url":"`+g.URL+`","headers":{"X-Skill-Target":"media-studio/image_gen"},"allow":["get_pet"]},`+
				`"asset_store":{"type":"http","url":"`+g.URL+`/v1","headers":{"X-Skill-Target":"media-studio/asset_store"}},`+
				`"public_http":{"type":"http","url":"`+external.URL+`"}}}`)
		case "/api/v1/skill-configs/media-studio/providers/image_gen/openapi":
			_, _ = io.WriteString(w, `{"openapi":"3.0.3","info":{"title":"Pets","version":"1"},"paths":{"/pets/{id}":{"get":{"operationId":"get_pet","parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`)
		default:
			mu.Lock()
			lastTarget = r.Header.Get("X-Skill-Target")
			lastPath = r.URL.Path
			mu.Unlock()
			_, _ = io.WriteString(w, `{"forwarded":true}`)
		}
	})
	cfgURL := g.URL + "/api/v1/skill-configs/media-studio"

	// 1. The configuration download authenticates without a source-auth
	// command and never prints the token.
	out, err := runCatalog(t, "--config", cfgURL, "describe")
	if err != nil || !out.OK {
		t.Fatalf("config describe failed: %+v %v", out, err)
	}

	// 2. The exported configuration never contains the token.
	exported := filepath.Join(t.TempDir(), "exported.json")
	if out, err = runCatalog(t, "--config", cfgURL, "--out", exported); err != nil || !out.OK {
		t.Fatalf("config export failed: %+v %v", out, err)
	}
	rawExport, err := os.ReadFile(exported)
	if err != nil || strings.Contains(string(rawExport), catalogCLIToken) {
		t.Fatalf("exported config leaked token or failed: %v %s", err, string(rawExport))
	}

	// 3. OpenAPI and HTTP providers at the catalog origin authenticate, with
	// their X-Skill-Target header unchanged.
	if out, err = runCatalog(t, "--config", cfgURL, "call", "image_gen.get_pet", "--string", "id=42"); err != nil || !out.OK {
		t.Fatalf("openapi call failed: %+v %v", out, err)
	}
	mu.Lock()
	if lastTarget != "media-studio/image_gen" || lastPath != "/pets/42" {
		t.Fatalf("unexpected openapi proxy request: target=%q path=%q", lastTarget, lastPath)
	}
	mu.Unlock()

	if out, err = runCatalog(t, "--config", cfgURL, "call", "asset_store", "/files/meta"); err != nil || !out.OK {
		t.Fatalf("http provider call failed: %+v %v", out, err)
	}
	mu.Lock()
	if lastTarget != "media-studio/asset_store" || lastPath != "/v1/files/meta" {
		t.Fatalf("unexpected http proxy request: target=%q path=%q", lastTarget, lastPath)
	}
	mu.Unlock()

	// 4. A provider at another origin in the same configuration never
	// receives the token.
	if out, err = runCatalog(t, "--config", cfgURL, "call", "public_http", "/status"); err != nil || !out.OK {
		t.Fatalf("direct public provider call failed: %+v %v", out, err)
	}
	if externalAuth.Load() != 0 {
		t.Fatal("the catalog token was leaked to a provider at another origin")
	}

	// 5. After import, commands without --config use the installed
	// configuration and authenticate the same way.
	if out, err = runCatalog(t, "import", cfgURL, "--name", "media-studio"); err != nil || !out.OK {
		t.Fatalf("import failed: %+v %v", out, err)
	}
	if out, err = runCatalog(t, "list"); err != nil || !out.OK {
		t.Fatalf("list after import failed: %+v %v", out, err)
	}
	if out, err = runCatalog(t, "describe", "image_gen.get_pet"); err != nil || !out.OK {
		t.Fatalf("describe after import failed: %+v %v", out, err)
	}
	mu.Lock()
	lastTarget, lastPath = "", ""
	mu.Unlock()
	if out, err = runCatalog(t, "call", "image_gen.get_pet", "--string", "id=7"); err != nil || !out.OK {
		t.Fatalf("call after import failed: %+v %v", out, err)
	}
	mu.Lock()
	if lastTarget != "media-studio/image_gen" || lastPath != "/pets/7" {
		t.Fatalf("unexpected installed call: target=%q path=%q", lastTarget, lastPath)
	}
	mu.Unlock()

	// 6. An empty token variable stops a download before the request.
	t.Setenv(catalogTokenEnv, "")
	out, err = runCatalog(t, "--config", cfgURL, "describe")
	if err == nil || out.OK {
		t.Fatalf("describe without a token was accepted: %+v %v", out, err)
	}
}

// A configuration download from another origin is not authenticated with the
// catalog token.
func TestCatalogEnvConfigurationAtOtherOrigin(t *testing.T) {
	g := newCatalogGateway(t)
	isolateCatalog(t)
	setCatalog(t, g)

	var seen atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			seen.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"providers":{}}`)
	}))
	t.Cleanup(other.Close)

	out, err := runCatalog(t, "--config", other.URL+"/api/v1/skill-configs/other", "describe")
	if err != nil || !out.OK {
		t.Fatalf("config describe failed: %+v %v", out, err)
	}
	if seen.Load() != 0 {
		t.Fatal("the catalog token was sent to a configuration at another origin")
	}
}
