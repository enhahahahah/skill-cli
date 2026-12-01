package capability

import (
	"bytes"
	"io"
	"sort"
	"sync"
)

// secretWriter keeps a bounded tail so a credential split across writes is redacted.
// Only values explicitly injected into the child environment are covered.
type secretWriter struct {
	mu      sync.Mutex
	out     io.Writer
	secrets [][]byte
	pending []byte
	max     int
	closed  bool
}

func newSecretWriter(out io.Writer, values []string) *secretWriter {
	w := &secretWriter{out: out}
	seen := map[string]bool{}
	for _, s := range values {
		if s != "" && !seen[s] {
			seen[s] = true
			w.secrets = append(w.secrets, []byte(s))
			if len(s) > w.max {
				w.max = len(s)
			}
		}
	}
	sort.Slice(w.secrets, func(i, j int) bool { return len(w.secrets[i]) > len(w.secrets[j]) })
	return w
}
func (w *secretWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	// Process bounded pieces, independent of caller write size.
	for start := 0; start < len(p); {
		end := start + 4096
		if end > len(p) {
			end = len(p)
		}
		w.pending = append(w.pending, p[start:end]...)
		if err := w.flush(false); err != nil {
			return start, err
		}
		start = end
	}
	return len(p), nil
}
func (w *secretWriter) flush(all bool) error {
	cut := len(w.pending)
	if !all && w.max > 1 {
		cut -= w.max - 1
	}
	if cut <= 0 {
		return nil
	}
	for {
		before := cut
		for _, secret := range w.secrets {
			for start := 0; start < len(w.pending); {
				i := bytes.Index(w.pending[start:], secret)
				if i < 0 {
					break
				}
				i += start
				if i < cut && i+len(secret) > cut {
					cut = i
				}
				start = i + 1
			}
		}
		if cut == before {
			break
		}
	}
	if cut == 0 && !all {
		return nil
	}
	data := append([]byte(nil), w.pending[:cut]...)
	for _, secret := range w.secrets {
		data = bytes.ReplaceAll(data, secret, []byte("[REDACTED]"))
	}
	if _, err := w.out.Write(data); err != nil {
		return err
	}
	w.pending = append(w.pending[:0], w.pending[cut:]...)
	return nil
}
func (w *secretWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.flush(true)
}
