package capability

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDryRunDoesNotInvokeMCPOrHTTP(t *testing.T) {
	var calls atomic.Int32
	server := fixtureMCP(&calls)
	mcpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer mcpServer.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = w.Write([]byte(`{}`)) }))
	defer api.Close()
	runtime := New(Config{Providers: map[string]ProviderConfig{"mcp": {Type: "mcp", Transport: "http", URL: mcpServer.URL}, "api": {Type: "openapi", Spec: writeSpec(t, api.URL), URL: api.URL}}}, 1<<20)
	defer runtime.Close()
	for _, row := range []struct {
		id    string
		args  map[string]any
		valid bool
	}{
		{"mcp.echo", map[string]any{"message": "hello"}, true}, {"mcp.echo", map[string]any{"message": 42}, false}, {"mcp.echo", map[string]any{}, false},
		{"api.getPet", map[string]any{"id": "42", "verbose": true}, true}, {"api.getPet", map[string]any{"id": "42", "verbose": "true"}, false}, {"api.getPet", map[string]any{"verbose": true}, false},
		{"api.getPet", map[string]any{"id": ".."}, false},
		{"api.createPet", map[string]any{"body": map[string]any{"name": "pet"}}, true}, {"api.createPet", map[string]any{"body": map[string]any{}}, false},
	} {
		result, err := runtime.Execute(context.Background(), Request{Action: "validate", Target: row.id, Args: row.args})
		if (err == nil) != row.valid {
			t.Fatalf("validation for %s: %v", row.id, err)
		}
		if row.valid && result.(map[string]any)["invoked"] != false {
			t.Fatal(result)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("dry run sent a tool/API operation")
	}
	if _, err := runtime.Execute(context.Background(), Request{Action: "call", Target: "mcp.echo", Args: map[string]any{"message": "hello"}}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("actual invocation was not exactly once")
	}
}
func TestDryRunRejectsExternalSchemaReferencesWithoutFetching(t *testing.T) {
	var reached atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer remote.Close()
	server := mcp.NewServer(&mcp.Implementation{Name: "external-schema", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "remote", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"$ref": remote.URL + "/schema"}}}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t.Error("invoked external-schema tool")
		return nil, nil
	})
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer endpoint.Close()
	runtime := New(Config{Providers: map[string]ProviderConfig{"mcp": {Type: "mcp", Transport: "http", URL: endpoint.URL}}}, 1<<20)
	defer runtime.Close()
	_, err := runtime.Execute(context.Background(), Request{Action: "validate", Target: "mcp.remote", Args: map[string]any{"value": json.Number("9007199254740993")}})
	if err == nil {
		t.Fatal("external reference accepted")
	}
	if code, _ := ErrorDetails(err); code != "SCHEMA_UNSUPPORTED" {
		t.Fatal(code)
	}
	if reached.Load() != 0 {
		t.Fatal("schema URL fetched")
	}
}

func TestMCPDryRunPreservesJSONNumbers(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "numbers", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "number", InputSchema: map[string]any{"type": "object", "required": []string{"id"}, "properties": map[string]any{"id": map[string]any{"type": "integer"}}}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t.Error("dry run invoked numeric tool")
		return nil, nil
	})
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer endpoint.Close()
	runtime := New(Config{Providers: map[string]ProviderConfig{"mcp": {Type: "mcp", Transport: "http", URL: endpoint.URL}}}, 1<<20)
	defer runtime.Close()
	for _, value := range []any{json.Number("2"), json.Number("9007199254740993"), json.Number("2.5"), "2"} {
		_, err := runtime.Execute(context.Background(), Request{Action: "validate", Target: "mcp.number", Args: map[string]any{"id": value}})
		want := value == json.Number("2") || value == json.Number("9007199254740993")
		if (err == nil) != want {
			t.Fatalf("numeric type validation failed: %T %v", value, err)
		}
	}
}
