package capability

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wolvever/skill-cli/internal/jsonpointer"
)

// ExecutionPoll maps a submission response to a read operation on the same provider.
type ExecutionPoll struct {
	Operation     string   `json:"operation"`
	TaskIDPointer string   `json:"task_id_pointer"`
	Argument      string   `json:"argument"`
	StatusPointer string   `json:"status_pointer"`
	Success       []string `json:"success"`
	Failure       []string `json:"failure"`
	Interval      string   `json:"interval,omitempty"`
}

type ExecutionPollResult struct {
	State          string      `json:"state"`
	UpstreamTaskID any         `json:"upstream_task_id,omitempty"`
	Result         *HTTPResult `json:"result,omitempty"`
}

func validateExecutionPoll(p *ExecutionPoll) error {
	if p == nil {
		return nil
	}
	if p.Operation == "" || p.Argument == "" || p.TaskIDPointer == "" || p.StatusPointer == "" ||
		jsonpointer.Validate(p.TaskIDPointer) != nil || jsonpointer.Validate(p.StatusPointer) != nil {
		return InvalidArgument("polling requires an operation, argument and valid task ID and status pointers")
	}
	if len(p.Success) == 0 || len(p.Failure) == 0 || len(p.Success)+len(p.Failure) > 64 {
		return InvalidArgument("polling requires distinct success and failure states")
	}
	states := map[string]bool{}
	for _, group := range [][]string{p.Success, p.Failure} {
		for _, state := range group {
			if strings.TrimSpace(state) == "" || len(state) > 128 || states[state] {
				return InvalidArgument("polling requires distinct, nonempty states")
			}
			states[state] = true
		}
	}
	if p.Interval != "" {
		d, err := time.ParseDuration(p.Interval)
		if err != nil || d < 100*time.Millisecond || d > time.Minute {
			return InvalidArgument("poll interval must be between 100ms and 1m")
		}
	}
	return nil
}

func (p *openAPIProvider) checkPollTarget(rule *ExecutionPoll) error {
	op, ok := p.ops[rule.Operation]
	if !ok || !permitted(p.cfg, rule.Operation) || op.method != http.MethodGet {
		return InvalidArgument("poll operation must be an allowed GET operation on the same provider")
	}
	if op.op.Servers != nil && len(*op.op.Servers) != 0 ||
		op.op.RequestBody != nil && (op.op.RequestBody.Value == nil || op.op.RequestBody.Value.Required) {
		return InvalidArgument("poll operation cannot override the server or require a request body")
	}
	found := false
	for _, ref := range op.params {
		param := ref.Value
		if param == nil {
			return InvalidArgument("poll operation contains an unresolved parameter")
		}
		if param.Name == rule.Argument && (param.In == "path" || param.In == "query") {
			found = true
		} else if param.Required {
			return InvalidArgument("poll operation requires an argument that polling cannot supply")
		}
	}
	if !found {
		return InvalidArgument("poll argument must name a path or query parameter")
	}
	if len(p.cfg.AuthBindings) > 0 {
		_, err := p.authPlan(p.authRequirements(op))
		return err
	}
	return nil
}

func (p *openAPIProvider) executePoll(ctx context.Context, req *http.Request, policy ExecutionPolicy) (any, error) {
	rule := policy.Poll
	if err := validateExecutionPoll(rule); err != nil {
		return nil, err
	}
	if rule == nil {
		return nil, InvalidArgument("missing poll configuration")
	}
	if err := p.checkPollTarget(rule); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Construct both clients before submission. Only the query client is reused.
	submit, err := httpClientWithPolicy(p.cfg, p.limit, true)
	if err != nil {
		return nil, err
	}
	defer submit.CloseIdleConnections()
	client, err := httpClient(p.cfg, p.limit)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	req.GetBody = nil
	result, retry, err := pollHTTPResponse(submit, req.WithContext(ctx), p.limit)
	if err != nil {
		if auth := preflightAuthFailure(err); auth != nil {
			return nil, auth
		}
		if result.Status >= 400 && result.Status < 500 && result.Status != http.StatusRequestTimeout {
			return result, err
		}
		return unknownPollSubmission()
	}
	taskID, ok := jsonpointer.Lookup(result.Body, rule.TaskIDPointer)
	if !ok || !validPollTaskID(taskID) {
		return unknownPollSubmission()
	}
	if id, ok := taskID.(string); ok && strings.ContainsAny(id, "%/\\") &&
		strings.Contains(p.ops[rule.Operation].path, "{"+rule.Argument+"}") {
		return ExecutionPollResult{State: "running", UpstreamTaskID: taskID}, invalidPollArgument()
	}
	interval := 5 * time.Second
	if rule.Interval != "" {
		interval, _ = time.ParseDuration(rule.Interval)
	}
	return p.pollTask(ctx, client, rule, taskID, interval, retry)
}

func unknownPollSubmission() (ExecutionPollResult, error) {
	return ExecutionPollResult{State: "outcome_unknown"}, NewFault("EXECUTION_OUTCOME_UNKNOWN", "could not confirm the upstream task submission", "Check the provider for the original request before submitting again.", nil)
}

func validPollTaskID(id any) bool {
	switch value := id.(type) {
	case string:
		return len(value) <= 512 && strings.TrimSpace(value) != "" && strings.IndexFunc(value, unicode.IsControl) < 0
	case json.Number:
		return len(value) > 0 && len(value) <= 64
	default:
		return false
	}
}

func (p *openAPIProvider) pollTask(ctx context.Context, client *http.Client, rule *ExecutionPoll, id any, interval, retry time.Duration) (ExecutionPollResult, error) {
	result := ExecutionPollResult{State: "running", UpstreamTaskID: id}
	for {
		timer := time.NewTimer(max(interval, retry))
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
		req, err := p.prepareRequest(ctx, rule.Operation, map[string]any{rule.Argument: id})
		if err != nil {
			return result, invalidPollArgument()
		}
		var response HTTPResult
		response, retry, err = pollHTTPResponse(client, req, p.limit)
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			if retryablePollRead(response.Status, err) {
				continue
			}
			if auth := preflightAuthFailure(err); auth != nil {
				return result, auth
			}
			code, _ := ErrorDetails(err)
			return result, NewFault(code, "could not read status for the accepted upstream task", "Use the retained task ID to check status before submitting again.", nil)
		}
		value, _ := jsonpointer.Lookup(response.Body, rule.StatusPointer)
		state, ok := value.(string)
		if !ok || strings.TrimSpace(state) == "" {
			return result, NewFault("POLL_RESPONSE_INVALID", "poll response has no valid task status", "Check the configured status pointer. The original task may still be running.", nil)
		}
		if slices.Contains(rule.Failure, state) {
			result.State = "failed"
			return result, NewFault("UPSTREAM_TASK_FAILED", "upstream task reported a failed state", "Use the upstream task ID to inspect the failure.", nil)
		}
		if slices.Contains(rule.Success, state) {
			result.State, result.Result = "succeeded", &response
			return result, nil
		}
	}
}

func invalidPollArgument() error {
	return NewFault("POLL_ARGUMENT_INVALID", "upstream task ID does not match the poll operation", "Check the configured ID pointer and poll parameter schema.", nil)
}

func retryablePollRead(status int, err error) bool {
	if status >= 300 {
		return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
	}
	var op *net.OpError
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &op)
}

func pollHTTPResponse(client *http.Client, req *http.Request, limit int64) (HTTPResult, time.Duration, error) {
	r, err := client.Do(req)
	if err != nil {
		return HTTPResult{}, 0, err
	}
	defer r.Body.Close()
	retry := pollRetryAfter(r.Header.Get("Retry-After"))
	media := r.Header.Get("Content-Type")
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		result, err := decodeHTTPResult(r.StatusCode, media, nil)
		return result, retry, err
	}
	body, err := readBounded(r.Body, limit)
	if err != nil {
		return HTTPResult{Status: r.StatusCode}, retry, err
	}
	result, err := decodeHTTPResult(r.StatusCode, media, body)
	return result, retry, err
}

func pollRetryAfter(raw string) time.Duration {
	if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(raw); err == nil {
		return max(0, time.Until(date))
	}
	return 0
}
