package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

func TestLocalConfigFailure(t *testing.T) {
	for _, cause := range []error{os.ErrPermission, syscall.ENOSPC} {
		pathErr := &os.PathError{Op: "write", Path: "settings.json", Err: cause}
		err := localConfigFailure("cannot save client settings", configWriteHint, pathErr)
		code, hint := capability.ErrorDetails(err)
		if code != "CONFIG_ERROR" || !strings.Contains(hint, "SKILL_CLI_HOME") || !errors.Is(err, cause) || !strings.Contains(err.Error(), pathErr.Error()) {
			t.Fatalf("%s: %v (%s)", code, err, hint)
		}
	}
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded, capability.InvalidArgument("bad digest")} {
		if got := localConfigFailure("save", configWriteHint, err); got != err {
			t.Fatalf("changed %v to %v", err, got)
		}
	}
}

func TestLocalConfigSettingsErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"unexpected":"private-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := profileRun(t, testStore{}, "list")
	code, hint := capability.ErrorDetails(err)
	if code != "CONFIG_ERROR" || !strings.Contains(hint, "settings.json") || !strings.Contains(err.Error(), `json: unknown field "unexpected"`) || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("%s: %v (%s)", code, err, hint)
	}
	home = filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(home, []byte("blocker"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SKILL_CLI_HOME", home)
	err = editSettingsDocument(func(*settingsDocument) error { return nil })
	code, hint = capability.ErrorDetails(err)
	var pathErr *os.PathError
	if code != "CONFIG_ERROR" || !errors.As(err, &pathErr) || !strings.Contains(err.Error(), "cannot create settings directory:") || !strings.Contains(err.Error(), pathErr.Error()) || !strings.Contains(hint, "SKILL_CLI_HOME") {
		t.Fatalf("%s: %v (%s)", code, err, hint)
	}
}

func TestLocalConfigSpecImportAndUpdate(t *testing.T) {
	for _, source := range []string{musicConfPath, "/api/v1/providers/music/openapi"} {
		t.Run(source, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("SKILL_CLI_HOME", home)
			f := newConfFixture(t)
			args := []string{"import", f.srv.URL + source, "--name", "demo"}
			specs := filepath.Join(home, "profiles", "default", "specs")
			if err := os.MkdirAll(filepath.Dir(specs), 0700); err != nil {
				t.Fatal(err)
			}
			// A regular file blocks MkdirAll even when tests run as root.
			block := func() {
				t.Helper()
				if err := os.WriteFile(specs, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			block()
			_, err := profileRun(t, testStore{}, args...)
			var pathErr *os.PathError
			code, hint := capability.ErrorDetails(err)
			if code != "CONFIG_ERROR" || !errors.As(err, &pathErr) || !strings.Contains(err.Error(), pathErr.Error()) || !strings.Contains(err.Error(), "could not save validated specification for provider") || !strings.Contains(hint, "SKILL_CLI_HOME") {
				t.Fatalf("%s: %v (%s)", code, err, hint)
			}
			if err := os.Remove(specs); err != nil {
				t.Fatal(err)
			}
			registryRun(t, true, args...)
			if err := os.Rename(specs, specs+".old"); err != nil {
				t.Fatal(err)
			}
			block()
			out := registryRun(t, false, "update", "demo", "--force")
			requireConfText(t, out, `"code":"UPDATE_FAILED"`, `"code":"CONFIG_ERROR"`, `"state":"failed"`, "could not save validated specification for provider", "specs:")
		})
	}
}

func TestLocalConfigStageAndRemoteErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(file, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := fetchBundleSpec(context.Background(), 1024, "demo", capability.ProviderConfig{Spec: file}, "", file, bundleSpec{}, true)
	code, hint := capability.ErrorDetails(err)
	if code != "CONFIG_ERROR" || hint != configTempHint || !strings.Contains(err.Error(), "cannot stage specification for provider demo") {
		t.Fatalf("%s: %v (%s)", code, err, hint)
	}
	// A socket error can contain a syscall error too; do not expose it.
	remote := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("private-sentinel", syscall.ECONNREFUSED)}
	err = bundleProviderFailure("spec download or verification failed", "demo", remote)
	var result capability.Envelope
	if e := json.Unmarshal(capability.Encode(nil, err), &result); e != nil || result.Code != "PROVIDER_UNAVAILABLE" || strings.Contains(result.Error, "private-sentinel") {
		t.Fatalf("remote error: %+v (%v)", result, e)
	}
}
