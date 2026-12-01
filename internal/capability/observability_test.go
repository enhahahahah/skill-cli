package capability

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
)

func TestSecretWriterEveryBoundary(t *testing.T) {
	const secret = "long-test-secret-123"
	for split := 0; split <= len(secret); split++ {
		var out bytes.Buffer
		w := newSecretWriter(&out, []string{secret})
		_, _ = w.Write([]byte("before:" + secret[:split]))
		_, _ = w.Write([]byte(secret[split:] + ":after"))
		_ = w.Close()
		if got := out.String(); got != "before:[REDACTED]:after" {
			t.Fatalf("split %d: %q", split, got)
		}
	}
	var out bytes.Buffer
	w := newSecretWriter(&out, []string{secret, "test-secret"})
	_, _ = w.Write([]byte(strings.Repeat(secret, 1000)))
	_ = w.Close()
	if strings.Contains(out.String(), "secret") {
		t.Fatal("leak")
	}
	if _, err := w.Write([]byte("late")); err == nil {
		t.Fatal("write after close")
	}
}
func TestMetricsConcurrentBounded(t *testing.T) {
	r := New(Config{}, 1024)
	defer r.Close()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.Execute(context.Background(), Request{Action: "call", Target: "nope"})
		}()
	}
	wg.Wait()
	v := r.Stats()["call"]
	if v.Count != 100 || v.Errors != 100 || v.Inflight != 0 || v.DurationMillis <= 0 {
		t.Fatalf("%+v", v)
	}
	for i := 0; i < 100; i++ {
		_, _ = r.Execute(context.Background(), Request{Action: strings.Repeat("secret", i)})
	}
	if len(r.Stats()) != 2 {
		t.Fatal("unbounded labels")
	}
	snapshot := r.Stats()
	delete(snapshot, "call")
	if r.Stats()["call"].Count != 100 {
		t.Fatal("mutable snapshot")
	}
}
