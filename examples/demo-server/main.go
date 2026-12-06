// A local, credential-free server for trying MCP and HTTP invocation.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	listen := flag.String("listen", "", "Serve MCP + REST over HTTP instead of stdio (e.g. 127.0.0.1:8080)")
	flag.Parse()
	server := mcp.NewServer(&mcp.Implementation{Name: "skill-cli-demo", Version: "1"}, nil)
	registerSlowAdd(server)
	type echoArgs struct {
		Message string         `json:"message"`
		Payload map[string]any `json:"payload,omitempty"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Echo a message and optional nested JSON"}, func(ctx context.Context, r *mcp.CallToolRequest, in echoArgs) (*mcp.CallToolResult, any, error) {
		return nil, in, nil
	})
	type addArgs struct {
		A float64 `json:"a"`
		B float64 `json:"b"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "add", Description: "Add two numbers"}, func(ctx context.Context, r *mcp.CallToolRequest, in addArgs) (*mcp.CallToolResult, any, error) {
		return nil, map[string]any{"sum": in.A + in.B}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "fail", Description: "Return a tool execution error"}, func(ctx context.Context, r *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "deliberate demo error"}}}, nil, nil
	})
	// The schema requires a string; the handler demonstrates an actionable
	// application-format error that an agent can use to correct its next call.
	type numberStringArgs struct {
		Value string `json:"value"`
	}
	digits := regexp.MustCompile(`^[0-9]{1,128}$`)
	mcp.AddTool(server, &mcp.Tool{Name: "number_string", Description: "Accept an integer encoded as a string of 1-128 ASCII digits. No commas, signs, spaces or decimals. This local demo has no side effects."}, func(_ context.Context, _ *mcp.CallToolRequest, in numberStringArgs) (*mcp.CallToolResult, any, error) {
		if !digits.MatchString(in.Value) {
			detail := map[string]any{"error": map[string]any{
				"code": "INVALID_NUMBER_STRING", "field": "value",
				"message":  "value must be a JSON string containing 1-128 ASCII digits (0-9), without commas, signs, spaces or decimals.",
				"expected": "^[0-9]{1,128}$", "example": map[string]any{"value": "1234"},
				"hint":        "For the number 1,234, send {\"value\":\"1234\"}; keep the intended numeric value. No operation was performed.",
				"sideEffects": false,
			}}
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "value must be a string of 1-128 ASCII digits (0-9). No operation was performed; see structuredContent.error for the correction."}}, StructuredContent: detail}, nil, nil
		}
		return nil, map[string]any{"value": in.Value, "accepted": true}, nil
	})
	// Preserve the issue-search contract from the original Skillhub fixtures.
	searchIssues := func(query string, limit int) map[string]any {
		return map[string]any{"query": query, "limit": limit, "issues": []map[string]any{{"id": 42, "title": "Fix login"}}}
	}
	type issueArgs struct {
		Query string `json:"query"`
		Limit *int   `json:"limit,omitempty"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "search_issues", Description: "Search demo issues by query"}, func(_ context.Context, _ *mcp.CallToolRequest, in issueArgs) (*mcp.CallToolResult, any, error) {
		limit := 3
		if in.Limit != nil {
			limit = *in.Limit
		}
		return nil, searchIssues(in.Query, limit), nil
	})
	if *listen == "" {
		if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			log.Fatal(err)
		}
		return
	}
	mux := http.NewServeMux()
	registerFileTransferDemo(mux)
	registerOpenAPIUploadDemo(mux)
	registerSSEDemo(mux)
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	mux.Handle("/sse", mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return server }, nil))
	mux.HandleFunc("GET /pets/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": r.PathValue("id"), "name": "Mochi", "verbose": r.URL.Query().Get("verbose")})
	})
	mux.HandleFunc("GET /issues", func(w http.ResponseWriter, r *http.Request) {
		limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil {
			limit = 3
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(searchIssues(r.URL.Query().Get("query"), limit))
	})
	// Deterministic read-only pagination fixtures used by the manual.
	paged := func(link bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			start := 0
			if link {
				if text := r.URL.Query().Get("page"); text != "" {
					page, e := strconv.Atoi(text)
					if e != nil || page < 1 || page > 3 {
						http.Error(w, "invalid page", 400)
						return
					}
					start = (page - 1) * 2
				}
			} else if text := r.URL.Query().Get("cursor"); text != "" {
				position, e := strconv.Atoi(text)
				if e != nil || position < 0 || position > 4 || position%2 != 0 {
					http.Error(w, "invalid cursor", 400)
					return
				}
				start = position
			}
			names := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
			end := start + 2
			if end > len(names) {
				end = len(names)
			}
			items := []map[string]any{}
			for i := start; i < end; i++ {
				items = append(items, map[string]any{"id": i + 1, "name": names[i]})
			}
			if link {
				if end < len(names) {
					w.Header().Set("Link", fmt.Sprintf("</linked-records?page=%d>; rel=\"next\"", end/2+1))
				}
				_ = json.NewEncoder(w).Encode(items)
				return
			}
			var next any
			if end < len(names) {
				next = strconv.Itoa(end)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "next_cursor": next})
		}
	}
	mux.HandleFunc("GET /paged-records", paged(false))
	mux.HandleFunc("GET /linked-records", paged(true))
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		var body any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&body); err != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"body": body, "query": r.URL.Query(), "mode": r.Header.Get("X-Mode")})
	})
	fmt.Println("demo MCP and REST listening on", *listen)
	log.Fatal(http.ListenAndServe(*listen, mux))
}
