package hostutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
)

type requestIDKey struct{}

// Request IDs are locally generated or validated fixed-size hex identifiers;
// arbitrary inbound strings are never reflected.
func NewRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}
func RequestID(ctx context.Context) string {
	if id, _ := ctx.Value(requestIDKey{}).(string); validRequestID(id) {
		return id
	}
	return ""
}
func WithInboundRequestID(ctx context.Context, header string) context.Context {
	if !validRequestID(header) {
		header = NewRequestID()
	}
	return WithRequestID(ctx, header)
}
func SetRequestID(req *http.Request) {
	if id, _ := req.Context().Value(requestIDKey{}).(string); validRequestID(id) && req.Header.Get("X-Skill-CLI-Request-ID") == "" {
		req.Header.Set("X-Skill-CLI-Request-ID", id)
	}
}
func validRequestID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
