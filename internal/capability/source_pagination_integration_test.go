package capability

import (
	"net/http"
	"testing"

	"github.com/wolvever/skill-cli/internal/oauthclient"
)

func TestSourcePaginationTransportPoliciesRemainSeparate(t *testing.T) {
	normal, err := httpClient(ProviderConfig{URL: "https://api.example.com"}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer normal.CloseIdleConnections()
	raw := normal.Transport.(*authTransport).next.(*http.Transport)
	if raw.DisableKeepAlives {
		t.Fatal("normal discovery/resource requests must retain connection reuse")
	}
	if _, err := httpClientWithPolicy(ProviderConfig{URL: "https://mcp.example.com/mcp", OAuth: &oauthclient.Config{}}, 4096, true); err == nil {
		t.Fatal("OAuth resource transport must not silently replace pagination no-replay policy")
	}
}
