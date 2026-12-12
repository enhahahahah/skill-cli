package capability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wolvever/skill-cli/internal/jsonpointer"
	"github.com/wolvever/skill-cli/internal/outputs"
)

// ExecutionPolicy augments one named operation in trusted local configuration.
type ExecutionPolicy struct {
	ResponseHeaderTimeout string              `json:"response_header_timeout,omitempty"`
	EventIdleTimeout      string              `json:"event_idle_timeout,omitempty"`
	TotalTimeout          string              `json:"total_timeout,omitempty"`
	CompleteWhen          *ExecutionCondition `json:"complete_when,omitempty"`
	SuccessCodePointer    string              `json:"success_code_pointer,omitempty"`
	Save                  *ExecutionOutput    `json:"save,omitempty"`
	Poll                  *ExecutionPoll      `json:"poll,omitempty"`
}

type ExecutionCondition struct {
	Pointer string `json:"pointer"`
	Equals  *int   `json:"equals"`
}

type ExecutionOutput struct {
	Pointer     string `json:"pointer"`
	SizePointer string `json:"size_pointer,omitempty"`
	Encoding    string `json:"encoding"`
	Format      string `json:"format"`
}

type artifactDirectoryKey struct{}

// WithArtifactDirectory enables managed local execution. The caller chooses the
// directory; provider specs and arguments cannot supply an artifact path.
func WithArtifactDirectory(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, artifactDirectoryKey{}, dir)
}

func HasArtifactDirectory(ctx context.Context) bool {
	dir, _ := ctx.Value(artifactDirectoryKey{}).(string)
	return dir != ""
}

func executionConfigError() error {
	return NewFault("CONFIG_ERROR", "invalid OpenAPI execution policy", "Bind a named OpenAPI operation in trusted local configuration.", nil)
}

func validExecutionPointer(pointer string) bool {
	return pointer != "" && jsonpointer.Validate(pointer) == nil
}

func executionDuration(raw string, fallback time.Duration) time.Duration {
	if raw == "" {
		return fallback
	}
	d, _ := time.ParseDuration(raw)
	return d
}

// validateExecutionPolicies accepts policies from local configuration and
// from the catalog a platform selected through SKILL_CLI_CATALOG_URL. Any other
// remote configuration is refused: it must not decide how this host waits,
// polls or writes files.
func validateExecutionPolicies(p ProviderConfig) error {
	if len(p.Execution) == 0 {
		return nil
	}
	if p.Type != "openapi" || (p.CatalogSource != "" && !p.catalogExecution) {
		return executionConfigError()
	}
	for id, rule := range p.Execution {
		if id == "" || len(id) > 256 {
			return executionConfigError()
		}
		for _, v := range []string{rule.TotalTimeout, rule.ResponseHeaderTimeout, rule.EventIdleTimeout} {
			if d := executionDuration(v, time.Second); d <= 0 || d > 24*time.Hour {
				return executionConfigError()
			}
		}
		if rule.Poll != nil {
			if rule.Save != nil || rule.CompleteWhen != nil || rule.ResponseHeaderTimeout != "" || rule.EventIdleTimeout != "" || rule.SuccessCodePointer != "" || rule.Poll.Operation == id {
				return executionConfigError()
			}
			if err := validateExecutionPoll(rule.Poll); err != nil {
				return err
			}
			continue
		}
		c, s := rule.CompleteWhen, rule.Save
		if c == nil || c.Equals == nil || !validExecutionPointer(c.Pointer) ||
			s == nil || !validExecutionPointer(s.Pointer) || s.Encoding != "hex" || s.Format != "mp3" ||
			s.SizePointer != "" && !validExecutionPointer(s.SizePointer) ||
			rule.SuccessCodePointer != "" && !validExecutionPointer(rule.SuccessCodePointer) {
			return executionConfigError()
		}
	}
	return nil
}

func (p *openAPIProvider) executePolicy(parent context.Context, req *http.Request, policy ExecutionPolicy) (any, error) {
	if !HasArtifactDirectory(parent) {
		return nil, InvalidArgument("managed OpenAPI execution requires a native local call")
	}
	ctx, cancel := context.WithTimeout(parent, executionDuration(policy.TotalTimeout, 8*time.Minute))
	defer cancel()
	if policy.Poll != nil {
		return p.executePoll(ctx, req.WithContext(ctx), policy)
	}
	return p.executeManagedStream(ctx, req, policy)
}

var errExecutionComplete = errors.New("managed stream completed")

func (p *openAPIProvider) executeManagedStream(parent context.Context, req *http.Request, policy ExecutionPolicy) (any, error) {
	dir, _ := parent.Value(artifactDirectoryKey{}).(string)
	stage, path, err := stageExecutionArtifact(dir)
	if err != nil {
		return nil, err
	}
	defer stage.Abort()

	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	timer := &streamTimer{cancel: cancel}
	defer timer.stop()
	timer.arm(executionDuration(policy.ResponseHeaderTimeout, 30*time.Second), NewFault("STREAM_STARTUP_TIMEOUT", "timed out waiting for response headers", streamOutcomeHint, nil))
	var size int64
	options := StreamOptions{Writer: io.Discard, NDJSON: true, IdleTimeout: executionDuration(policy.EventIdleTimeout, 90*time.Second)}
	options.onEvent = func(event SSEEvent) error {
		if event.Data == "" {
			return nil
		}
		decoder := json.NewDecoder(strings.NewReader(event.Data))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
			return NewFault("STREAM_INVALID_EVENT", "managed stream event is not JSON", streamOutcomeHint, nil)
		}
		if policy.SuccessCodePointer != "" {
			if code, exists := jsonpointer.Lookup(value, policy.SuccessCodePointer); exists && code != json.Number("0") {
				return NewFault("UPSTREAM_ERROR", "stream reported a business error", "Inspect the operation with the provider.", nil)
			}
		}
		done, _ := jsonpointer.Lookup(value, policy.CompleteWhen.Pointer)
		if done != json.Number(strconv.Itoa(*policy.CompleteWhen.Equals)) {
			return nil
		}
		raw, _ := jsonpointer.Lookup(value, policy.Save.Pointer)
		encoded, ok := raw.(string)
		if !ok || len(encoded) < 4 || len(encoded)%2 != 0 {
			return invalidArtifact()
		}
		if policy.Save.SizePointer != "" {
			count, _ := jsonpointer.Lookup(value, policy.Save.SizePointer)
			if count != json.Number(strconv.Itoa(len(encoded)/2)) {
				return invalidArtifact()
			}
		}
		r := hex.NewDecoder(strings.NewReader(encoded))
		var prefix [3]byte
		if _, err := io.ReadFull(r, prefix[:]); err != nil || string(prefix[:]) != "ID3" && (prefix[0] != 0xff || prefix[1]&0xe0 != 0xe0) {
			return invalidArtifact()
		}
		if _, err := stage.Write(prefix[:]); err != nil {
			return artifactWriteFailure()
		}
		n, err := io.Copy(stage, r)
		var invalidHex hex.InvalidByteError
		if errors.As(err, &invalidHex) || errors.Is(err, io.ErrUnexpectedEOF) {
			return invalidArtifact()
		}
		if err != nil {
			return artifactWriteFailure()
		}
		if n+3 != int64(len(encoded)/2) {
			return invalidArtifact()
		}
		size = n + 3
		return errExecutionComplete
	}
	req.Header.Set("Accept", eventStreamMediaType)
	stream, err := executeHTTPStream(req.WithContext(ctx), p.cfg, p.limit, options, timer, true, nil)
	if cause := context.Cause(ctx); cause != nil {
		return stream, cause
	}
	if !errors.Is(err, errExecutionComplete) {
		if err == nil {
			err = NewFault("STREAM_INCOMPLETE", "stream ended before its completion event", streamOutcomeHint, nil)
		}
		return stream, err
	}
	if err := stage.Commit(); err != nil {
		return stream, artifactWriteFailure()
	}
	return map[string]any{"path": path, "format": "mp3", "bytes": size}, nil
}

func stageExecutionArtifact(dir string) (*outputs.AtomicFile, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", artifactWriteFailure()
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || outputs.Private(dir, true) != nil {
		return nil, "", artifactWriteFailure()
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, "", artifactWriteFailure()
	}
	path := filepath.Join(dir, hex.EncodeToString(id[:])+".mp3")
	stage, err := outputs.NewAtomicFile(path, false)
	if err != nil {
		return nil, "", artifactWriteFailure()
	}
	return stage, path, nil
}

func invalidArtifact() error {
	return NewFault("ARTIFACT_INVALID", "could not verify the final audio", streamOutcomeHint, nil)
}

func artifactWriteFailure() error {
	return NewFault("ARTIFACT_WRITE_FAILED", "could not save the local artifact", "Check local disk access and inspect the upstream result before repeating.", nil)
}
