//go:build linux || darwin

package cli

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"
)

// Ctrl+C must be reported as a cancelled request. Go 1.26 cancels
// signal.NotifyContext with a signal-specific cause, which would turn an
// interrupt into INVALID_ARGUMENT and similar request errors instead.
func TestInterruptIsReportedAsContextCancellation(t *testing.T) {
	ctx, cancel := interruptContext()
	defer cancel()
	if e := syscall.Kill(syscall.Getpid(), syscall.SIGINT); e != nil {
		t.Fatal(e)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt was not observed")
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		t.Fatal("interrupt is not reported as a cancellation", cause)
	}
}
