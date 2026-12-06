package capability

import (
	"bytes"
	"mime"
	"strconv"
	"strings"
)

const eventStreamMediaType = "text/event-stream"

func isEventStream(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && mediaType == eventStreamMediaType
}

// SSEEvent uses the parsed wire fields. Data may contain JSON, text, or any
// other format the provider declares.
type SSEEvent struct {
	ID    string `json:"id"`
	Event string `json:"event"`
	Data  string `json:"data"`
}

type sseDecoder struct {
	limit, blockBytes int64
	line, data        []byte
	event, id         string
	firstLine         bool
	previousCR        bool
	retryMS           *uint64
}

func newSSEDecoder(limit int64) *sseDecoder {
	return &sseDecoder{limit: limit, firstLine: true}
}

func (p *sseDecoder) consume(chunk []byte, emit func(SSEEvent) error) (int, error) {
	length := len(chunk)
	for len(chunk) > 0 {
		if p.previousCR {
			p.previousCR = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				continue
			}
		}
		n := bytes.IndexAny(chunk, "\r\n")
		if n < 0 {
			if err := p.appendLine(chunk); err != nil {
				return length - len(chunk), err
			}
			return length, nil
		}
		if err := p.appendLine(chunk[:n]); err != nil {
			return length - len(chunk), err
		}
		p.previousCR = chunk[n] == '\r'
		if err := p.finishLine(emit); err != nil {
			return length - len(chunk), err
		}
		p.line = p.line[:0]
		chunk = chunk[n+1:]
	}
	return length, nil
}

func (p *sseDecoder) appendLine(b []byte) error {
	if int64(len(b))+int64(len(p.line)) > p.limit {
		return streamEventTooLarge()
	}
	p.line = append(p.line, b...)
	return nil
}

func (p *sseDecoder) finishLine(emit func(SSEEvent) error) error {
	line := p.line
	if p.firstLine {
		line = bytes.TrimPrefix(line, []byte("\uFEFF"))
		p.firstLine = false
	}
	if len(line) == 0 {
		defer func() {
			p.blockBytes = 0
			p.data = p.data[:0]
			p.event = ""
		}()
		if len(p.data) == 0 {
			return nil
		}
		event := p.event
		if event == "" {
			event = "message"
		}
		return emit(SSEEvent{ID: p.id, Event: event, Data: string(p.data[:len(p.data)-1])})
	}
	if line[0] == ':' {
		return nil
	}
	p.blockBytes += int64(len(line)) + 1
	if p.blockBytes > p.limit {
		return streamEventTooLarge()
	}
	name, value, _ := bytes.Cut(line, []byte{':'})
	value = bytes.TrimPrefix(value, []byte{' '})
	switch string(name) {
	case "data":
		p.data = append(append(p.data, value...), '\n')
	case "event":
		p.event = string(value)
	case "id":
		if bytes.IndexByte(value, 0) < 0 {
			p.id = string(value)
		}
	case "retry":
		v := string(value)
		if v != "" && strings.IndexFunc(v, func(c rune) bool { return c < '0' || c > '9' }) < 0 {
			if ms, err := strconv.ParseUint(v, 10, 64); err == nil {
				p.retryMS = &ms
			}
		}
	}
	return nil
}

func streamEventTooLarge() error {
	return NewFault("STREAM_EVENT_TOO_LARGE", "SSE event or line exceeds --max-bytes", "Request smaller events or explicitly increase --max-bytes.", nil)
}
