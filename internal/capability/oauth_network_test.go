package capability

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/oauthclient"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrivateOAuthNetworkAppliesToMCPResourceHTTPAndSSE(t *testing.T) {
	t.Setenv("SKILL_CLI_CACHE_DIR", t.TempDir())
	for _, transport := range []string{"http", "sse"} {
		t.Run(transport, func(t *testing.T) {
			var foreignCalls, tools, connects atomic.Int32
			foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignCalls.Add(1) }))
			defer foreign.Close()
			origin := ""
			ms := mcp.NewServer(&mcp.Implementation{Name: "private-resource", Version: "1"}, nil)
			mcp.AddTool(ms, &mcp.Tool{Name: "probe"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				tools.Add(1)
				return nil, map[string]any{"ok": true}, nil
			})
			var protocol http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return ms }, nil)
			if transport == "sse" {
				protocol = mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return ms }, nil)
			}
			endpoint := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/mcp":
					if r.Header.Get("Authorization") != "Bearer synthetic-private-access" {
						w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/resource"`)
						w.WriteHeader(401)
						return
					}
					protocol.ServeHTTP(w, r)
				case "/resource":
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"resource": origin + "/mcp", "authorization_servers": []string{origin}})
				case "/.well-known/oauth-authorization-server":
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}})
				case "/token":
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"access_token":"synthetic-private-access","token_type":"Bearer","expires_in":3600}`)
				case "/blob":
					if r.Header.Get("Authorization") != "Bearer synthetic-private-access" {
						w.WriteHeader(401)
						return
					}
					io.WriteString(w, strings.Repeat("x", (1<<20)+128))
				case "/redirect":
					http.Redirect(w, r, foreign.URL+"/steal", 302)
				default:
					w.WriteHeader(404)
				}
			}))
			endpoint.StartTLS()
			defer endpoint.Close()
			origin = endpoint.URL
			ca := filepath.Join(t.TempDir(), "enterprise.pem")
			if e := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoint.Certificate().Raw}), 0600); e != nil {
				t.Fatal(e)
			}
			target, _ := url.Parse(origin)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				connects.Add(1)
				if r.Method != "CONNECT" || r.Host != target.Host || r.Header.Get("Authorization") != "" {
					t.Error("resource CONNECT authority/auth changed")
				}
				up, e := net.Dial("tcp", r.Host)
				if e != nil {
					w.WriteHeader(502)
					return
				}
				down, _, e := w.(http.Hijacker).Hijack()
				if e != nil {
					up.Close()
					return
				}
				down.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
				go func() { defer down.Close(); defer up.Close(); io.Copy(up, down) }()
				io.Copy(down, up)
			}))
			defer proxy.Close()
			store := &oauthStore{items: map[string]string{}}
			p := ProviderConfig{Type: "mcp", Transport: transport, URL: origin + "/mcp", OAuth: &oauthclient.Config{ClientID: "registered", RedirectURL: "http://127.0.0.1:7332/oauth/callback", Network: &oauthclient.NetworkPolicy{AllowedOrigins: []string{origin, foreign.URL}, AllowedCIDRs: []string{"127.0.0.1/32"}, CAFile: ca, Proxy: proxy.URL}}}
			manager, e := OAuthManager("protected", p, store)
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			e = manager.Login(ctx, p.OAuth.RedirectURL, func(_ context.Context, raw string) (*oauthclient.AuthorizationResult, error) {
				u, _ := url.Parse(raw)
				return &oauthclient.AuthorizationResult{Code: "code", State: u.Query().Get("state")}, nil
			})
			if e != nil {
				t.Fatal(e)
			}
			r := NewWithCredentials(Config{Providers: map[string]ProviderConfig{"protected": p}}, 4<<20, credentials.New(nil, store))
			defer r.Close()
			if _, e = r.Execute(ctx, Request{Action: "list", Target: "protected"}); e != nil {
				t.Fatal("private MCP list failed after OAuth login", e)
			}
			if _, e = r.Execute(ctx, Request{Action: "call", Target: "protected.probe"}); e != nil || tools.Load() != 1 {
				t.Fatal("private MCP call failed", e, tools.Load())
			}
			// Actual resource client shares network policy but not metadata's 1MiB cap.
			p.oauthManager = manager
			h, e := httpClient(p, 4<<20)
			if e != nil {
				t.Fatal(e)
			}
			defer h.CloseIdleConnections()
			response, e := h.Get(origin + "/blob")
			if e != nil {
				t.Fatal(e)
			}
			body, e := io.ReadAll(response.Body)
			response.Body.Close()
			if e != nil || len(body) != (1<<20)+128 {
				t.Fatal("resource incorrectly inherited metadata cap", len(body), e)
			}
			if _, e = h.Get(origin + "/redirect"); e == nil {
				t.Fatal("resource redirect followed")
			}
			if _, e = h.Get(foreign.URL + "/steal"); e == nil {
				t.Fatal("resource transport accepted a different policy-allowed issuer origin")
			}
			if foreignCalls.Load() != 0 || connects.Load() == 0 {
				t.Fatal("resource policy bypass", foreignCalls.Load(), connects.Load())
			}
		})
	}
}
