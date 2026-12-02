// A minimal, single-identity implementation of the remote skill gateway API.
package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

type operation struct {
	ID          string          `json:"id"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	schema      *jsonschema.Schema
	run         func(map[string]any) any
}

type skill struct {
	SchemaVersion int         `json:"schema_version"`
	VisibilityID  string      `json:"visibility_id"`
	ID            string      `json:"id"`
	Revision      string      `json:"revision"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Operations    []operation `json:"operations"`
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8788", "Loopback listen address")
	flag.Parse()
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("listen must use a literal loopback IP")
	}
	handler, err := newHandler(os.Getenv("SKILL_GATEWAY_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: *listen, Handler: handler, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	log.Printf("plugin gateway: http://%s/api/v1/skills", *listen)
	log.Fatal(server.ListenAndServe())
}

func newHandler(token string) (http.Handler, error) {
	if len(token) < 24 || strings.ContainsAny(token, "\r\n\t ") {
		return nil, errors.New("set SKILL_GATEWAY_TOKEN to a single-line token of at least 24 bytes")
	}
	demo := skill{SchemaVersion: 1, VisibilityID: "demo-user-v1", ID: "demo", Revision: "1", Name: "Demo", Description: "Add numbers and echo text", Operations: []operation{
		{ID: "add", Description: "Add two integers", InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer","minimum":-1000000000,"maximum":1000000000},"b":{"type":"integer","minimum":-1000000000,"maximum":1000000000}},"required":["a","b"],"additionalProperties":false}`), run: func(args map[string]any) any {
			a, _ := args["a"].(json.Number).Float64()
			b, _ := args["b"].(json.Number).Float64()
			return map[string]int64{"sum": int64(a) + int64(b)}
		}},
		{ID: "echo", Description: "Return the supplied text", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","maxLength":4096}},"required":["text"],"additionalProperties":false}`), run: func(args map[string]any) any { return map[string]any{"text": args["text"]} }},
	}}
	for i := range demo.Operations {
		op := &demo.Operations[i]
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(op.InputSchema))
		if err != nil {
			return nil, err
		}
		compiler := jsonschema.NewCompiler()
		const resource = "https://example.invalid/input.json"
		if err = compiler.AddResource(resource, doc); err != nil {
			return nil, err
		}
		op.schema, err = compiler.Compile(resource)
		if err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(demo)
	if err != nil {
		return nil, err
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(raw))
	invocationID := regexp.MustCompile(`^inv_[a-f0-9]{32}$`)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "private, no-cache")
			if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				fail(w, 401, "AUTH_REQUIRED", "A valid gateway bearer token is required")
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) { fail(w, 404, "NOT_FOUND", "Unknown endpoint") })
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		fail(w, 405, "INVALID_ARGUMENT", "Unsupported HTTP method")
	})
	r.Get("/api/v1/skills", func(w http.ResponseWriter, req *http.Request) {
		if text := req.URL.Query().Get("limit"); text != "" {
			limit, err := strconv.Atoi(text)
			if err != nil || limit < 1 || limit > 50 {
				fail(w, 400, "INVALID_ARGUMENT", "limit must be between 1 and 50")
				return
			}
		}
		if req.URL.Query().Get("cursor") != "" {
			fail(w, 400, "CURSOR_EXPIRED", "Restart this single-skill catalog without a cursor")
			return
		}
		items := []map[string]string{}
		q := strings.ToLower(strings.TrimSpace(req.URL.Query().Get("q")))
		if strings.Contains(strings.ToLower(demo.ID+" "+demo.Description+" add echo"), q) {
			items = append(items, map[string]string{"id": demo.ID, "name": demo.Name, "description": demo.Description, "revision": demo.Revision})
		}
		writeJSON(w, 200, map[string]any{"schema_version": 1, "visibility_id": demo.VisibilityID, "items": items, "next_cursor": nil})
	})
	r.Get("/api/v1/skills/{skill_id}", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "skill_id") != demo.ID {
			fail(w, 404, "SKILL_NOT_AVAILABLE", "Skill is unavailable")
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Skill-Visibility-ID", demo.VisibilityID)
		if req.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		writeJSON(w, 200, demo)
	})
	r.Post("/api/v1/skills/{skill_id}/invoke", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if chi.URLParam(req, "skill_id") != demo.ID {
			fail(w, 404, "SKILL_NOT_AVAILABLE", "Skill is unavailable")
			return
		}
		if !invocationID.MatchString(req.Header.Get("X-Skill-Invocation-ID")) {
			fail(w, 400, "INVALID_ARGUMENT", "X-Skill-Invocation-ID must be inv_ followed by 32 lowercase hex digits")
			return
		}
		var input struct {
			Operation string          `json:"operation"`
			Revision  string          `json:"revision"`
			Arguments json.RawMessage `json:"arguments"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			fail(w, 400, "INVALID_ARGUMENT", "Send one JSON object with operation, revision and arguments")
			return
		}
		if input.Operation == "" || input.Revision == "" || len(input.Arguments) == 0 {
			fail(w, 400, "INVALID_ARGUMENT", "operation, revision and arguments are required")
			return
		}
		if input.Revision != demo.Revision {
			fail(w, 409, "REVISION_CHANGED", "Reload the skill; no operation was executed")
			return
		}
		for _, op := range demo.Operations {
			if op.ID != input.Operation {
				continue
			}
			args, err := jsonschema.UnmarshalJSON(bytes.NewReader(input.Arguments))
			if err != nil || op.schema.Validate(args) != nil {
				fail(w, 422, "INVALID_ARGUMENT", "Arguments must match the operation inputSchema")
				return
			}
			// Replace this function with the provider's MCP or HTTP adapter.
			result := op.run(args.(map[string]any))
			// No deduplication acknowledgement: this example executes each POST.
			writeJSON(w, 200, map[string]any{"ok": true, "data": map[string]any{"revision": demo.Revision, "result": result}})
			return
		}
		fail(w, 404, "NOT_FOUND", "Operation is unavailable")
	})
	return r, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "code": code, "error": message})
}
