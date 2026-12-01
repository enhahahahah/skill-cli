package hostutil

import (
	"context"
	"strings"
	"testing"
)

func TestInboundRequestIDIsBoundedValidatedAndReplaced(t *testing.T) {
	valid := strings.Repeat("a", 32)
	if got := RequestID(WithInboundRequestID(context.Background(), valid)); got != valid {
		t.Fatal(got)
	}
	for _, invalid := range []string{"", strings.Repeat("z", 32), strings.Repeat("a", 33), "secret-token\r\nX-Leak: true"} {
		got := RequestID(WithInboundRequestID(context.Background(), invalid))
		if !validRequestID(got) || got == invalid || strings.Contains(got, "secret") {
			t.Fatal("unvalidated inbound value reflected", got)
		}
	}
	if RequestID(WithRequestID(context.Background(), "arbitrary-value")) != "" {
		t.Fatal("invalid context ID returned")
	}
}
