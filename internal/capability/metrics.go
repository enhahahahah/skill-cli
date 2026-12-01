package capability

import (
	"sync"
	"time"
)

type ActionMetrics struct {
	MaxMillis      float64   `json:"max_ms"`
	LatencyBuckets [8]uint64 `json:"latency_buckets"`
	Count          uint64    `json:"count"`
	Errors         uint64    `json:"errors"`
	Inflight       uint64    `json:"inflight"`
	DurationMillis float64   `json:"duration_ms"`
}
type runtimeMetrics struct {
	mu      sync.Mutex
	actions map[string]ActionMetrics
	cache   CacheMetrics
}

func metricAction(action string) string {
	switch action {
	case "list", "search", "describe", "call", "request", "plan", "validate", "stats":
		return action
	}
	return "other"
}
func (m *runtimeMetrics) begin(action string) func(error) {
	action = metricAction(action)
	start := time.Now()
	m.mu.Lock()
	if m.actions == nil {
		m.actions = map[string]ActionMetrics{}
	}
	v := m.actions[action]
	v.Count++
	v.Inflight++
	m.actions[action] = v
	m.mu.Unlock()
	return func(err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		v := m.actions[action]
		v.Inflight--
		if err != nil {
			v.Errors++
		}
		elapsed := float64(time.Since(start)) / float64(time.Millisecond)
		v.DurationMillis += elapsed
		if elapsed > v.MaxMillis {
			v.MaxMillis = elapsed
		}
		bounds := [7]float64{1, 5, 20, 100, 500, 2000, 10000}
		bucket := 7
		for i, bound := range bounds {
			if elapsed <= bound {
				bucket = i
				break
			}
		}
		v.LatencyBuckets[bucket]++
		m.actions[action] = v
	}
}

// Stats is a bounded, process-local snapshot. It contains no provider, query or argument labels.
func (r *Runtime) Stats() map[string]ActionMetrics {
	r.metrics.mu.Lock()
	defer r.metrics.mu.Unlock()
	out := map[string]ActionMetrics{}
	for k, v := range r.metrics.actions {
		out[k] = v
	}
	return out
}

// CacheMetrics contains no provider names or credential identifiers.
type CacheMetrics struct {
	Hits     uint64 `json:"hits"`
	Misses   uint64 `json:"misses"`
	Bypassed uint64 `json:"bypassed"`
	Entries  int    `json:"entries"`
	Bytes    int64  `json:"serialized_bytes"`
}

func (r *Runtime) recordCache(kind string) {
	r.metrics.mu.Lock()
	defer r.metrics.mu.Unlock()
	switch kind {
	case "hit":
		r.metrics.cache.Hits++
	case "miss":
		r.metrics.cache.Misses++
	default:
		r.metrics.cache.Bypassed++
	}
}
func (r *Runtime) CatalogStats() CacheMetrics {
	r.metrics.mu.Lock()
	v := r.metrics.cache
	r.metrics.mu.Unlock()
	r.mu.Lock()
	v.Entries = len(r.catalogs)
	v.Bytes = r.cacheBytes
	r.mu.Unlock()
	return v
}
