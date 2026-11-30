package credentials

import (
	"context"
	"errors"
	"fmt"
	"github.com/zalando/go-keyring"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryStore struct {
	mu     sync.Mutex
	values map[string]string
	err    error
}

func (s *memoryStore) Get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return "", s.err
	}
	v, ok := s.values[name]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}
func (s *memoryStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[name] = value
	return nil
}
func (s *memoryStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[name]; !ok {
		return keyring.ErrNotFound
	}
	delete(s.values, name)
	return nil
}
func TestCredentialLifecycleAndRedaction(t *testing.T) {
	store := &memoryStore{values: map[string]string{}}
	r := New(map[string]Definition{"work": {Source: "keyring"}}, store)
	if err := r.Set("work", "fake-token\r\n", false); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Resolve(context.Background(), "work"); err != nil || got != "fake-token" {
		t.Fatal("stored value changed", err)
	}
	if err := r.Set("work", "replacement", false); err == nil {
		t.Fatal("accidental replacement allowed")
	}
	if got, _ := store.Get("work"); got != "fake-token" {
		t.Fatal("original replaced")
	}
	if err := r.Set("work", "replacement", true); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Resolve(context.Background(), "work"); err != nil || got != "replacement" {
		t.Fatal("rotation not observed", err)
	}
	if item := r.Status(context.Background(), "work", false); item.State != "ready" {
		t.Fatal(item)
	}
	if err := r.Delete("work"); err != nil {
		t.Fatal(err)
	}
	if item := r.Status(context.Background(), "work", false); item.Code != "CREDENTIAL_NOT_FOUND" {
		t.Fatal(item)
	}
	store.err = errors.New("backend contains fake-secret-sentinel")
	for _, err := range []error{r.Set("work", "value", true), r.Delete("work")} {
		if err == nil || strings.Contains(err.Error(), "fake-secret-sentinel") {
			t.Fatal("backend error not redacted")
		}
	}
	if _, err := r.Resolve(context.Background(), "work"); err == nil || strings.Contains(err.Error(), "fake-secret-sentinel") {
		t.Fatal("resolve error not redacted")
	}
}
func TestSourcesAndInputBounds(t *testing.T) {
	t.Setenv("SKILL_CLI_UNIT_SECRET", "env-token")
	r := New(map[string]Definition{"work": {Source: "env", Env: "SKILL_CLI_UNIT_SECRET"}}, nil)
	if got, err := r.Resolve(context.Background(), "work"); err != nil || got != "env-token" {
		t.Fatal("env failed", err)
	}
	t.Setenv("SKILL_CLI_UNIT_SECRET", "rotated")
	if got, _ := r.Resolve(context.Background(), "work"); got != "rotated" {
		t.Fatal("rotation cached")
	}
	for _, input := range []string{"", "\n", "one\ntwo", "one\r\ntwo", "one\x00two", "one\ttwo", strings.Repeat("x", MaxSecretBytes+1), string([]byte{0xff})} {
		if _, err := Normalize(input); err == nil {
			t.Fatal("invalid secret accepted")
		}
	}
	for _, d := range []Definition{{Source: "plain"}, {Source: "keyring", Env: "SECRET"}, {Source: "env", Env: "bad-name"}, {Source: "env", Env: "TOKEN", Command: []string{"echo"}}, {Source: "command"}, {Source: "command", Command: []string{""}}} {
		if Validate("test", d) == nil {
			t.Fatal("invalid definition accepted")
		}
	}
	for _, name := range []string{"", "../other", " bad", strings.Repeat("x", 129)} {
		if Validate(name, Definition{Source: "keyring"}) == nil {
			t.Fatal("invalid alias accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Resolve(ctx, "work"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := (OSStore{}).Set("test", strings.Repeat("x", 2561)); !errors.Is(err, keyring.ErrSetDataTooBig) {
		t.Fatal("OS bound not enforced")
	}
}
func TestCredentialCommandHelper(t *testing.T) {
	if os.Getenv("SKILL_CLI_CREDENTIAL_HELPER") != "1" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	switch mode {
	case "success":
		fmt.Print(os.Getenv("SKILL_CLI_UNIT_SECRET") + "\r\n")
	case "fail":
		fmt.Fprint(os.Stderr, os.Getenv("SKILL_CLI_UNIT_SECRET"))
		os.Exit(7)
	case "large":
		fmt.Print(strings.Repeat("x", MaxSecretBytes+3))
	case "slow":
		time.Sleep(time.Second)
	case "invalid":
		fmt.Print("bad\nheader")
	}
	os.Exit(0)
}
func TestCommandResolutionBoundsAndDiagnostics(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SKILL_CLI_CREDENTIAL_HELPER", "1")
	t.Setenv("SKILL_CLI_UNIT_SECRET", "fake-secret-sentinel")
	for _, mode := range []string{"success", "fail", "large", "slow", "invalid"} {
		r := New(map[string]Definition{"work": {Source: "command", Command: []string{binary, "-test.run=^TestCredentialCommandHelper$", "--", mode}}}, nil)
		if item := r.Status(context.Background(), "work", false); item.State != "unchecked" {
			t.Fatal(item)
		}
		timeout := 3 * time.Second
		if mode == "slow" {
			timeout = 50 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		value, err := r.Resolve(ctx, "work")
		cancel()
		if mode == "success" {
			if err != nil || value != "fake-secret-sentinel" {
				t.Fatal("command not resolved", err)
			}
		} else {
			if err == nil {
				t.Fatal("bad command accepted", mode)
			}
			if strings.Contains(err.Error(), "fake-secret-sentinel") {
				t.Fatal("stderr leaked")
			}
		}
	}
}
