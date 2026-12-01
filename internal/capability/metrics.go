package capability

import (
	"sync"
	"time"
)

type ActionMetrics struct {
	Count          uint64  `json:"count"`
	Errors         uint64  `json:"errors"`
	Inflight       uint64  `json:"inflight"`
	DurationMillis float64 `json:"duration_ms"`
}
type runtimeMetrics struct {
	mu      sync.Mutex
	actions map[string]ActionMetrics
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
		v.DurationMillis += float64(time.Since(start)) / float64(time.Millisecond)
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
