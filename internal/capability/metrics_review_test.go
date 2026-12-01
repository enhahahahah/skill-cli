package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReviewMetricsBoundLabelsAndCountCompletedRequestsOnce(t *testing.T) {
	runtime := New(Config{}, 4096)
	defer runtime.Close()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = runtime.Execute(context.Background(), Request{Action: fmt.Sprintf("PRIVATE_ACTION_%d", i)})
		}(i)
	}
	wg.Wait()
	stats := runtime.Stats()
	if len(stats) != 1 {
		t.Fatal("unbounded action labels", stats)
	}
	m := stats["other"]
	var total uint64
	for _, bucket := range m.LatencyBuckets {
		total += bucket
	}
	if m.Count != 100 || m.Errors != 100 || m.Inflight != 0 || total != 100 || m.MaxMillis < 0 || m.DurationMillis < m.MaxMillis {
		t.Fatal(m)
	}
	raw, _ := json.Marshal(stats)
	if strings.Contains(string(raw), "PRIVATE_ACTION") {
		t.Fatal("caller action entered metric labels")
	}
}
func TestReviewCatalogStatsDoNotExposeProviderNamesOrRetainRemovedBytes(t *testing.T) {
	name := "PRIVATE_PROVIDER_LABEL"
	runtime := NewWithOptions(Config{Providers: map[string]ProviderConfig{name: {Type: "mcp", Transport: "http", URL: "https://example.com/mcp"}}}, 4096, nil, RuntimeOptions{CatalogTTL: time.Minute})
	defer runtime.Close()
	runtime.providers[name] = &discoveryProbe{}
	if _, err := runtime.catalog(context.Background(), name, false); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.catalog(context.Background(), name, false); err != nil {
		t.Fatal(err)
	}
	snapshot := runtime.CatalogStats()
	if snapshot.Entries != 1 || snapshot.Bytes < 1 || snapshot.Hits < 1 || snapshot.Misses < 1 {
		t.Fatal(snapshot)
	}
	raw, _ := json.Marshal(snapshot)
	if strings.Contains(string(raw), name) {
		t.Fatal("provider entered cache metric labels")
	}
	runtime.invalidateCatalog(name)
	snapshot = runtime.CatalogStats()
	if snapshot.Entries != 0 || snapshot.Bytes != 0 {
		t.Fatal("removed cache bytes still reported", snapshot)
	}
}
