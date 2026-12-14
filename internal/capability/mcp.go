package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"net/http"
	"os"
	"os/exec"
)

type mcpProvider struct {
	session    *mcp.ClientSession
	stderr     *secretWriter
	httpClient *http.Client
}

// The SDK's HTTP transport otherwise turns these into generic connection
// errors. Preserve actionable status codes for agents without returning bodies.
// Explicit login and pre-request refresh never replay a rejected operation.
type mcpStatusTransport struct{ next http.RoundTripper }

func (t *mcpStatusTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	code, hint := "", ""
	switch resp.StatusCode {
	case 401:
		code, hint = "AUTH_FAILED", "For OAuth providers, run auth status --oauth or auth login PROVIDER on the trusted host. Otherwise check named credentials with auth status --check. The request was not automatically replayed."
	case 403:
		code, hint = "PERMISSION_DENIED", "Check the provider token scope and upstream access policy."
	case 429:
		code, hint = "RATE_LIMITED", "Respect the provider rate limit; the call has not been automatically replayed."
	}
	if code != "" {
		_ = resp.Body.Close()
		return nil, NewFault(code, http.StatusText(resp.StatusCode), hint, nil)
	}
	return boundMCPResourceResponse(req, resp)
}

// Validation may initialize the server and read metadata, but never calls a
// tool. Remote schema loaders are deliberately disabled.
func (p *mcpProvider) Validate(ctx context.Context, op string, args map[string]any) error {
	caps, err := p.Discover(ctx)
	if err != nil {
		return err
	}
	for _, cap := range caps {
		if cap.ID == op {
			return validateMCPSchema(cap.InputSchema, args)
		}
	}
	return NewFault("NOT_FOUND", "unknown operation", "List the provider and use an exact tool ID.", ErrOperationNotFound)
}
func validateMCPSchema(inputSchema any, args map[string]any) error {
	raw, err := json.Marshal(inputSchema)
	if err != nil || len(raw) > 1<<20 {
		return NewFault("SCHEMA_UNSUPPORTED", "input schema could not be validated locally", "Inspect describe and the provider schema; no tool call was sent.", nil)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return NewFault("SCHEMA_UNSUPPORTED", "input schema could not be parsed locally", "Inspect describe; no tool call was sent.", nil)
	}
	schema, _ := doc.(map[string]any)
	version, _ := schema["$schema"].(string)
	switch version {
	case "", "http://json-schema.org/draft-07/schema#", "https://json-schema.org/draft-07/schema#", "https://json-schema.org/draft/2020-12/schema":
	default:
		return NewFault("SCHEMA_UNSUPPORTED", "input schema version is not supported locally", "Local validation supports draft-07 and 2020-12; no tool call was sent.", nil)
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	const schemaURL = "https://skill-cli.invalid/input-schema.json"
	if err := compiler.AddResource(schemaURL, doc); err != nil {
		return NewFault("SCHEMA_UNSUPPORTED", "invalid input schema resource", "Inspect describe; no tool call was sent.", nil)
	}
	resolved, err := compiler.Compile(schemaURL)
	if err != nil {
		return NewFault("SCHEMA_UNSUPPORTED", "input schema uses an invalid or unsupported reference", "Remote schema fetching is disabled; inspect describe. No tool call was sent.", nil)
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := resolved.Validate(args); err != nil {
		return NewFault("INVALID_ARGUMENT", err.Error(), "Correct arguments against describe; no tool call was sent.", nil)
	}
	return nil
}

func newMCP(ctx context.Context, c ProviderConfig, maxBytes int64) (Provider, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "skill-cli", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}, ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
		if c.onToolsChanged != nil {
			c.onToolsChanged()
		}
	}})
	var transport mcp.Transport
	var networkClient *http.Client
	var stderr *secretWriter
	if c.Transport == "stdio" {
		// No shell interpolation. Session owns the subprocess beyond this request.
		cmd := exec.Command(c.Command[0], c.Command[1:]...)
		var injected []string
		cmd.Env = os.Environ()
		for name, template := range c.Env {
			v, err := expandBinding(ctx, c, template, false)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(cmd.Env, name+"="+v)
			injected = append(injected, v)
		}
		for name, ref := range c.EnvCredentials {
			value, err := resolveCredential(ctx, c, ref)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(cmd.Env, name+"="+value)
			injected = append(injected, value)
		}
		stderr = newSecretWriter(os.Stderr, injected)
		cmd.Stderr = stderr
		transport = &mcp.CommandTransport{Command: cmd}
	} else {
		h, err := httpClient(c, maxBytes)
		if err != nil {
			return nil, err
		}
		networkClient = h
		h.Transport = &mcpStatusTransport{next: h.Transport}
		if err = validateURL(c.URL); err != nil {
			return nil, err
		}
		if c.Transport == "sse" {
			transport = &mcp.SSEClientTransport{Endpoint: c.URL, HTTPClient: h, MaxEventSize: int(maxBytes)}
		} else {
			transport = &mcp.StreamableClientTransport{Endpoint: c.URL, HTTPClient: h, MaxRetries: -1, MaxEventSize: int(maxBytes)}
		}
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil && stderr != nil {
		_ = stderr.Close()
	}
	if err != nil {
		if networkClient != nil {
			networkClient.CloseIdleConnections()
		}
		var fault *Fault
		if errors.As(err, &fault) {
			return nil, err
		}
		return nil, NewFault("PROVIDER_UNAVAILABLE", err.Error(), "Check the configured server command or endpoint. Do not replay an uncertain mutation.", err)
	}
	return &mcpProvider{session: session, stderr: stderr, httpClient: networkClient}, nil
}
func (p *mcpProvider) Discover(ctx context.Context) ([]Capability, error) {
	out := []Capability{}
	for t, err := range p.session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		out = append(out, Capability{ID: t.Name, Description: t.Description, Protocol: "mcp", InputSchema: t.InputSchema, OutputSchema: t.OutputSchema, Annotations: t.Annotations})
	}
	return out, nil
}
func (p *mcpProvider) Invoke(ctx context.Context, op string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	result, err := p.session.CallTool(ctx, &mcp.CallToolParams{Name: op, Arguments: args})
	if err != nil {
		return nil, err
	}
	if result.IsError {
		return result, NewFault("TOOL_ERROR", "MCP tool reported an execution error; inspect data.structuredContent or data.content", "Inspect the provider error details and correct the request; do not blindly replay a mutation.", nil)
	}
	return result, nil
}
func (p *mcpProvider) Close() error {
	err := p.session.Close()
	if p.httpClient != nil {
		p.httpClient.CloseIdleConnections()
	}
	if p.stderr != nil {
		_ = p.stderr.Close()
	}
	return err
}

func (t *mcpStatusTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
