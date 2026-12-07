package capability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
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
	return NewFault("TRANSFER_OUTCOME_UNKNOWN", "file transfer did not complete", "The upstream effect may be unknown. Inspect provider state before any explicit retry; mutations are never replayed automatically.", nil)
}

type uploadBody struct {
	mu     sync.Mutex
	reader io.Reader
	closer io.Closer
	hash   hash.Hash
	bytes  int64
	closed bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	n, e := b.reader.Read(p)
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
	sink       io.Writer
	hash       hash.Hash
	max, count int64
}

func (b *boundedDownload) Write(p []byte) (int, error) {
	overflow := int64(len(p)) > b.max-b.count
	if overflow {
		p = p[:b.max-b.count]
	}
	n, e := b.sink.Write(p)
	if n > 0 {
		_, _ = b.hash.Write(p[:n])
		b.count += int64(n)
	}
	if e == nil && overflow {
		e = errors.New("download exceeds transfer byte budget")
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
			return result, transferUnknown()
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
			return result, authErr
		}
		var f *Fault
		if errors.As(e, &f) {
			return result, NewFault(f.Code, "transfer authentication or provider request failed", "Check provider configuration and inspect state before repeating a mutation.", nil)
		}
		return result, transferUnknown()
	}
	defer response.Body.Close()
	result.Status = response.StatusCode
	kind, _, e := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if e == nil && len(kind) <= 128 {
		result.ContentType = kind
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return result, NewFault("TRANSFER_HTTP_ERROR", "upstream rejected the transfer", "Inspect the HTTP status and provider state. Upstream error bodies are omitted; do not blindly repeat a mutation.", nil)
	}
	if o.Download != nil {
		if response.ContentLength > o.MaxBytes {
			return result, NewFault("TRANSFER_TOO_LARGE", "download exceeds transfer byte budget", "No file was published. Inspect upstream state before increasing the limit and making a new request.", nil)
		}
		sink := &boundedDownload{sink: o.Download, hash: sha256.New(), max: o.MaxBytes}
		_, e = io.CopyBuffer(sink, io.LimitReader(response.Body, o.MaxBytes+1), make([]byte, 32<<10))
		result.Download = &StreamDigest{Bytes: sink.count}
		if e != nil {
			return result, transferUnknown()
		}
		result.Download.SHA256 = hex.EncodeToString(sink.hash.Sum(nil))
		return result, nil
	}
	raw, e := readBounded(response.Body, r.maxBytes)
	if e != nil {
		return result, transferUnknown()
	}
	decoded, e := decodeHTTPResult(response.StatusCode, response.Header.Get("Content-Type"), raw)
	if e != nil {
		return result, transferUnknown()
	}
	result.Body = decoded.Body
	return result, nil
}
