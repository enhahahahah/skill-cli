package hostutil

import (
	"context"
	"net/http"
	"testing"
)

func TestRequestID(t *testing.T) {
	id := NewRequestID()
	if !validRequestID(id) {
		t.Fatal(id)
	}
	r, _ := http.NewRequestWithContext(WithRequestID(context.Background(), id), "GET", "https://example.com", nil)
	SetRequestID(r)
	if r.Header.Get("X-Skill-CLI-Request-ID") != id {
		t.Fatal("missing")
	}
	r.Header.Set("X-Skill-CLI-Request-ID", "configured")
	SetRequestID(r)
	if r.Header.Get("X-Skill-CLI-Request-ID") != "configured" {
		t.Fatal("overwritten")
	}
}
