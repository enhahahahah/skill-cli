package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/outputs"
	"github.com/wolvever/skill-cli/internal/taskqueue"
)

const (
	localTaskLifetime = 30 * time.Minute
	localTaskLaunch   = 5 * time.Second
	localTaskPoll     = 50 * time.Millisecond
	localTaskMetaMax  = 8192
)

type localTaskState struct {
	ID                    string    `json:"task_id"`
	State                 string    `json:"state"`
	Created               time.Time `json:"created_at"`
	Deadline              time.Time `json:"deadline"`
	InvocationAttempted   bool      `json:"invocation_attempted"`
	CancellationRequested bool      `json:"cancellation_requested,omitempty"`
	ResultAvailable       bool      `json:"result_available"`
	Code                  string    `json:"code,omitempty"`
}

type localTaskObservation struct {
	localTaskState
	Result json.RawMessage `json:"result,omitempty"`
}

type localTaskInput struct {
	ProfileID string             `json:"profile_id"`
	RequestID string             `json:"request_id"`
	Config    string             `json:"config,omitempty"`
	Proxy     string             `json:"proxy,omitempty"`
	NoProxy   string             `json:"no_proxy,omitempty"`
	Request   capability.Request `json:"request"`
}

func localTaskFault(code, message, hint string) error {
	return capability.NewFault(code, message, hint, nil)
}

func localTaskStorage() error {
	return localTaskFault("TASK_STORAGE_ERROR", "could not access private local task state", "Check the profile directory and inspect the original invocation before retrying it.")
}

func localTaskUnknown() error {
	return localTaskFault("TASK_OUTCOME_UNKNOWN", "the task may have reached the provider", "Check provider state before starting another invocation.")
}

func localTaskPath(o *options, id string) (string, error) {
	if id != "" && !taskqueue.ValidID(id) {
		return "", capability.InvalidArgument("invalid task ID")
	}
	dir, err := registryDir(o)
	if err != nil {
		return "", localTaskStorage()
	}
	return filepath.Abs(filepath.Join(dir, "tasks", id))
}

func localTaskDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return localTaskStorage()
	}
	return nil
}

func writeLocalTaskFile(path string, data []byte) error {
	f, err := outputs.NewAtomicFile(path, true)
	if err != nil {
		return localTaskStorage()
	}
	defer f.Abort()
	if _, err = f.Write(data); err != nil {
		return localTaskStorage()
	}
	if err = f.Commit(); err != nil {
		return localTaskStorage()
	}
	return nil
}

func saveLocalTaskState(dir string, state localTaskState) error {
	raw, err := json.Marshal(state)
	if err != nil || len(raw) > localTaskMetaMax {
		return localTaskStorage()
	}
	return writeLocalTaskFile(filepath.Join(dir, "state.json"), raw)
}

func readLocalTaskJSON(path string, limit int64, out any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return localTaskStorage()
	}
	f, err := openLocalTaskFile(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit || json.Unmarshal(raw, out) != nil {
		return localTaskStorage()
	}
	return nil
}

func loadLocalTaskState(dir, id string) (localTaskState, error) {
	var state localTaskState
	err := localTaskDir(filepath.Dir(dir))
	if err == nil {
		err = localTaskDir(dir)
	}
	if err == nil {
		err = readLocalTaskJSON(filepath.Join(dir, "state.json"), localTaskMetaMax, &state)
	}
	if errors.Is(err, os.ErrNotExist) {
		return state, localTaskFault("TASK_UNKNOWN", "task is unknown in the selected profile", "Use the original task ID and profile. Check provider state before repeating an invocation.")
	}
	if err != nil || state.ID != id || state.Created.IsZero() || !state.Deadline.After(state.Created) {
		return state, localTaskStorage()
	}
	return state, nil
}

func publishLocalTaskResult(dir string, state localTaskState, raw []byte) error {
	meta, err := json.Marshal(state)
	if err != nil || len(meta) > localTaskMetaMax {
		return localTaskStorage()
	}
	file, err := outputs.NewAtomicFile(filepath.Join(dir, "result.jsonl"), true)
	if err != nil {
		return localTaskStorage()
	}
	defer file.Abort()
	if _, err = file.Write(append(meta, '\n')); err != nil {
		return localTaskStorage()
	}
	if _, err = file.Write(raw); err != nil || file.Commit() != nil {
		return localTaskStorage()
	}
	return nil
}

// One atomic publication contains the terminal snapshot and result. State
// readers can recover the snapshot without loading the entire result.
func openLocalTaskResult(dir string, current localTaskState) (*os.File, *bufio.Reader, localTaskState, error) {
	var terminal localTaskState
	path := filepath.Join(dir, "result.jsonl")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, terminal, localTaskStorage()
	}
	file, err := openLocalTaskFile(path)
	if err != nil {
		return nil, nil, terminal, localTaskStorage()
	}
	reader := bufio.NewReaderSize(file, localTaskMetaMax+1)
	meta, err := reader.ReadSlice('\n')
	if err != nil || int64(len(meta)) >= info.Size() || json.Unmarshal(meta, &terminal) != nil ||
		!terminal.ResultAvailable || !terminal.InvocationAttempted || terminal.ID != current.ID ||
		!terminal.Created.Equal(current.Created) || !terminal.Deadline.Equal(current.Deadline) ||
		(terminal.State != "succeeded" && terminal.State != "failed" && terminal.State != "outcome_unknown") {
		_ = file.Close()
		return nil, nil, terminal, localTaskStorage()
	}
	return file, reader, terminal, nil
}

func localTaskPending(state string) bool { return state == "queued" || state == "running" }

func localTaskCancelled(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "cancel"))
	return err == nil
}

// The worker keeps an OS lock for its lifetime. A reader obtains the lock only
// after the worker exits. Reload the snapshot under the lock so a concurrent
// terminal publication cannot be mistaken for a worker failure.
func observeLocalTask(dir, id string) (localTaskState, error) {
	state, err := loadLocalTaskState(dir, id)
	if err != nil || !localTaskPending(state.State) {
		return state, err
	}
	lock, err := localWorkerLock(dir)
	if err != nil {
		return state, err
	}
	defer lock.Close()
	available, err := lock.TryLock()
	if err != nil {
		return state, localTaskStorage()
	}
	if available {
		state, err = loadLocalTaskState(dir, id)
		if err != nil || !localTaskPending(state.State) {
			return state, err
		}
		if state.InvocationAttempted {
			if file, _, terminal, resultErr := openLocalTaskResult(dir, state); resultErr == nil {
				_ = file.Close()
				return terminal, saveLocalTaskState(dir, terminal)
			}
			state.State, state.Code = "outcome_unknown", "TASK_OUTCOME_UNKNOWN"
		} else {
			state.State, state.Code = "failed", "TASK_WORKER_EXITED"
		}
		return state, saveLocalTaskState(dir, state)
	}
	state.CancellationRequested = localTaskCancelled(dir)
	return state, nil
}

func localWorkerLock(dir string) (*flock.Flock, error) {
	path := filepath.Join(dir, "worker.lock")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil, localTaskStorage()
	}
	return flock.New(path), nil
}

func localTaskRPC(c *cobra.Command, o *options, request taskRequest, follow bool, requestID string) error {
	o.invocationAttempted = false
	if request.Action == "start" {
		state, err := startLocalTask(c, o, request.Request, requestID)
		code, _ := capability.ErrorDetails(err)
		o.invocationAttempted = err == nil || code == "TASK_OUTCOME_UNKNOWN"
		o.taskRecoveryID = state.ID
		if state.ID == "" {
			return printResult(c, o, nil, err)
		}
		return printResult(c, o, state, err)
	}
	if !taskqueue.ValidID(request.ID) {
		return printResult(c, o, nil, capability.InvalidArgument("invalid task ID"))
	}
	dir, err := localTaskPath(o, request.ID)
	if err != nil {
		return printResult(c, o, nil, err)
	}
	state, err := observeLocalTask(dir, request.ID)
	o.invocationAttempted = state.InvocationAttempted
	if err != nil {
		return printResult(c, o, nil, err)
	}
	switch request.Action {
	case "status":
		return printResult(c, o, state, nil)
	case "cancel":
		if localTaskPending(state.State) {
			err = writeLocalTaskFile(filepath.Join(dir, "cancel"), nil)
			state.CancellationRequested = err == nil
		}
		return printResult(c, o, state, err)
	case "wait":
		wait := min(time.Duration(request.WaitMillis)*time.Millisecond, o.timeout)
		if follow {
			wait = o.timeout
		}
		return waitLocalTask(c, o, dir, state, wait)
	default:
		return capability.InvalidArgument("unknown local task action")
	}
}

func waitLocalTask(c *cobra.Command, o *options, dir string, state localTaskState, wait time.Duration) error {
	timer, tick := time.NewTimer(wait), time.NewTicker(localTaskPoll)
	defer timer.Stop()
	defer tick.Stop()
	for localTaskPending(state.State) {
		select {
		case <-c.Context().Done():
			return printResult(c, o, state, c.Context().Err())
		case <-timer.C:
			return printResult(c, o, state, nil)
		case <-tick.C:
			next, err := observeLocalTask(dir, state.ID)
			if err != nil {
				return printResult(c, o, state, err)
			}
			state = next
			o.invocationAttempted = state.InvocationAttempted
		}
	}
	if !state.ResultAvailable {
		if state.State == "outcome_unknown" {
			return printResult(c, o, state, localTaskUnknown())
		}
		err := localTaskFault(state.Code, "local task ended without a retained result", "Inspect task and provider state before repeating the request.")
		return printResult(c, o, state, err)
	}
	var envelope struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Code  string          `json:"code"`
		Error string          `json:"error"`
		Hint  string          `json:"hint"`
	}
	file, reader, _, err := openLocalTaskResult(dir, state)
	if err != nil {
		return printResult(c, o, state, localTaskFault("TASK_RESULT_UNAVAILABLE", "could not read the retained local task result", "Check the profile directory. Do not submit the operation again to recover the result."))
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, o.maxBytes+1))
	if err != nil || int64(len(raw)) > o.maxBytes || json.Unmarshal(raw, &envelope) != nil {
		return printResult(c, o, state, localTaskFault("TASK_RESULT_UNAVAILABLE", "could not read the retained local task result", "Check max-bytes and the profile directory. Do not submit the operation again to recover the result."))
	}
	observation := localTaskObservation{localTaskState: state, Result: envelope.Data}
	if state.State == "outcome_unknown" {
		return printResult(c, o, observation, localTaskUnknown())
	}
	if !envelope.OK {
		return printResult(c, o, observation, localTaskFault(envelope.Code, envelope.Error, envelope.Hint))
	}
	return printResult(c, o, observation, nil)
}

func startLocalTask(c *cobra.Command, o *options, request *capability.Request, requestID string) (localTaskState, error) {
	var state localTaskState
	if request == nil || (request.Action != "call" && request.Action != "request") {
		return state, capability.InvalidArgument("local task requires a call or request")
	}
	input := localTaskInput{ProfileID: o.profileID, RequestID: requestID, Proxy: o.proxy, NoProxy: o.noProxy, Request: *request}
	if o.configExplicit {
		input.Config = o.config
	}
	raw, err := json.Marshal(input)
	if err != nil || int64(len(raw)) > o.maxBytes {
		return state, capability.InvalidArgument("local task input exceeds max-bytes")
	}
	executable, err := os.Executable()
	if err != nil {
		return state, localTaskFault("TASK_START_FAILED", "could not resolve the worker executable", "Run the installed skill-cli binary.")
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return state, localTaskStorage()
	}
	id := "task_" + hex.EncodeToString(nonce[:16]) + "_" + hex.EncodeToString(nonce[16:])
	dir, err := localTaskPath(o, id)
	if err != nil {
		return state, err
	}
	parent := filepath.Dir(dir)
	if os.MkdirAll(parent, 0700) != nil || localTaskDir(parent) != nil || outputs.Private(parent, true) != nil ||
		os.Mkdir(dir, 0700) != nil || outputs.Private(dir, true) != nil {
		return state, localTaskStorage()
	}
	lifetime := localTaskLifetime
	if c.Flags().Changed("timeout") {
		lifetime = min(lifetime, o.timeout)
	}
	now := time.Now().UTC()
	state = localTaskState{ID: id, State: "queued", Created: now, Deadline: now.Add(lifetime)}
	if err = saveLocalTaskState(dir, state); err != nil {
		return state, err
	}
	if err = writeLocalTaskFile(filepath.Join(dir, "worker.lock"), nil); err != nil {
		return state, err
	}
	args := []string{"--profile", o.profile, "--max-bytes", strconv.FormatInt(o.maxBytes, 10),
		"--provider-timeout", o.providerTimeout.String(), "local-task-worker", id}
	cmd := exec.Command(executable, args...)
	detachLocalTask(cmd)
	childRead, parentWrite, err := os.Pipe()
	if err != nil {
		return state, localTaskStorage()
	}
	defer childRead.Close()
	defer parentWrite.Close()
	parentRead, childWrite, err := os.Pipe()
	if err != nil {
		return state, localTaskStorage()
	}
	defer parentRead.Close()
	defer childWrite.Close()
	cmd.Stdin, cmd.Stdout = childRead, childWrite
	if err = cmd.Start(); err != nil {
		return state, localTaskFault("TASK_START_FAILED", "could not launch the local task worker", "Check whether the execution environment permits detached child processes.")
	}
	defer cmd.Process.Release()
	_ = childRead.Close()
	_ = childWrite.Close()
	ready := make(chan error, 1)
	go func() {
		if _, err := parentWrite.Write(append(raw, '\n')); err != nil {
			ready <- err
			return
		}
		var ack string
		err := json.NewDecoder(io.LimitReader(parentRead, 64)).Decode(&ack)
		if err == nil && ack != "ready" {
			err = errors.New("unexpected worker acknowledgment")
		}
		ready <- err
	}()
	ctx, cancel := context.WithTimeout(c.Context(), min(localTaskLaunch, lifetime))
	defer cancel()
	select {
	case err = <-ready:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil || ctx.Err() != nil {
		_ = cmd.Process.Kill()
		return state, localTaskFault("TASK_START_FAILED", "the worker did not confirm startup", "The worker did not receive permission to invoke the operation. Check local process and profile access.")
	}
	// No business request can start until this bounded permit reaches the worker.
	if _, err = io.WriteString(parentWrite, "true\n"); err != nil {
		return state, localTaskUnknown()
	}
	return state, nil
}

func localTaskWorkerCommand(o *options) *cobra.Command {
	return &cobra.Command{Use: "local-task-worker <id>", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error { return runLocalTaskWorker(c, o, args[0]) }}
}

func runLocalTaskWorker(c *cobra.Command, o *options, id string) error {
	dir, err := localTaskPath(o, id)
	if err != nil {
		return err
	}
	state, err := loadLocalTaskState(dir, id)
	if err != nil || state.State != "queued" || !time.Now().Before(state.Deadline) {
		return localTaskStorage()
	}
	lock, err := localWorkerLock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	ok, err := lock.TryLock()
	if err != nil || !ok {
		return localTaskStorage()
	}
	// Re-check after acquiring the lock to avoid rerunning an existing record.
	state, err = loadLocalTaskState(dir, id)
	if err != nil || state.State != "queued" {
		return localTaskStorage()
	}
	ctx, cancel := context.WithDeadline(c.Context(), state.Deadline)
	defer cancel()
	startup := time.AfterFunc(min(localTaskLaunch, time.Until(state.Deadline)), func() { _ = os.Stdin.Close() })
	defer startup.Stop()
	var in localTaskInput
	dec := json.NewDecoder(io.LimitReader(c.InOrStdin(), o.maxBytes+8))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.ProfileID != o.profileID || (in.Request.Action != "call" && in.Request.Action != "request") {
		return capability.InvalidArgument("invalid local task input")
	}
	if err = setConfigSelection(o, in.Config, in.Config != ""); err != nil {
		return err
	}
	if err = hostutil.SetProxy(in.Proxy, in.NoProxy); err != nil {
		return capability.InvalidArgument(err.Error())
	}
	if _, err = fmt.Fprintln(c.OutOrStdout(), `"ready"`); err != nil {
		return localTaskStorage()
	}
	var dispatch bool
	if dec.Decode(&dispatch) != nil || !dispatch || ctx.Err() != nil {
		return nil
	}
	startup.Stop()
	if localTaskCancelled(dir) {
		state.State, state.Code, state.CancellationRequested = "cancelled", "CANCELLED", true
		return saveLocalTaskState(dir, state)
	}
	state.State, state.InvocationAttempted = "running", true
	if err = saveLocalTaskState(dir, state); err != nil {
		return err
	}
	go observeLocalCancellation(ctx, dir, cancel)
	ctx = hostutil.WithRequestID(ctx, in.RequestID)
	ctx = capability.WithArtifactDirectory(ctx, dir)
	data, err := executeBoundedLocalTask(ctx, o, in.Request)
	state.State = "succeeded"
	if err != nil {
		state.State = "failed"
		state.Code, _ = capability.ErrorDetails(err)
		poll, _ := data.(capability.ExecutionPollResult)
		if ctx.Err() != nil || uncertainLocalTask(state.Code, err) || (poll.State == "running" && poll.UpstreamTaskID != nil) {
			state.State, state.Code = "outcome_unknown", "TASK_OUTCOME_UNKNOWN"
		}
	}
	state.CancellationRequested = localTaskCancelled(dir)
	raw := capability.Encode(data, err)
	state.ResultAvailable = true
	if int64(len(raw)) > o.maxBytes || publishLocalTaskResult(dir, state, raw) != nil {
		state.ResultAvailable = false
		if state.State == "succeeded" {
			state.Code = "TASK_RESULT_UNAVAILABLE"
		}
	}
	return saveLocalTaskState(dir, state)
}

func executeBoundedLocalTask(ctx context.Context, o *options, request capability.Request) (any, error) {
	type reply struct {
		data any
		err  error
	}
	done := make(chan reply, 1)
	go func() {
		data, err := executeLocal(ctx, o, request)
		done <- reply{data, err}
	}()
	select {
	case result := <-done:
		return result.data, result.err
	case <-ctx.Done():
		// Give the transport a short window to return recovery information.
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case result := <-done:
			return result.data, result.err
		case <-timer.C:
			return nil, ctx.Err()
		}
	}
}

func uncertainLocalTask(code string, err error) bool {
	switch code {
	case "CONNECTION_LOST", "PROVIDER_UNAVAILABLE", "RUNTIME_CLOSED", "TIMEOUT", "CANCELLED", "RESPONSE_TOO_LARGE",
		"TRANSFER_OUTCOME_UNKNOWN", "OUTCOME_UNKNOWN", "EXECUTION_OUTCOME_UNKNOWN", "POLL_ARGUMENT_INVALID", "POLL_RESPONSE_INVALID",
		"STREAM_STARTUP_TIMEOUT", "STREAM_IDLE_TIMEOUT", "STREAM_INTERRUPTED", "STREAM_INVALID_EVENT", "STREAM_INCOMPLETE",
		"STREAM_CONTENT_TYPE_MISMATCH", "STREAM_WRITE_ERROR", "STREAM_EVENT_TOO_LARGE":
		return true
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
}

func observeLocalCancellation(ctx context.Context, dir string, cancel context.CancelFunc) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if localTaskCancelled(dir) {
				cancel()
				return
			}
		}
	}
}
