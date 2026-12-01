package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestTraceReviewRejectsArbitraryFaultCode(t *testing.T) {
	for _, code := range []string{"provider returned secret-credential-value", strings.Repeat("X", 65536)} {
		var out bytes.Buffer
		writeTrace(&out, strings.Repeat("a", 32), "call", time.Millisecond, capability.NewFault(code, "safe message", "safe hint", nil))
		if strings.Contains(out.String(), code) || out.Len() > 1024 {
			t.Fatalf("trace reflects arbitrary or unbounded fault code (%d bytes)", out.Len())
		}
	}
}
