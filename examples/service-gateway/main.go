// A standalone reference gateway bridging a trusted skill-cli Runtime host.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const maxBytes = 16 << 20

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var targetID = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_.-]+$`)
var invocationID = regexp.MustCompile(`^inv_[a-f0-9]{32}$`)
var contractHash = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var safeCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

type mapping struct {
	ID     string `json:"id"`
	Target string `json:"target"`
}
type registration struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Revision    string    `json:"revision"`
	Operations  []mapping `json:"operations"`
}
type config struct {
	PublicURL    string                    `json:"public_url,omitempty"`
	OpenAPISpecs map[string]string         `json:"openapi_specs,omitempty"`
	SkillConfigs []skillConfigRegistration `json:"skill_configs,omitempty"`
	BackendURL   string                    `json:"backend_url"`
	Skills       []registration            `json:"skills"`
}
type operation struct {
	ID           string `json:"id"`
	Description  string `json:"description"`
	InputSchema  any    `json:"inputSchema"`
	OutputSchema any    `json:"outputSchema,omitempty"`
	Annotations  any    `json:"annotations,omitempty"`
}
type document struct {
	SchemaVersion int         `json:"schema_version"`
	VisibilityID  string      `json:"visibility_id"`
	ID            string      `json:"id"`
	Revision      string      `json:"revision"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Operations    []operation `json:"operations"`
}
type envelope struct {
	OK   *bool  `json:"ok"`
	Data any    `json:"data"`
	Code string `json:"code"`
}
type gateway struct {
	cfg                         config
	front, back, view, registry string
	client                      *http.Client
	skillConfigs                map[string]skillConfigSnapshot
	openAPISpecs                map[string]specSnapshot
}
type fault struct {
	status int
	code   string
}

func (f *fault) Error() string          { return f.code }
func bad(status int, code string) error { return &fault{status, code} }
func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func main() {
	file := flag.String("config", "gateway.json", "Trusted local provider directory and optional legacy runtime registry")
	listen := flag.String("listen", "127.0.0.1:8788", "Loopback listener; deploy behind a trusted TLS/auth boundary")
	flag.Parse()
	host, _, e := net.SplitHostPort(*listen)
	if e != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("listen must be a literal loopback IP")
	}
	f, e := os.Open(*file)
	if e != nil {
		log.Fatal("cannot open gateway configuration")
	}
	defer f.Close()
	var cfg config
	raw, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 || decode(strings.NewReader(string(raw)), &cfg) != nil {
		log.Fatal("invalid gateway configuration")
	}
	if e = resolveProviderFiles(&cfg, *file); e != nil {
		log.Fatal("invalid provider spec file configuration")
	}
	g, e := newGateway(cfg, os.Getenv("PLUGIN_GATEWAY_TOKEN"), os.Getenv("SKILL_CLI_GATEWAY_TOKEN"))
	if e != nil {
		log.Fatal(e)
	}
	s := &http.Server{Addr: *listen, Handler: g.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 70 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("reference plugin gateway listening on %s", *listen)
	log.Fatal(s.ListenAndServe())
}

func newGateway(cfg config, front, back string) (*gateway, error) {
	if !validGatewayToken(front) {
		return nil, errors.New("set a single-line frontend gateway token of at least24 bytes")
	}
	if len(cfg.Skills) > 0 {
		if !validGatewayToken(back) || front == back {
			return nil, errors.New("set a distinct single-line backend gateway token of at least24 bytes")
		}
		u, e := url.Parse(cfg.BackendURL)
		if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
			return nil, errors.New("backend must be a trusted HTTPS origin or literal loopback HTTP origin")
		}
	}
	if len(cfg.Skills) > 1000 || len(cfg.SkillConfigs) > 1000 || len(cfg.OpenAPISpecs) > 1000 ||
		len(cfg.Skills)+len(cfg.SkillConfigs)+len(cfg.OpenAPISpecs) == 0 {
		return nil, errors.New("configure 1–1000 entries per directory resource type")
	}
	seen := map[string]bool{}
	for _, s := range cfg.Skills {
		if !identifier.MatchString(s.ID) || seen[s.ID] || s.Revision == "" || len(s.Revision) > 64 || len(s.Operations) == 0 || len(s.Operations) > 32 {
			return nil, errors.New("invalid skill registry")
		}
		seen[s.ID] = true
		ops := map[string]bool{}
		for _, op := range s.Operations {
			if !identifier.MatchString(op.ID) || !targetID.MatchString(op.Target) || ops[op.ID] {
				return nil, errors.New("invalid operation mapping")
			}
			ops[op.ID] = true
		}
	}
	sort.Slice(cfg.Skills, func(i, j int) bool { return cfg.Skills[i].ID < cfg.Skills[j].ID })
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	g := &gateway{cfg: cfg, front: front, back: back, view: digest([]string{front, back, cfg.BackendURL}), registry: digest(cfg), client: &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("backend redirects refused") }}}
	if e := g.loadSkillConfigs(); e != nil {
		return nil, e
	}
	return g, nil
}

func decode(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}
func (g *gateway) hasSecret(v any) bool {
	b, _ := json.Marshal(v)
	for _, s := range []string{g.front, g.back} {
		if s == "" {
			continue
		}
		quoted, _ := json.Marshal(s)
		if strings.Contains(string(b), string(quoted[1:len(quoted)-1])) {
			return true
		}
	}
	return false
}
func (g *gateway) redact(v any) any {
	switch x := v.(type) {
	case string:
		for _, s := range []string{g.front, g.back} {
			if s == "" {
				continue
			}
			x = strings.ReplaceAll(x, s, "[REDACTED]")
		}
		return x
	case []any:
		for i := range x {
			x[i] = g.redact(x[i])
		}
	case map[string]any:
		out := map[string]any{}
		for k, v := range x {
			out[g.redact(k).(string)] = g.redact(v)
		}
		return out
	}
	return v
}
func (g *gateway) backend(ctx context.Context, body any) (envelope, error) {
	var out envelope
	b, e := json.Marshal(body)
	if e != nil || len(b) > 1<<20 {
		return out, bad(400, "INVALID_ARGUMENT")
	}
	r, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(g.cfg.BackendURL, "/")+"/v1/invoke", strings.NewReader(string(b)))
	if e != nil {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	r.Header.Set("Authorization", "Bearer "+g.back)
	r.Header.Set("Content-Type", "application/json")
	resp, e := g.client.Do(r)
	if e != nil {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	defer resp.Body.Close()
	// Only these backend envelope fields are used; tolerate documented meta/error/hint.
	var wire map[string]json.RawMessage
	raw, e := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if e != nil || len(raw) > maxBytes || decode(strings.NewReader(string(raw)), &wire) != nil {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	if json.Unmarshal(wire["ok"], &out.OK) != nil || out.OK == nil {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	if len(wire["data"]) > 0 {
		d := json.NewDecoder(strings.NewReader(string(wire["data"])))
		d.UseNumber()
		if d.Decode(&out.Data) != nil {
			return out, bad(502, "PROVIDER_UNAVAILABLE")
		}
	}
	_ = json.Unmarshal(wire["code"], &out.Code)
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	if !*out.OK {
		code := out.Code
		if !safeCode.MatchString(code) || g.hasSecret(code) {
			code = "UPSTREAM_ERROR"
		}
		return out, bad(422, code)
	}
	if resp.StatusCode != 200 {
		return out, bad(502, "PROVIDER_UNAVAILABLE")
	}
	return out, nil
}

func asOperation(id string, data any) (operation, error) {
	m, ok := data.(map[string]any)
	if !ok || m["inputSchema"] == nil {
		return operation{}, bad(502, "SCHEMA_UNSUPPORTED")
	}
	description, _ := m["description"].(string)
	return operation{ID: id, Description: description, InputSchema: m["inputSchema"], OutputSchema: m["outputSchema"], Annotations: m["annotations"]}, nil
}
func (g *gateway) describe(ctx context.Context, s registration) (document, error) {
	doc := document{SchemaVersion: 1, VisibilityID: g.view, ID: s.ID, Name: s.Name, Description: s.Description, Operations: []operation{}}
	for _, op := range s.Operations {
		out, e := g.backend(ctx, map[string]any{"action": "describe", "target": op.Target})
		if e != nil {
			var f *fault
			if errors.As(e, &f) && f.status == 422 {
				status := http.StatusBadGateway
				if f.code == "TIMEOUT" {
					status = http.StatusGatewayTimeout
				}
				return doc, bad(status, f.code)
			}
			return doc, e
		}
		item, e := asOperation(op.ID, out.Data)
		if e != nil {
			return doc, e
		}
		doc.Operations = append(doc.Operations, item)
		encoded, _ := json.Marshal(doc)
		if len(encoded) > maxBytes-1024 {
			return document{}, bad(502, "SCHEMA_TOO_LARGE")
		}
	}
	if g.hasSecret(doc) {
		return document{}, bad(502, "PROVIDER_UNAVAILABLE")
	}
	doc.Revision = s.Revision + "-" + digest(struct {
		Document document
		Mappings []mapping
	}{doc, s.Operations})[:24]
	if g.hasSecret(doc) {
		return document{}, bad(502, "PROVIDER_UNAVAILABLE")
	}
	return doc, nil
}
func (g *gateway) find(id string) (registration, bool) {
	for _, s := range g.cfg.Skills {
		if s.ID == id {
			return s, true
		}
	}
	return registration{}, false
}
func send(w http.ResponseWriter, status int, data any) {
	encoded, err := json.Marshal(data)
	if err != nil || len(encoded) > maxBytes {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"ok":false,"code":"RESULT_TOO_LARGE","error":"Gateway response exceeds its size limit"}`)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(append(encoded, '\n'))
}
func sendError(w http.ResponseWriter, e error, data any) {
	f := &fault{502, "PROVIDER_UNAVAILABLE"}
	_ = errors.As(e, &f)
	out := map[string]any{"ok": false, "code": f.code, "error": "Gateway request failed", "hint": "Inspect the definition and upstream state; never blindly replay an uncertain invocation."}
	if data != nil {
		out["data"] = data
	}
	send(w, f.status, out)
}

// Only invocation/validation failures use the logical business envelope.
// Metadata failures must not masquerade as successful skill documents.
func sendInvocationError(w http.ResponseWriter, e error, data any) {
	var f *fault
	if errors.As(e, &f) && f.status == 422 {
		sendError(w, bad(http.StatusOK, f.code), data)
		return
	}
	sendError(w, e, data)
}

func (g *gateway) handler() http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "private, no-cache")
			if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+g.front)) != 1 {
				sendError(w, bad(401, "AUTH_REQUIRED"), nil)
				return
			}
			ctx, cancel := context.WithTimeout(req.Context(), 60*time.Second)
			defer cancel()
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) { sendError(w, bad(404, "NOT_FOUND"), nil) })
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) { sendError(w, bad(405, "INVALID_ARGUMENT"), nil) })
	g.skillConfigRoutes(r)
	r.Get("/api/v1/skills", g.search)
	r.Get("/api/v1/skills/{skill_id}", func(w http.ResponseWriter, req *http.Request) {
		s, ok := g.find(chi.URLParam(req, "skill_id"))
		if !ok {
			sendError(w, bad(404, "SKILL_NOT_AVAILABLE"), nil)
			return
		}
		doc, e := g.describe(req.Context(), s)
		if e != nil {
			sendError(w, e, nil)
			return
		}
		etag := `"` + digest(doc) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Skill-Visibility-ID", doc.VisibilityID)
		if req.Header.Get("If-None-Match") == etag {
			w.WriteHeader(304)
			return
		}
		send(w, 200, doc)
	})
	r.Post("/api/v1/skills/{skill_id}/invoke", g.invoke)
	return r
}

func (g *gateway) invoke(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s, ok := g.find(chi.URLParam(req, "skill_id"))
	if !ok {
		sendError(w, bad(404, "SKILL_NOT_AVAILABLE"), nil)
		return
	}
	if !invocationID.MatchString(req.Header.Get("X-Skill-Invocation-ID")) {
		sendError(w, bad(400, "INVALID_ARGUMENT"), nil)
		return
	}
	var input struct {
		Operation string         `json:"operation"`
		Revision  string         `json:"revision"`
		Arguments map[string]any `json:"arguments"`
	}
	if decode(http.MaxBytesReader(w, req.Body, 1<<20), &input) != nil || input.Operation == "" || input.Revision == "" || input.Arguments == nil {
		sendError(w, bad(400, "INVALID_ARGUMENT"), nil)
		return
	}
	index := -1
	for i, op := range s.Operations {
		if op.ID == input.Operation {
			index = i
			break
		}
	}
	if index < 0 {
		sendError(w, bad(404, "NOT_FOUND"), nil)
		return
	}
	doc, e := g.describe(req.Context(), s)
	if e != nil {
		sendError(w, e, nil)
		return
	}
	if doc.Revision != input.Revision {
		sendError(w, bad(409, "REVISION_CHANGED"), nil)
		return
	}
	target := s.Operations[index].Target
	plan, e := g.backend(req.Context(), map[string]any{"action": "plan", "target": target, "args": input.Arguments})
	if e != nil {
		sendInvocationError(w, e, g.redact(plan.Data))
		return
	}
	p, ok := plan.Data.(map[string]any)
	hash, _ := p["contractHash"].(string)
	planned, e := asOperation(input.Operation, p["contract"])
	if !ok || e != nil || !contractHash.MatchString(hash) {
		sendError(w, bad(502, "SCHEMA_UNSUPPORTED"), nil)
		return
	}
	if digest(planned) != digest(doc.Operations[index]) {
		sendError(w, bad(409, "REVISION_CHANGED"), nil)
		return
	}
	out, e := g.backend(req.Context(), map[string]any{"action": "call", "target": target, "args": input.Arguments, "expectedContract": hash})
	if e != nil {
		var f *fault
		if errors.As(e, &f) && f.code == "CONTRACT_CHANGED" {
			sendError(w, bad(409, "REVISION_CHANGED"), nil)
		} else {
			sendInvocationError(w, e, g.redact(out.Data))
		}
		return
	}
	// IDs are accepted for correlation, not acknowledged as durable deduplication.
	send(w, 200, map[string]any{"ok": true, "data": map[string]any{"revision": doc.Revision, "result": g.redact(out.Data)}})
}

type cursor struct {
	Offset   int    `json:"offset"`
	Expires  int64  `json:"expires"`
	Query    string `json:"query"`
	Registry string `json:"registry"`
}

func (g *gateway) encodeCursor(offset int, q string) string {
	raw, _ := json.Marshal(cursor{offset, time.Now().Add(5 * time.Minute).Unix(), digest(q), g.registry})
	m := hmac.New(sha256.New, []byte(g.front))
	m.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + hex.EncodeToString(m.Sum(nil))
}
func (g *gateway) search(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query().Get("q")
	if len(q) > 4096 {
		sendError(w, bad(400, "INVALID_ARGUMENT"), nil)
		return
	}
	limit := 5
	if text := req.URL.Query().Get("limit"); text != "" {
		var e error
		limit, e = strconv.Atoi(text)
		if e != nil || limit < 1 || limit > 50 {
			sendError(w, bad(400, "INVALID_ARGUMENT"), nil)
			return
		}
	}
	offset := 0
	if text := req.URL.Query().Get("cursor"); text != "" {
		if len(text) > 8192 {
			sendError(w, bad(400, "CURSOR_EXPIRED"), nil)
			return
		}
		body, sig, ok := strings.Cut(text, ".")
		raw, e := base64.RawURLEncoding.DecodeString(body)
		signature, e2 := hex.DecodeString(sig)
		m := hmac.New(sha256.New, []byte(g.front))
		m.Write(raw)
		var c cursor
		if !ok || len(text) > 8192 || e != nil || e2 != nil || !hmac.Equal(m.Sum(nil), signature) || decode(strings.NewReader(string(raw)), &c) != nil || c.Expires <= time.Now().Unix() || c.Query != digest(q) || c.Registry != g.registry || c.Offset < 0 {
			sendError(w, bad(400, "CURSOR_EXPIRED"), nil)
			return
		}
		offset = c.Offset
	}
	matched := []registration{}
	for _, s := range g.cfg.Skills {
		if strings.Contains(strings.ToLower(s.ID+" "+s.Name+" "+s.Description), strings.ToLower(q)) {
			matched = append(matched, s)
		}
	}
	if offset > len(matched) {
		sendError(w, bad(400, "CURSOR_EXPIRED"), nil)
		return
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	items := []map[string]string{}
	for _, s := range matched[offset:end] {
		items = append(items, map[string]string{"id": s.ID, "name": s.Name, "description": s.Description, "revision": s.Revision})
	}
	var next any
	if end < len(matched) {
		next = g.encodeCursor(end, q)
	}
	result := map[string]any{"schema_version": 1, "visibility_id": g.view, "items": items, "next_cursor": next}
	if g.hasSecret(result) {
		sendError(w, bad(502, "PROVIDER_UNAVAILABLE"), nil)
		return
	}
	send(w, 200, result)
}
