package capability

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSSEDecoderIncrementalFraming(t *testing.T) {
	p := newSSEDecoder(1024)
	var events []SSEEvent
	chunks := []string{
		"\xef", "\xbb\xbf: comment\r", "\nid: 42\r\nevent: progress\rdata: first\r",
		"\ndata:  second\r\r", "\nretry: 5000\nid: ignored\x00\n\ndata:\n\n",
		"id:\nevent:\ndata\n\nevent: not-finished\ndata: trailing\n",
	}
	for _, chunk := range chunks {
		n, err := p.consume([]byte(chunk), func(event SSEEvent) error {
			events = append(events, event)
			return nil
		})
		if n != len(chunk) || err != nil {
			t.Fatalf("consumed %d/%d bytes, error %v", n, len(chunk), err)
		}
	}
	want := []SSEEvent{
		{ID: "42", Event: "progress", Data: "first\n second"},
		{ID: "42", Event: "message", Data: ""},
		{ID: "", Event: "message", Data: ""},
	}
	if !reflect.DeepEqual(events, want) || p.retryMS == nil || *p.retryMS != 5000 {
		t.Fatalf("events = %#v, retry = %v", events, p.retryMS)
	}
}

func TestHTTPStreamPreservesDeliveredEventsBeforeOversize(t *testing.T) {
	valid := "id: 3\ndata: ok\n\n"
	for _, ndjson := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(context.Background())
		timer := &streamTimer{cancel: cancel}
		var output bytes.Buffer
		body := strings.NewReader(valid + "data: " + strings.Repeat("x", 50) + "\n\n")
		result, err := readHTTPStream(ctx, body, 16, StreamOptions{Writer: &output, NDJSON: ndjson}, timer, StreamResult{}, true)
		timer.stop()
		cancel(nil)
		want := valid
		if ndjson {
			want = "{\"id\":\"3\",\"event\":\"message\",\"data\":\"ok\"}\n"
		}
		code, _ := ErrorDetails(err)
		if code != "STREAM_EVENT_TOO_LARGE" || output.String() != want || result.Events != 1 || result.LastEventID != "3" {
			t.Fatalf("NDJSON %t: result %+v, error %v, output %q", ndjson, result, err, output.String())
		}
	}
}

func TestStreamTimerCannotResetExpiredDeadline(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	idle := NewFault("STREAM_IDLE_TIMEOUT", "idle", "", nil)
	timer := &streamTimer{cancel: cancel, due: time.Now().Add(-time.Second), fault: idle}
	timer.arm(time.Hour, idle)
	if context.Cause(ctx) != idle || timer.stop() {
		t.Fatalf("expired stream deadline was reset, cause = %v", context.Cause(ctx))
	}
}
