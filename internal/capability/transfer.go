package capability

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
)

// TransferOptions contains only process-local streams, never filesystem paths.
// It is intentionally separate from the serializable gateway Request contract.
type TransferOptions struct {
	Upload       io.Reader
	UploadLength int64
	ContentType  string
	Download     io.Writer
	MaxBytes     int64
	CheckUpload  func() error
}
type StreamDigest struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
}
type TransferResult struct {
	Status              int           `json:"status,omitempty"`
	ContentType         string        `json:"content_type,omitempty"`
	InvocationAttempted bool          `json:"invocation_attempted"`
	Upload              *StreamDigest `json:"upload,omitempty"`
	Download            *StreamDigest `json:"download,omitempty"`
	Body                any           `json:"body,omitempty"`
	Saved               bool          `json:"saved,omitempty"`
	FailureStage        string        `json:"failure_stage,omitempty"`
	FailureReason       string        `json:"failure_reason,omitempty"`
}

func (r *Runtime) transferRequest(ctx context.Context, request Request, hasUpload bool) (*http.Request, ProviderConfig, error) {
	if r.lifetime.Err() != nil {
		return nil, ProviderConfig{}, runtimeClosed()
	}
	if request.Action != "request" || request.Paginate {
		return nil, ProviderConfig{}, InvalidArgument("file transfers require one native HTTP request without pagination")
	}
	cfg, ok := r.config.Providers[request.Target]
	cfg.resolver = r.credentials
	if !ok || (cfg.Type != "http" && cfg.Type != "openapi") {
		return nil, cfg, InvalidArgument("file transfers require a configured HTTP/OpenAPI provider")
	}
	if e := validateAuthBindings(cfg, r.config.Credentials); e != nil {
		return nil, cfg, e
	}
	if e := requireNamedOpenAPIOperation(cfg); e != nil {
		return nil, cfg, e
	}
	if len(cfg.Allow) > 0 {
		return nil, cfg, NewFault("PERMISSION_DENIED", "raw transfers disabled for operation-allowlisted providers", "Use an allowed schema-aware operation; no file was sent.", nil)
	}
	if cfg.Type == "openapi" && cfg.URL == "" {
		var err error
		cfg, err = r.resolvedOpenAPIConfig(ctx, request.Target)
		if err != nil {
			return nil, cfg, err
		}
	}
	if hasUpload {
		if request.Args != nil || request.Body != nil {
			return nil, cfg, InvalidArgument("upload files cannot combine with JSON body/args")
		}
		for name := range request.Headers {
			if strings.EqualFold(name, "Content-Type") {
				return nil, cfg, InvalidArgument("use content-type for raw upload; multipart content type is generated")
			}
		}
		for name := range cfg.Headers {
			if strings.EqualFold(name, "Content-Type") {
				return nil, cfg, InvalidArgument("transfer content type cannot be overridden by provider headers")
			}
		}
		for name := range cfg.HeaderCredentials {
			if strings.EqualFold(name, "Content-Type") {
				return nil, cfg, InvalidArgument("transfer content type cannot be a credential binding")
			}
		}
	}
	body := request.Body
	if request.Args != nil {
		var e error
		body, e = marshalRequestArgs(request.Args)
		if e != nil {
			return nil, cfg, e
		}
	}
	req, e := buildHTTPRequest(ctx, cfg, request.Method, request.Path, body, request.Headers, request.HTTPQuery, r.maxBytes)
	return req, cfg, e
}
func marshalRequestArgs(args map[string]any) ([]byte, error) {
	b, e := json.Marshal(args)
	if e != nil {
		return nil, InvalidArgument("invalid JSON request arguments")
	}
	return b, nil
}
func (r *Runtime) ValidateTransfer(ctx context.Context, request Request, hasUpload bool) error {
	_, _, e := r.transferRequest(ctx, request, hasUpload)
	return e
}
func transferUnknown() error {
	return unknownTransferOutcome("file transfer did not complete")
}

func unknownTransferOutcome(message string) error {
	return NewFault("TRANSFER_OUTCOME_UNKNOWN", message, "Inspect the provider state before repeating an uncertain operation. A mutation is never replayed automatically.", nil)
}

func (r *TransferResult) transferUnknown(stage, reason, message string) error {
	r.FailureStage, r.FailureReason = stage, reason
	return unknownTransferOutcome(message)
}

func (r *TransferResult) requestFailure(err error, tlsFailed bool) error {
	var timeout net.Error
	var dns *net.DNSError
	var conn *net.OpError
	switch {
	case errors.Is(err, context.Canceled):
		return r.transferUnknown("request", "cancelled", "transfer was cancelled")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return r.transferUnknown("request", "timeout", "transfer timed out before a complete HTTP response")
	case errors.As(err, &dns):
		return r.transferUnknown("connect", "dns_lookup", "could not resolve the transfer host")
	case tlsFailed:
		return r.transferUnknown("tls", "tls_handshake", "TLS negotiation failed or the peer certificate could not be verified")
	case strings.Contains(err.Error(), "malformed HTTP response"), strings.Contains(err.Error(), "malformed HTTP status code"), strings.Contains(err.Error(), "malformed MIME header"):
		return r.transferUnknown("response_headers", "response_protocol", "peer returned an invalid HTTP response")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return r.transferUnknown("response_headers", "connection_interrupted", "connection closed before complete HTTP response headers")
	case errors.As(err, &conn) && conn.Op == "dial":
		return r.transferUnknown("connect", "connection_failed", "could not establish a connection to the transfer host")
	case errors.As(err, &conn):
		return r.transferUnknown("request", "connection_interrupted", "connection was interrupted during the transfer")
	default:
		return r.transferUnknown("request", "request_failed", "transfer request did not complete")
	}
}

type uploadBody struct {
	mu         sync.Mutex
	reader     io.Reader
	closer     io.Closer
	hash       hash.Hash
	bytes      int64
	closed     bool
	readFailed bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	n, e := b.reader.Read(p)
	if e != nil && !errors.Is(e, io.EOF) {
		b.readFailed = true
	}
	if n > 0 {
		_, _ = b.hash.Write(p[:n])
		b.bytes += int64(n)
	}
	return n, e
}
func (b *uploadBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		if b.closer != nil {
			return b.closer.Close()
		}
	}
	return nil
}
func (b *uploadBody) digest() StreamDigest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return StreamDigest{Bytes: b.bytes, SHA256: hex.EncodeToString(b.hash.Sum(nil))}
}

type boundedDownload struct {
	sink        io.Writer
	hash        hash.Hash
	max, count  int64
	writeFailed bool
}

var errDownloadBudget = errors.New("download exceeds transfer byte budget")

func (b *boundedDownload) Write(p []byte) (int, error) {
	overflow := int64(len(p)) > b.max-b.count
	if overflow {
		p = p[:b.max-b.count]
	}
	n, e := b.sink.Write(p)
	b.writeFailed = e != nil || n != len(p)
	if n > 0 {
		_, _ = b.hash.Write(p[:n])
		b.count += int64(n)
	}
	if e == nil && overflow {
		e = errDownloadBudget
	}
	return n, e
}

func validateTransferBudget(o TransferOptions) error {
	if o.MaxBytes < 1 || o.MaxBytes > 1<<30 || o.UploadLength < 0 || o.UploadLength > o.MaxBytes {
		return InvalidArgument("invalid transfer byte budget or upload length")
	}
	return nil
}

func guardUploadBody(body io.ReadCloser) *uploadBody {
	return &uploadBody{reader: body, closer: body, hash: sha256.New()}
}

func attachTransferUpload(req *http.Request, o TransferOptions) (*uploadBody, error) {
	if o.Upload == nil {
		return nil, nil
	}
	if _, _, err := mime.ParseMediaType(o.ContentType); err != nil || len(o.ContentType) > 512 {
		return nil, InvalidArgument("raw upload requires a valid explicit content-type")
	}
	body := &uploadBody{reader: o.Upload, hash: sha256.New()}
	req.Body = body
	if o.UploadLength == 0 {
		req.Body = http.NoBody
	}
	req.ContentLength = o.UploadLength
	req.GetBody = nil
	req.Header.Set("Content-Type", o.ContentType)
	return body, nil
}

func (r *Runtime) Transfer(ctx context.Context, request Request, o TransferOptions) (result TransferResult, err error) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.lifetime, cancel)
	defer stop()
	defer cancel()
	finish := r.metrics.begin("request")
	defer func() { finish(err) }()
	if e := validateTransferBudget(o); e != nil {
		return result, e
	}
	req, cfg, e := r.transferRequest(ctx, request, o.Upload != nil)
	if e != nil {
		return result, e
	}
	body, e := attachTransferUpload(req, o)
	if e != nil {
		return result, e
	}
	req.GetBody = nil
	req.Close = true
	req.Header.Set("Accept-Encoding", "identity")
	if o.Download != nil {
		explicitAccept := false
		for name := range request.Headers {
			if strings.EqualFold(name, "Accept") {
				explicitAccept = true
			}
		}
		if !explicitAccept {
			req.Header.Set("Accept", "*/*")
		}
	}
	client, e := httpClientWithPolicy(cfg, r.maxBytes, true)
	if e != nil {
		return result, e
	}
	defer client.CloseIdleConnections()
	// No transparent decoding: digest and byte count describe bytes written.
	if auth, ok := client.Transport.(*authTransport); ok {
		if transport, ok := auth.next.(*http.Transport); ok {
			transport.DisableCompression = true
		}
	}
	result.InvocationAttempted = true
	var tlsFailed atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				tlsFailed.Store(true)
			}
		},
	}))
	response, e := client.Do(req)
	if body != nil {
		// A preflight credential failure may return without the transport closing
		// the body. Close our synchronized reader before inspecting its counters.
		_ = body.Close()
		digest := body.digest()
		result.Upload = &digest
		if e == nil && (digest.Bytes != o.UploadLength || o.CheckUpload != nil && o.CheckUpload() != nil) {
			if response != nil {
				_ = response.Body.Close()
			}
			result.Upload.SHA256 = ""
			err = result.transferUnknown("upload", "upload_source_changed", "uploaded bytes did not match the expected source")
			return result, err
		}
	}
	if e != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		if result.Upload != nil {
			result.Upload.SHA256 = ""
		}
		if authErr := preflightAuthFailure(e); authErr != nil {
			result.InvocationAttempted = false
			result.FailureStage, result.FailureReason = "auth", "credential_resolution"
			return result, authErr
		}
		if body != nil && body.readFailed {
			err = result.transferUnknown("upload", "upload_read", "could not read the local upload source")
			return result, err
		}
		var f *Fault
		if errors.As(e, &f) {
			result.FailureStage, result.FailureReason = "request", "provider_rejected"
			return result, NewFault(f.Code, "transfer authentication or provider request failed", "Check provider configuration and inspect state before repeating a mutation.", nil)
		}
		err = result.requestFailure(e, tlsFailed.Load())
		return result, err
	}
	defer response.Body.Close()
	result.Status = response.StatusCode
	kind, _, e := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if e == nil && len(kind) <= 128 {
		result.ContentType = kind
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		result.FailureStage, result.FailureReason = "response_headers", "http_status"
		return result, NewFault("TRANSFER_HTTP_ERROR", "upstream rejected the transfer", "Inspect the HTTP status and provider state. Upstream error bodies are omitted; do not blindly repeat a mutation.", nil)
	}
	if o.Download != nil {
		if response.ContentLength > o.MaxBytes {
			result.FailureStage, result.FailureReason = "response_body", "byte_limit"
			return result, NewFault("TRANSFER_TOO_LARGE", "download exceeds transfer byte budget", "No file was published. Inspect upstream state before increasing the limit and making a new request.", nil)
		}
		sink := &boundedDownload{sink: o.Download, hash: sha256.New(), max: o.MaxBytes}
		_, e = io.CopyBuffer(sink, io.LimitReader(response.Body, o.MaxBytes+1), make([]byte, 32<<10))
		result.Download = &StreamDigest{Bytes: sink.count}
		if e != nil {
			switch {
			case errors.Is(e, errDownloadBudget):
				err = result.transferUnknown("response_body", "byte_limit", "download exceeds the transfer byte limit")
			case sink.writeFailed:
				err = result.transferUnknown("download", "download_write", "could not write the local download")
			default:
				err = result.responseReadFailure(e)
			}
			return result, err
		}
		result.Download.SHA256 = hex.EncodeToString(sink.hash.Sum(nil))
		return result, nil
	}
	raw, e := readBounded(response.Body, r.maxBytes)
	if e != nil {
		code, _ := ErrorDetails(e)
		if code == "RESPONSE_TOO_LARGE" {
			err = result.transferUnknown("response_body", "byte_limit", "HTTP response exceeds the read limit")
		} else {
			err = result.responseReadFailure(e)
		}
		return result, err
	}
	decoded, e := decodeHTTPResult(response.StatusCode, response.Header.Get("Content-Type"), raw)
	if e != nil {
		err = result.transferUnknown("response_body", "response_decode", "could not decode the HTTP response body")
		return result, err
	}
	result.Body = decoded.Body
	return result, nil
}

func (r *TransferResult) responseReadFailure(err error) error {
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return r.transferUnknown("response_body", "cancelled", "transfer was cancelled while reading the HTTP response body")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return r.transferUnknown("response_body", "timeout", "timed out while reading the HTTP response body")
	default:
		return r.transferUnknown("response_body", "response_incomplete", "could not read a complete HTTP response body")
	}
}
