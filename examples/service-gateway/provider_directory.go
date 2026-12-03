package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"
	"go.yaml.in/yaml/v4"
)

// This public subset intentionally has no execution, environment, credentials,
// local paths or host trust policy. The directory publishes native definitions.
type providerDefinition struct {
	Type        string   `json:"type"`
	Transport   string   `json:"transport,omitempty"`
	URL         string   `json:"url,omitempty"`
	Spec        string   `json:"spec,omitempty"`
	Description string   `json:"description,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Allow       []string `json:"allow,omitempty"`
}
type skillProviderRegistration struct {
	providerDefinition
	OpenAPIFile string `json:"openapi_file,omitempty"`
}
type skillConfigRegistration struct {
	Name        string                               `json:"name"`
	Revision    int64                                `json:"revision"`
	Description string                               `json:"description"`
	Providers   map[string]skillProviderRegistration `json:"providers"`
}
type skillConfigDocument struct {
	Name        string                        `json:"name"`
	Revision    int64                         `json:"revision"`
	Description string                        `json:"description"`
	Providers   map[string]providerDefinition `json:"providers"`
}
type specSnapshot struct {
	data        []byte
	media, etag string
}
type skillConfigSnapshot struct {
	document skillConfigDocument
	specs    map[string]specSnapshot
}

var providerName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func validGatewayToken(value string) bool {
	return len(value) >= 24 && len(value) <= 64<<10 && strings.IndexFunc(value, func(r rune) bool { return r < 33 || r == 127 }) < 0
}
func providerOrigin(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("public_url must be an explicit HTTP(S) origin without credentials, path or query")
	}
	return strings.TrimRight(raw, "/"), nil
}
func providerEndpoint(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.Opaque == "" && (u.Scheme == "http" || u.Scheme == "https")
}
func resolveProviderFiles(cfg *config, filename string) error {
	base, e := filepath.Abs(filepath.Dir(filename))
	if e != nil {
		return e
	}
	for i := range cfg.SkillConfigs {
		for name, provider := range cfg.SkillConfigs[i].Providers {
			if provider.OpenAPIFile != "" && !filepath.IsAbs(provider.OpenAPIFile) {
				provider.OpenAPIFile = filepath.Join(base, provider.OpenAPIFile)
				cfg.SkillConfigs[i].Providers[name] = provider
			}
		}
	}
	return nil
}

func rejectExternalRefs(value any) error {
	check := func(key string, value any) error {
		if key == "$ref" || key == "$dynamicRef" || key == "operationRef" {
			text, ok := value.(string)
			if !ok || !strings.HasPrefix(text, "#") {
				return errors.New("spec must be self-contained; external refs are forbidden")
			}
		}
		return rejectExternalRefs(value)
	}
	switch object := value.(type) {
	case map[string]any:
		for key, value := range object {
			if e := check(key, value); e != nil {
				return e
			}
		}
	case map[any]any:
		for key, value := range object {
			if text, ok := key.(string); ok {
				if e := check(text, value); e != nil {
					return e
				}
			} else {
				return errors.New("spec mapping keys must be strings")
			}
		}
	case []any:
		for _, value := range object {
			if e := rejectExternalRefs(value); e != nil {
				return e
			}
		}
	}
	return nil
}
func loadProviderSpec(filename string) ([]byte, string, any, error) {
	fail := func() ([]byte, string, any, error) {
		return nil, "", nil, errors.New("OpenAPI spec must be a bounded, valid, self-contained regular JSON/YAML file")
	}
	before, e := os.Lstat(filename)
	if e != nil || !before.Mode().IsRegular() || before.Size() > maxBytes {
		return fail()
	}
	file, e := os.Open(filename)
	if e != nil {
		return fail()
	}
	defer file.Close()
	stat, e := file.Stat()
	if e != nil || !os.SameFile(before, stat) {
		return fail()
	}
	raw, e := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if e != nil || len(raw) > maxBytes {
		return fail()
	}
	after, e := file.Stat()
	if e != nil || after.Size() != stat.Size() || !after.ModTime().Equal(stat.ModTime()) {
		return fail()
	}
	var tree any
	if yaml.Unmarshal(raw, &tree) != nil || rejectExternalRefs(tree) != nil {
		return fail()
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	loader.ReadFromURIFunc = func(*openapi3.Loader, *url.URL) ([]byte, error) {
		return nil, errors.New("external spec access forbidden")
	}
	doc, e := loader.LoadFromData(raw)
	if e != nil || doc == nil || (!strings.HasPrefix(doc.OpenAPI, "3.0.") && !strings.HasPrefix(doc.OpenAPI, "3.1.")) {
		return fail()
	}
	if doc.JSONSchemaDialect != "" && doc.JSONSchemaDialect != "https://spec.openapis.org/oas/3.1/dialect/base" && doc.JSONSchemaDialect != "https://json-schema.org/draft/2020-12/schema" {
		return fail()
	}
	if e = doc.Validate(context.Background()); e != nil {
		return fail()
	}
	media := "application/yaml"
	if json.Valid(raw) {
		media = "application/json"
	}
	return raw, media, tree, nil
}
func (g *gateway) loadSkillConfigs() error {
	g.skillConfigs = map[string]skillConfigSnapshot{}
	if len(g.cfg.SkillConfigs) == 0 {
		return nil
	}
	origin, e := providerOrigin(g.cfg.PublicURL)
	if e != nil {
		return e
	}
	total := 0
	seenNames := map[string]bool{}
	for _, registration := range g.cfg.SkillConfigs {
		if !providerName.MatchString(registration.Name) || seenNames[strings.ToLower(registration.Name)] || registration.Revision <= 0 || len(registration.Description) > 8192 || strings.IndexFunc(registration.Description, func(r rune) bool { return r < 32 && r != '\n' && r != '\r' && r != '\t' }) >= 0 || len(registration.Providers) == 0 || len(registration.Providers) > 32 {
			return errors.New("invalid skill configuration registration")
		}
		seenNames[strings.ToLower(registration.Name)] = true
		snapshot := skillConfigSnapshot{document: skillConfigDocument{registration.Name, registration.Revision, registration.Description, map[string]providerDefinition{}}, specs: map[string]specSnapshot{}}
		seenProviders := map[string]bool{}
		for name, entry := range registration.Providers {
			if !providerName.MatchString(name) || seenProviders[strings.ToLower(name)] {
				return errors.New("invalid or case-insensitive duplicate provider name")
			}
			seenProviders[strings.ToLower(name)] = true
			p := entry.providerDefinition
			if p.Spec != "" {
				return errors.New("use trusted openapi_file instead of a remote spec URL")
			}
			switch p.Type {
			case "openapi":
				if entry.OpenAPIFile == "" || p.Transport != "" || p.URL != "" && !providerEndpoint(p.URL) {
					return errors.New("OpenAPI provider requires openapi_file and optional HTTP(S) API URL")
				}
				raw, media, tree, e := loadProviderSpec(entry.OpenAPIFile)
				if e != nil {
					return e
				}
				// Preserve exact bytes while refusing reflected credentials in both parsed
				// values and YAML comments, which are absent from the parsed document.
				if g.hasSecret(tree) || g.hasSecret(string(raw)) {
					return errors.New("spec contains a gateway credential")
				}
				total += len(raw)
				if total > 64<<20 {
					return errors.New("spec snapshots exceed64MiB aggregate budget")
				}
				p.Spec = origin + "/api/v1/skill-configs/" + url.PathEscape(registration.Name) + "/providers/" + url.PathEscape(name) + "/openapi"
				sum := sha256.Sum256(raw)
				snapshot.specs[name] = specSnapshot{raw, media, `"` + hex.EncodeToString(sum[:]) + `"`}
			case "mcp":
				if !providerEndpoint(p.URL) || entry.OpenAPIFile != "" || (p.Transport != "" && p.Transport != "http" && p.Transport != "sse") {
					return errors.New("MCP provider requires an HTTP(S) endpoint and http/sse transport")
				}
				if p.Transport == "" {
					p.Transport = "http"
				}
			case "http":
				if !providerEndpoint(p.URL) || p.Transport != "" || entry.OpenAPIFile != "" {
					return errors.New("HTTP provider requires a base URL")
				}
			default:
				return errors.New("provider type must be openapi, mcp or http")
			}
			snapshot.document.Providers[name] = p
		}
		if g.hasSecret(snapshot.document) {
			return errors.New("skill configuration contains a gateway credential")
		}
		g.skillConfigs[registration.Name] = snapshot
	}
	return nil
}
func (g *gateway) skillConfigRoutes(r chi.Router) {
	r.Get("/api/v1/skill-configs/{name}", func(w http.ResponseWriter, req *http.Request) {
		snapshot, ok := g.skillConfigs[chi.URLParam(req, "name")]
		if !ok {
			sendError(w, bad(404, "SKILL_CONFIG_NOT_FOUND"), nil)
			return
		}
		etag := `"` + digest(snapshot.document) + `"`
		w.Header().Set("ETag", etag)
		if req.Header.Get("If-None-Match") == etag {
			w.WriteHeader(304)
			return
		}
		send(w, 200, snapshot.document)
	})
	r.Get("/api/v1/skill-configs/{skill}/providers/{provider}/openapi", func(w http.ResponseWriter, req *http.Request) {
		skill, ok := g.skillConfigs[chi.URLParam(req, "skill")]
		if !ok {
			sendError(w, bad(404, "SKILL_CONFIG_NOT_FOUND"), nil)
			return
		}
		name := chi.URLParam(req, "provider")
		if _, ok := skill.document.Providers[name]; !ok {
			sendError(w, bad(404, "PROVIDER_NOT_FOUND"), nil)
			return
		}
		spec, ok := skill.specs[name]
		if !ok {
			sendError(w, bad(404, "OPENAPI_NOT_AVAILABLE"), nil)
			return
		}
		w.Header().Set("Content-Type", spec.media)
		w.Header().Set("ETag", spec.etag)
		if req.Header.Get("If-None-Match") == spec.etag {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(spec.data)))
		w.WriteHeader(200)
		w.Write(spec.data)
	})
}
