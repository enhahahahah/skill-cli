// Package credentials resolves operator-configured secret references. It never
// stores secrets in project files or returns backend output in errors.
package credentials

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
)

const Service = "skill-cli"
const MaxSecretBytes = 64 << 10

// MaxStoredBytes bounds every stored item, in the OS keyring and in the file
// store alike, so behavior does not depend on the selected backend.
const MaxStoredBytes = 2560

type Definition struct {
	Source  string   `json:"source"`
	Env     string   `json:"env,omitempty"`
	Command []string `json:"command,omitempty"`
}

type Error struct{ Code, Message, Hint string }

func (e *Error) Error() string                 { return e.Message }
func failure(code, message, hint string) error { return &Error{code, message, hint} }

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var validEnv = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ValidName(name string) bool { return validName.MatchString(name) }
func ValidEnv(name string) bool  { return validEnv.MatchString(name) }
func Validate(name string, d Definition) error {
	if !ValidName(name) {
		return failure("CONFIG_ERROR", "invalid credential name", "Use 1-128 letters, digits, dots, underscores or hyphens; start with a letter or digit.")
	}
	switch d.Source {
	case "keyring":
		if d.Env != "" || len(d.Command) > 0 {
			return failure("CONFIG_ERROR", "keyring credentials do not accept env or command", "Choose exactly one credential source.")
		}
	case "env":
		if !ValidEnv(d.Env) || len(d.Command) > 0 {
			return failure("CONFIG_ERROR", "env credentials require an environment variable name only", "Set source=env and env=VARIABLE_NAME.")
		}
	case "command":
		if len(d.Command) == 0 || d.Command[0] == "" || d.Env != "" {
			return failure("CONFIG_ERROR", "command credentials require an executable argument array only", "Set source=command and command=[executable,args...]; no shell is added.")
		}
	default:
		return failure("CONFIG_ERROR", "unknown credential source", "Use keyring, env or command.")
	}
	return nil
}

// Store is scoped to this application's namespace. No bulk deletion or secret
// enumeration is exposed by the CLI.
type Store interface {
	Get(string) (string, error)
	Set(string, string) error
	Delete(string) error
}
type OSStore struct{}

func (OSStore) Get(name string) (string, error) { return keyring.Get(Service, name) }
func (OSStore) Set(name, value string) error {
	// Keep items portable and below macOS security's interactive command limit.
	if len(value) > MaxStoredBytes {
		return keyring.ErrSetDataTooBig
	}
	return keyring.Set(Service, name, value)
}
func (OSStore) Delete(name string) error { return keyring.Delete(Service, name) }

func backendError(err error) error {
	var own *Error
	if errors.As(err, &own) {
		return err
	}
	if errors.Is(err, keyring.ErrNotFound) {
		return failure("CREDENTIAL_NOT_FOUND", "credential not found in the secret store", "Store it with skill-cli auth set NAME --stdin, or use an env/command source on a headless host. If the secret is in the OS keyring, run skill-cli config secret-store keyring.")
	}
	if errors.Is(err, keyring.ErrSetDataTooBig) {
		return failure("INVALID_ARGUMENT", "credential exceeds the stored item limit", "Stored tokens are limited to 2560 bytes for portability; use an env or command source for larger values.")
	}
	return failure("CREDENTIAL_STORE_UNAVAILABLE", "OS credential store is unavailable or locked", "Unlock the OS keyring, or configure an env/command source; no plaintext fallback is used.")
}

// Normalize permits a trailing line ending from stdin or a secret manager, but
// rejects controls before any value reaches HTTP headers or child environments.
func Normalize(value string) (string, error) {
	value = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
	if len(value) == 0 || strings.TrimSpace(value) == "" || len(value) > MaxSecretBytes || !utf8.ValidString(value) {
		return "", failure("INVALID_ARGUMENT", "credential must be nonempty UTF-8 text within 64 KiB", "Pass a single token through stdin or --from-env; do not pass secrets in command arguments.")
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return "", failure("INVALID_ARGUMENT", "credential contains control characters", "Pass a single-line token without embedded newlines or control characters.")
		}
	}
	return value, nil
}

type Resolver struct {
	Definitions map[string]Definition
	store       Store
}

func New(defs map[string]Definition, store Store) *Resolver {
	if store == nil {
		store = DefaultStore()
	}
	return &Resolver{defs, store}
}

// StoreBackend shares the trusted host's configured secret store with the separate
// OAuth session manager. It never exports credentials through CLI or gateway.
func (r *Resolver) StoreBackend() Store { return r.store }
func (r *Resolver) Resolve(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	d, ok := r.Definitions[name]
	if !ok {
		return "", failure("CONFIG_ERROR", "unknown credential reference", "Declare this name in the config credentials object.")
	}
	if err := Validate(name, d); err != nil {
		return "", err
	}
	var value string
	var err error
	switch d.Source {
	case "env":
		value = os.Getenv(d.Env)
		if value == "" {
			return "", failure("AUTH_FAILED", "credential environment variable is unset or empty", "Set the named environment variable in the trusted host, then run auth status --check.")
		}
	case "keyring":
		value, err = r.store.Get(name)
		if err != nil {
			return "", backendError(err)
		}
	case "command":
		child, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(child, d.Command[0], d.Command[1:]...)
		cmd.WaitDelay = time.Second
		output := &boundedOutput{limit: MaxSecretBytes + 2}
		cmd.Stdout = output
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", failure("CREDENTIAL_UNAVAILABLE", "credential command failed, timed out or exceeded its output limit", "Check the configured secret-manager command in the trusted host; command output is deliberately omitted.")
		}
		value = output.text.String()
	}
	value, err = Normalize(value)
	if err != nil {
		return "", failure("AUTH_FAILED", "credential source returned an empty or invalid token", "Check the configured source; no token value is included in diagnostics.")
	}
	return value, nil
}

type boundedOutput struct {
	text  strings.Builder
	limit int
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.text.Len() {
		return 0, errors.New("credential output too large")
	}
	return w.text.Write(p)
}

func (r *Resolver) Set(name, value string, replace bool) error {
	if !ValidName(name) {
		return failure("INVALID_ARGUMENT", "invalid credential name", "Use a simple credential alias, without spaces or slashes.")
	}
	value, err := Normalize(value)
	if err != nil {
		return err
	}
	_, err = r.store.Get(name)
	if err == nil && !replace {
		return failure("CREDENTIAL_EXISTS", "credential already exists", "Use --replace for an intentional token rotation.")
	}
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return backendError(err)
	}
	if err := r.store.Set(name, value); err != nil {
		return backendError(err)
	}
	return nil
}
func (r *Resolver) Delete(name string) error {
	if !ValidName(name) {
		return failure("INVALID_ARGUMENT", "invalid credential name", "Supply an exact named credential alias.")
	}
	if err := r.store.Delete(name); err != nil {
		return backendError(err)
	}
	return nil
}

type Status struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	State  string `json:"state"`
	Code   string `json:"code,omitempty"`
}

func (r *Resolver) Status(ctx context.Context, name string, checkCommand bool) Status {
	d, ok := r.Definitions[name]
	if !ok {
		d = Definition{Source: "keyring"}
	}
	status := Status{Name: name, Source: d.Source, State: "ready"}
	if d.Source == "command" && !checkCommand {
		status.State = "unchecked"
		return status
	}
	resolver := r
	if !ok {
		resolver = New(map[string]Definition{name: d}, r.store)
	}
	if _, err := resolver.Resolve(ctx, name); err != nil {
		status.State = "unavailable"
		status.Code = "AUTH_FAILED"
		var fault *Error
		if errors.As(err, &fault) {
			status.Code = fault.Code
		}
	}
	return status
}
