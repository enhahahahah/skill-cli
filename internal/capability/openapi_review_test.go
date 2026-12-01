package capability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAPIReviewCredentialHeadersAndQueryCollisions(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer s.Close()
	for _, name := range []string{"Authorization", "Cookie", "Proxy-Authorization", "Host"} {
		p := extendedOpenAPI(t, "3.1.0", s.URL, `{"/items":{"get":{"operationId":"get","parameters":[{"in":"header","name":"`+name+`","schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}`)
		if _, err := p.Invoke(context.Background(), "get", map[string]any{name: "forbidden"}); err == nil {
			t.Fatalf("allowed %s", name)
		}
	}
	p := extendedOpenAPI(t, "3.1.0", s.URL, `{"/items":{"get":{"operationId":"get","parameters":[{"in":"query","name":"id","schema":{"type":"string"}},{"in":"query","name":"filter","schema":{"type":"object","additionalProperties":{"type":"string"}}}],"responses":{"200":{"description":"ok"}}}}}`)
	if _, err := p.Invoke(context.Background(), "get", map[string]any{"id": "one", "filter": map[string]any{"id": "two"}}); err == nil {
		t.Fatal("ambiguous query")
	}
	if calls != 0 {
		t.Fatal("invalid requests sent", calls)
	}
}
