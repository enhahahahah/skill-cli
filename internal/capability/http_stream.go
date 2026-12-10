package capability

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// StreamOptions has process-local IO only. Streaming is a native CLI action.
type StreamOptions struct {
	Writer         io.Writer
	NDJSON         bool
	IdleTimeout    time.Duration
	StartupTimeout time.Duration
	Upload         *TransferOptions
	CheckUpload    func() error
	onEvent        func(SSEEvent) error
}

type StreamResult struct {
	Status              int     `json:"status,omitempty"`
	ContentType         string  `json:"contentType,omitempty"`
	InvocationAttempted bool    `json:"invocationAttempted"`
	Events              int64   `json:"events"`
	Bytes               int64   `json:"bytes"`
	LastEventID         string  `json:"lastEventId,omitempty"`
	RetryMS             *uint64 `json:"retryMs,omitempty"`
}

const streamOutcomeHint = "Check the upstream operation status before repeating a mutation."

func (r *Runtime) StreamHTTP(parent context.Context, request Request, options StreamOptions) (result StreamResult, err error) {
	if err := validateStreamOptions(options); err != nil {
		return result, err
	}
	if options.Upload != nil {
		if err := validateTransferBudget(*options.Upload); err != nil {
			return result, err
		}
	}
	ctx, timer, finish := r.streamContext(parent, options.StartupTimeout)
	metric := r.metrics.begin("request")
	defer func() {
		err = finish(err)
		metric(err)
	}()
	req, cfg, err := r.transferRequest(ctx, request, options.Upload != nil)
	if err != nil {
		return result, err
	}
	var body *uploadBody
	if options.Upload != nil {
		body, err = attachTransferUpload(req, *options.Upload)
		if err != nil {
			return result, err
		}
		options.CheckUpload = options.Upload.CheckUpload
	}
	accept := "*/*"
	if options.NDJSON {
		accept = eventStreamMediaType
	}
	for header, value := range request.Headers {
		if strings.EqualFold(header, "Accept") {
			accept = value
			break
		}
	}
	req.Header.Set("Accept", accept)
	return executeHTTPStream(req, cfg, r.maxBytes, options, timer, options.NDJSON || isEventStream(accept), body)
}

func (r *Runtime) StreamOperation(parent context.Context, target string, args map[string]any, upload *UploadOptions, options StreamOptions) (result StreamResult, err error) {
	if err := validateStreamOptions(options); err != nil {
		return result, err
	}
	ctx, timer, finish := r.streamContext(parent, options.StartupTimeout)
	metric := r.metrics.begin("call")
	defer func() {
		err = finish(err)
		metric(err)
	}()
	name, id, err := splitID(target)
	if err != nil {
		return result, err
	}
	cfg, exists := r.config.Providers[name]
	if !exists {
		return result, NewFault("PROVIDER_NOT_FOUND", "provider is not configured", "Use list to find the exact provider name.", nil)
	}
	if cfg.Type != "openapi" {
		return result, InvalidArgument("named HTTP streams require an OpenAPI operation")
	}
	if !permitted(cfg, id) {
		return result, NewFault("PERMISSION_DENIED", "operation denied by provider allowlist", "Use an allowed operation or have the operator update the provider policy.", nil)
	}
	provider, err := r.provider(ctx, name)
	if err != nil {
		return result, err
	}
	raw, release, err := providerLease(provider)
	if err != nil {
		return result, err
	}
	defer release()
	p, ok := raw.(*openAPIProvider)
	if !ok {
		return result, InvalidArgument("named HTTP streams require an OpenAPI transport")
	}
	var req *http.Request
	if upload != nil {
		req, _, err = p.planUpload(ctx, id, args, *upload)
	} else {
		req, err = p.prepareRequest(ctx, id, args)
	}
	if err != nil {
		return result, err
	}
	requireSSE := options.NDJSON || operationHasSSE(p.ops[id])
	if requireSSE {
		req.Header.Set("Accept", eventStreamMediaType)
	}
	var body *uploadBody
	if options.CheckUpload != nil && req.Body != nil && req.Body != http.NoBody {
		body = guardUploadBody(req.Body)
		req.Body = body
	}
	return executeHTTPStream(req, p.cfg, r.maxBytes, options, timer, requireSSE, body)
}

func validateStreamOptions(o StreamOptions) error {
	if o.Writer == nil || o.StartupTimeout <= 0 || o.IdleTimeout < 0 {
		return InvalidArgument("streaming requires an output writer, a positive startup timeout and a nonnegative idle timeout")
	}
	return nil
}

func executeHTTPStream(req *http.Request, cfg ProviderConfig, limit int64, options StreamOptions, timer *streamTimer, requireSSE bool, upload *uploadBody) (result StreamResult, err error) {
	if req.Body != nil {
		defer func() {
			_ = req.Body.Close()
			if err == nil && upload != nil && upload.digest().Bytes != req.ContentLength {
				err = transferUnknown()
			}
			if err == nil && options.CheckUpload != nil && options.CheckUpload() != nil {
				err = transferUnknown()
			}
		}()
	}
	if options.CheckUpload != nil && options.CheckUpload() != nil {
		return result, InvalidArgument("upload source changed before streaming started")
	}
	if requireSSE && conflictingStreamAccept(cfg) {
		return result, InvalidArgument("provider Accept configuration conflicts with text/event-stream")
	}
	req.GetBody = nil
	if req.Header.Get("Accept-Encoding") == "" {
		req.Header.Set("Accept-Encoding", "identity")
	}
	client, err := httpClientWithPolicy(cfg, limit, true)
	if err != nil {
		return result, err
	}
	defer client.CloseIdleConnections()
	if cause := context.Cause(req.Context()); cause != nil {
		return result, cause
	}
	result.InvocationAttempted = true
	response, err := client.Do(req)
	if err != nil {
		if authErr := preflightAuthFailure(err); authErr != nil {
			result.InvocationAttempted = false
			return result, authErr
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			code, hint := ErrorDetails(urlErr.Err)
			if code == "UPSTREAM_ERROR" || code == "PROVIDER_UNAVAILABLE" {
				return result, NewFault(code, "stream request failed before receiving response headers", hint, urlErr.Err)
			}
			return result, urlErr.Err
		}
		return result, err
	}
	defer response.Body.Close()
	if !timer.stop() {
		return result, context.Cause(req.Context())
	}
	result.Status = response.StatusCode
	result.ContentType = response.Header.Get("Content-Type")
	if result.Status < 200 || result.Status >= 300 {
		_, err := decodeHTTPResult(result.Status, result.ContentType, nil)
		return result, err
	}
	sse := isEventStream(result.ContentType)
	if requireSSE && !sse {
		return result, NewFault("STREAM_CONTENT_TYPE_MISMATCH", "expected text/event-stream from the upstream", "Check the operation's streaming response or remove the SSE format requirement.", nil)
	}
	if sse && response.Header.Get("Content-Encoding") != "" && !strings.EqualFold(response.Header.Get("Content-Encoding"), "identity") {
		return result, NewFault("STREAM_CONTENT_TYPE_MISMATCH", "SSE requires an uncompressed response", "Configure the upstream to stream without content encoding.", nil)
	}
	result, err = readHTTPStream(req.Context(), response.Body, limit, options, timer, result, sse)
	timer.stop()
	return result, err
}

func conflictingStreamAccept(cfg ProviderConfig) bool {
	for name, value := range cfg.Headers {
		if strings.EqualFold(name, "Accept") && !isEventStream(value) {
			return true
		}
	}
	for name := range cfg.HeaderCredentials {
		if strings.EqualFold(name, "Accept") {
			return true
		}
	}
	return false
}

func readHTTPStream(ctx context.Context, body io.Reader, limit int64, options StreamOptions, timer *streamTimer, result StreamResult, sse bool) (StreamResult, error) {
	idleTimeout := options.IdleTimeout
	idleMessage := "no response bytes arrived before the stream idle deadline"
	var decoder *sseDecoder
	if sse {
		if idleTimeout == 0 {
			idleTimeout = 90 * time.Second
		}
		idleMessage = "no SSE payload arrived before the stream idle deadline"
		decoder = newSSEDecoder(limit)
	}
	idle := NewFault("STREAM_IDLE_TIMEOUT", idleMessage, streamOutcomeHint, nil)
	timer.arm(idleTimeout, idle)
	encoder := json.NewEncoder(options.Writer)
	var pendingEvents int64
	var pendingID string
	emit := func(event SSEEvent) error {
		if event.Data != "" {
			timer.arm(idleTimeout, idle)
		}
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		if options.onEvent != nil {
			result.Events++
			result.LastEventID = event.ID
			return options.onEvent(event)
		}
		if !options.NDJSON {
			pendingEvents++
			pendingID = event.ID
			return nil
		}
		if encoder.Encode(event) != nil {
			return streamWriteError()
		}
		result.Events++
		result.LastEventID = event.ID
		return nil
	}
	var buffer [32 << 10]byte
	for {
		if cause := context.Cause(ctx); cause != nil {
			return result, cause
		}
		n, err := body.Read(buffer[:])
		if n > 0 {
			result.Bytes += int64(n)
			var decodeErr error
			writtenLimit := n
			if !sse {
				timer.arm(idleTimeout, idle)
			}
			if decoder != nil {
				writtenLimit, decodeErr = decoder.consume(buffer[:n], emit)
				result.RetryMS = decoder.retryMS
			}
			if cause := context.Cause(ctx); cause != nil {
				return result, cause
			}
			if !options.NDJSON && writtenLimit > 0 {
				if written, err := options.Writer.Write(buffer[:writtenLimit]); err != nil || written != writtenLimit {
					return result, streamWriteError()
				}
				if pendingEvents > 0 {
					result.Events += pendingEvents
					result.LastEventID = pendingID
					pendingEvents = 0
				}
			}
			if decodeErr != nil {
				return result, decodeErr
			}
		}
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return result, NewFault("STREAM_INTERRUPTED", "response stream was interrupted", streamOutcomeHint, err)
		}
	}
}

func streamWriteError() error {
	return NewFault("STREAM_WRITE_ERROR", "could not write the response stream", "Check the output pipe and upstream status before repeating the request.", nil)
}

func (r *Runtime) streamContext(parent context.Context, startup time.Duration) (context.Context, *streamTimer, func(error) error) {
	ctx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(r.lifetime, func() { cancel(runtimeClosed()) })
	timer := &streamTimer{cancel: cancel}
	if r.lifetime.Err() != nil {
		cancel(runtimeClosed())
	}
	timer.arm(startup, NewFault("STREAM_STARTUP_TIMEOUT", "timed out before receiving HTTP response headers", streamOutcomeHint, nil))
	return ctx, timer, func(err error) error {
		timer.stop()
		stop()
		cause := context.Cause(ctx)
		cancel(nil)
		if cause != nil {
			return cause
		}
		return err
	}
}

// A callback that loses a reset race checks the current deadline under the lock.
type streamTimer struct {
	mu     sync.Mutex
	timer  *time.Timer
	due    time.Time
	fault  error
	fired  bool
	cancel context.CancelCauseFunc
}

func (t *streamTimer) arm(wait time.Duration, fault error) {
	if wait == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fired {
		return
	}
	now := time.Now()
	if !t.due.IsZero() && !now.Before(t.due) {
		t.fired = true
		t.cancel(t.fault)
		return
	}
	t.due = now.Add(wait)
	t.fault = fault
	if t.timer == nil {
		t.timer = time.AfterFunc(wait, t.expire)
	} else {
		t.timer.Reset(wait)
	}
}

func (t *streamTimer) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.due.IsZero() || t.fired {
		return
	}
	if remaining := time.Until(t.due); remaining > 0 {
		t.timer.Reset(remaining)
		return
	}
	t.fired = true
	t.cancel(t.fault)
}

func (t *streamTimer) stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.timer != nil {
		t.timer.Stop()
	}
	if !t.fired && !t.due.IsZero() && !time.Now().Before(t.due) {
		t.fired = true
		t.cancel(t.fault)
	}
	t.due = time.Time{}
	return !t.fired
}
