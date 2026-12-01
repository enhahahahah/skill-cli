package capability

import (
	"context"
	"testing"
	"time"
)

func TestLatencyBucketsAndCacheSnapshots(t *testing.T) {
	r := NewWithOptions(Config{}, 4096, nil, RuntimeOptions{CatalogTTL: time.Hour})
	defer r.Close()
	for i := 0; i < 25; i++ {
		_, _ = r.Execute(context.Background(), Request{Action: "call", Target: "missing.tool"})
	}
	m := r.Stats()["call"]
	var sum uint64
	for _, n := range m.LatencyBuckets {
		sum += n
	}
	if sum != 25 || m.MaxMillis < 0 || m.DurationMillis < m.MaxMillis {
		t.Fatal(m)
	}
	r.recordCache("hit")
	r.recordCache("miss")
	r.recordCache("bypassed")
	s := r.CatalogStats()
	if s.Hits != 1 || s.Misses != 1 || s.Bypassed != 1 {
		t.Fatal(s)
	}
	_, _ = r.cached("not-configured", false)
	if r.CatalogStats().Bypassed != 2 {
		t.Fatal(r.CatalogStats())
	}
}
