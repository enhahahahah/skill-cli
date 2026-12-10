package cli

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

type taskRequest struct {
	Action     string              `json:"action"`
	ID         string              `json:"id,omitempty"`
	Request    *capability.Request `json:"request,omitempty"`
	WaitMillis int64               `json:"wait_ms,omitempty"`
}

func addTaskServeFlags(c *cobra.Command, o *options) {
	f := c.Flags()
	f.BoolVar(&o.tasksEnabled, "tasks", false, "Enable explicit bounded in-memory task lifecycle (not MCP Tasks)")
	f.IntVar(&o.taskOptions.Workers, "task-workers", 2, "Task workers (1-16)")
	f.IntVar(&o.taskOptions.Queue, "task-queue", 16, "Pending task capacity (1-256)")
	f.IntVar(&o.taskOptions.Records, "task-records", 128, "Retained task records (workers+queue to4096)")
	f.Int64Var(&o.taskOptions.QueuedBytes, "task-queue-bytes", 8<<20, "Total serialized queued argument bytes")
	f.Int64Var(&o.taskOptions.ResultBytes, "task-result-bytes", 32<<20, "Total serialized retained result bytes")
	f.DurationVar(&o.taskOptions.Timeout, "task-timeout", 30*time.Minute, "Accepted-to-execution deadline including queue time (1s-24h)")
	f.DurationVar(&o.taskOptions.TTL, "task-ttl", time.Hour, "Terminal task retention (1s-24h), lazy expiry")
}
func taskHTTPHandler(manager *taskqueue.Manager, o *options, token, host string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		send := func(status int, data any, e error) {
			raw := capability.Encode(data, e)
			if int64(len(raw)) > o.maxBytes {
				status = 413
				raw = capability.Encode(nil, capability.NewFault("RESPONSE_TOO_LARGE", "task response exceeds max-bytes", "The task may already have completed. Poll its existing ID; do not start a duplicate mutation.", nil))
			}
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		}
		fail := func(status int, code, message string) {
			send(status, nil, capability.NewFault(code, message, "Use the authenticated local gateway task endpoint; never reissue an unknown mutation.", nil))
		}
		if r.Host != host || r.Header.Get("Origin") != "" {
			fail(403, "PERMISSION_DENIED", "unexpected Host or browser Origin")
			return
		}
		if r.Method != "POST" {
			fail(405, "INVALID_ARGUMENT", "POST required")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			fail(401, "AUTH_FAILED", "invalid gateway token")
			return
		}
		if manager == nil {
			fail(404, "TASK_DISABLED", "task lifecycle is disabled; start serve with tasks enabled")
			return
		}
		r = r.WithContext(hostutil.WithInboundRequestID(r.Context(), r.Header.Get("X-Skill-CLI-Request-ID")))
		w.Header().Set("X-Skill-CLI-Request-ID", hostutil.RequestID(r.Context()))
		r.Body = http.MaxBytesReader(w, r.Body, o.maxBytes)
		var request taskRequest
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		dec.DisallowUnknownFields()
		if dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF {
			fail(400, "INVALID_ARGUMENT", "invalid task request")
			return
		}
		if request.Action == "start" {
			if request.Request == nil || request.ID != "" || request.WaitMillis != 0 {
				fail(400, "INVALID_ARGUMENT", "start requires only an invocation request")
				return
			}
			snapshot, e := manager.StartWithContext(r.Context(), *request.Request)
			if e != nil {
				send(422, nil, e)
			} else {
				send(202, snapshot, nil)
			}
			return
		}
		if request.ID == "" || len(request.ID) > 128 || request.Request != nil {
			fail(400, "INVALID_ARGUMENT", "task operation requires only a task ID")
			return
		}
		if request.Action != "wait" && request.WaitMillis != 0 {
			fail(400, "INVALID_ARGUMENT", "wait_ms applies only to wait")
			return
		}
		switch request.Action {
		case "status":
			data, e := manager.Status(request.ID)
			if e != nil {
				send(404, nil, e)
			} else {
				send(200, data, nil)
			}
		case "cancel":
			data, e := manager.Cancel(request.ID)
			if e != nil {
				send(404, nil, e)
			} else {
				send(200, data, nil)
			}
		case "wait":
			if request.WaitMillis < 1 || request.WaitMillis > 30000 {
				fail(400, "INVALID_ARGUMENT", "wait_ms must be1 to30000")
				return
			}
			data, e := manager.Wait(r.Context(), request.ID, time.Duration(request.WaitMillis)*time.Millisecond)
			if e != nil {
				send(422, data, e)
			} else {
				send(200, data, nil)
			}
		default:
			fail(400, "INVALID_ARGUMENT", "unknown task action")
		}
	})
}
func taskRPC(c *cobra.Command, o *options, request taskRequest) error {
	return taskRPCWithFollow(c, o, request, false)
}
func taskRPCWithFollow(c *cobra.Command, o *options, request taskRequest, follow bool) (result error) {
	o.invocationAttempted = request.Action == "start"
	o.taskRecoveryID = ""
	if taskqueue.ValidID(request.ID) {
		o.taskRecoveryID = request.ID
	}
	if follow && (request.Action != "wait" || !taskqueue.ValidID(request.ID)) {
		return capability.InvalidArgument("follow requires wait with a valid existing task ID")
	}
	started := time.Now()
	requestID := hostutil.NewRequestID()
	if o.trace {
		defer func() { writeTrace(c.ErrOrStderr(), requestID, "task."+request.Action, time.Since(started), result) }()
	}
	if o.catalogURL != "" {
		return capability.InvalidArgument("task commands cannot use --catalog")
	}
	if o.gateway == "" {
		return localTaskRPC(c, o, request, follow, requestID)
	}
	if e := gatewayURL(o.gateway); e != nil {
		return e
	}
	token := os.Getenv(o.tokenEnv)
	if len(token) < 24 {
		return capability.InvalidArgument("gateway token must contain at least24 characters")
	}
	raw, e := json.Marshal(request)
	if e != nil {
		return e
	}
	if int64(len(raw)) > o.maxBytes {
		return capability.InvalidArgument("task request exceeds max-bytes")
	}
	ctx, cancel := context.WithTimeout(hostutil.WithRequestID(c.Context(), requestID), o.timeout)
	defer cancel()
	client := &http.Client{Transport: hostutil.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("task gateway redirect refused") }}
	defer client.CloseIdleConnections()
	var lastTask map[string]any
	for {
		if follow && ctx.Err() != nil {
			return printFollowObservation(c, o, request.ID, lastTask, ctx.Err())
		}
		outgoing := raw
		if follow {
			poll := request
			if deadline, ok := ctx.Deadline(); ok {
				remaining := time.Until(deadline).Milliseconds()
				if remaining < 1 {
					return printFollowObservation(c, o, request.ID, lastTask, context.DeadlineExceeded)
				}
				if remaining < poll.WaitMillis {
					poll.WaitMillis = remaining
				}
			}
			outgoing, _ = json.Marshal(poll)
		}
		envelope, status, exchangeErr := taskExchange(ctx, client, o, token, outgoing)
		if exchangeErr != nil {
			if follow {
				if ctx.Err() != nil {
					return printFollowObservation(c, o, request.ID, lastTask, ctx.Err())
				}
				return printFollowObservation(c, o, request.ID, lastTask, exchangeErr)
			}
			return printResult(c, o, nil, exchangeErr)
		}
		var e error
		if !envelope.OK {
			e = capability.NewFault(envelope.Code, envelope.Error, envelope.Hint, nil)
		} else if status != 200 && status != 202 {
			e = capability.NewFault("TASK_OUTCOME_UNKNOWN", "unexpected task response status", "Inspect the existing task; do not start a duplicate mutation.", nil)
		}
		if follow {
			if status == 401 || status == 403 {
				code := "AUTH_FAILED"
				if status == 403 {
					code = "PERMISSION_DENIED"
				}
				return printFollowObservation(c, o, request.ID, lastTask, capability.NewFault(code, "task observation was not authorized", "Check the gateway identity before observing the same task ID again.", nil))
			}
			snapshot, valid := followTaskSnapshot(envelope.Data, request.ID)
			if valid && lastTask != nil && snapshot["generation"] != lastTask["generation"] {
				return printFollowObservation(c, o, request.ID, lastTask, invalidTaskObservation())
			}
			if !envelope.OK && envelope.Code == "TASK_PENDING" {
				if status != 422 || !valid {
					return printFollowObservation(c, o, request.ID, lastTask, invalidTaskObservation())
				}
				lastTask = snapshot
				// Even a terminal snapshot can accompany TASK_PENDING when a
				// server poll timer wins a completion race; fetch its result
				// through the same wait ID rather than guessing the outcome.
				if err := taskFollowPause(ctx); err != nil {
					return printFollowObservation(c, o, request.ID, lastTask, err)
				}
				continue
			}
			if valid && terminalFollowState(snapshot["state"].(string)) {
				if e != nil {
					return printResult(c, o, envelope.Data, e)
				}
				attempted, _ := snapshot["invocation_attempted"].(bool)
				available, _ := snapshot["result_available"].(bool)
				if status == 200 && snapshot["state"] == "succeeded" && attempted && available {
					return printResult(c, o, envelope.Data, nil)
				}
				return printFollowObservation(c, o, request.ID, lastTask, invalidTaskObservation())
			}
			if e != nil {
				return printFollowObservation(c, o, request.ID, lastTask, e)
			}
			return printFollowObservation(c, o, request.ID, lastTask, invalidTaskObservation())
		}
		if e == nil && request.Action == "start" {
			data, ok := envelope.Data.(map[string]any)
			id, idOK := data["id"].(string)
			state, stateOK := data["state"].(string)
			number, numberOK := data["generation"].(json.Number)
			generation, parseErr := strconv.ParseUint(number.String(), 10, 64)
			if !ok || !idOK || !taskqueue.ValidID(id) || !stateOK || state != "queued" || !numberOK || parseErr != nil || generation == 0 {
				return printResult(c, o, nil, capability.NewFault("TASK_OUTCOME_UNKNOWN", "invalid task acceptance receipt", "Start may already have been accepted. Inspect upstream state; do not submit a duplicate mutation.", nil))
			}
			o.taskRecoveryID = id
			envelope.Data = map[string]any{"id": id, "state": state, "generation": generation}
		}
		return printResult(c, o, envelope.Data, e)
	}
}

func taskCommand(o *options) *cobra.Command {
	root := &cobra.Command{Use: "task", Short: "Start and observe background tasks",
		Long:    "Start a background worker without a server or port. Use --gateway to submit a task to a running server instead.",
		Example: "  skill-cli call demo.echo text=hello\n  skill-cli task start demo.echo text=hello\n  skill-cli task wait <task_id>"}
	var argsText, expected string
	var stringArgs []string
	start := &cobra.Command{Use: "start <provider.operation> [key=value ...]", Short: "Start one background call; no local port is needed",
		Example: "  skill-cli --conf providers.json task start demo.echo text=hello\n  skill-cli task status <task_id>", Args: cobra.MinimumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
			args, e := invocationArgs(c, a[1:], stringArgs, argsText, o.maxBytes)
			if e != nil {
				return e
			}
			o.invocationAttempted = true
			req := capability.Request{Action: "call", Target: a[0], Args: args, ExpectedContract: expected}
			return taskRPC(c, o, taskRequest{Action: "start", Request: &req})
		}}
	start.Flags().StringVar(&argsText, "args", "{}", "JSON object, @file or stdin marker")
	start.Flags().StringArrayVar(&stringArgs, "string", nil, "String key=value without type inference")
	start.Flags().StringVar(&expected, "expect-contract", "", "Require the existing plan contract digest at worker execution")
	root.AddCommand(start)
	var body string
	var queries, headers []string
	raw := &cobra.Command{Use: "start-request <provider> <method> </path>", Short: "Accept one background configured HTTP request", Args: cobra.ExactArgs(3), RunE: func(c *cobra.Command, a []string) error {
		req := capability.Request{Action: "request", Target: a[0], Method: a[1], Path: a[2], HTTPQuery: map[string][]string{}, Headers: map[string]string{}}
		if c.Flags().Changed("body") {
			b, e := readJSON(body, c.InOrStdin(), o.maxBytes)
			if e != nil {
				return e
			}
			req.Body = b
		}
		for _, item := range queries {
			k, v, ok := strings.Cut(item, "=")
			if !ok || k == "" {
				return capability.InvalidArgument("query must use key=value")
			}
			req.HTTPQuery[k] = append(req.HTTPQuery[k], v)
		}
		for _, item := range headers {
			k, v, ok := strings.Cut(item, "=")
			if !ok || k == "" {
				return capability.InvalidArgument("header must use Name=value")
			}
			k = http.CanonicalHeaderKey(k)
			if _, exists := req.Headers[k]; exists {
				return capability.InvalidArgument("duplicate header")
			}
			req.Headers[k] = v
		}
		o.invocationAttempted = true
		return taskRPC(c, o, taskRequest{Action: "start", Request: &req})
	}}
	raw.Flags().StringVar(&body, "body", "", "JSON body, @file or stdin marker")
	raw.Flags().StringArrayVar(&queries, "query", nil, "Query key=value")
	raw.Flags().StringArrayVar(&headers, "header", nil, "Non-credential header Name=value")
	root.AddCommand(raw)
	for _, action := range []string{"status", "cancel"} {
		action := action
		root.AddCommand(&cobra.Command{Use: action + " <id>", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error { return taskRPC(c, o, taskRequest{Action: action, ID: a[0]}) }})
	}
	var wait time.Duration
	var follow bool
	waitCommand := &cobra.Command{Use: "wait <id>", Short: "Wait briefly and explicitly retrieve terminal result or original tool error", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		if wait < time.Millisecond || wait > 30*time.Second {
			return capability.InvalidArgument("wait-timeout must be1ms to30s")
		}
		return taskRPCWithFollow(c, o, taskRequest{Action: "wait", ID: a[0], WaitMillis: wait.Milliseconds()}, follow)
	}}
	waitCommand.Flags().BoolVar(&follow, "follow", false, "Observe the same task until terminal under the total timeout; never starts or cancels work")
	waitCommand.Flags().DurationVar(&wait, "wait-timeout", 10*time.Second, "Bounded poll duration; timeout does not cancel the task")
	root.AddCommand(waitCommand)
	return root
}
