package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/capability"
)

func TestUpgradeVersionInputAndInstallOwnership(t *testing.T) {
	for _, input := range []string{"0.2.0", "v0.2.0"} {
		got, err := upgradeVersion([]string{input}, "")
		if err != nil || got != "v0.2.0" {
			t.Fatal(got, err)
		}
	}
	if _, err := upgradeVersion([]string{"0.2.0"}, "v0.3.0"); err == nil {
		t.Fatal("ambiguous target accepted")
	}
	for _, bad := range []string{"https://example.com/file", "../binary", "v0.2.0-beta.1", "v00.2.0"} {
		if _, err := upgradeVersion([]string{bad}, ""); err == nil {
			t.Fatal("invalid target accepted")
		}
	}
	if newer("v0.2.0", "0.2.0+local") {
		t.Fatal("build metadata treated as prerelease")
	}
	for _, tc := range []struct{ path, version, sum, distribution, want string }{
		{"/opt/homebrew/Cellar/skill-cli/1.0/bin/skill-cli", "", "", "", "homebrew"},
		{`C:\Users\test\scoop\apps\skill-cli\current\skill-cli.exe`, "", "", "", "scoop"},
		{"/home/user/go/bin/skill-cli", "v0.1.0", "h1:installed", "", "go"},
		{"/home/user/go/bin/skill-cli", "v0.0.0-20261201000000-abcdef123456", "h1:installed", "", "go"},
		{"/work/bin/skill-cli", "(devel)", "", "", "standalone"},
		{"/work/bin/skill-cli", "v0.1.0", "", "", "standalone"},
		{"/work/bin/skill-cli", "v0.1.0+dirty", "", "", "standalone"},
		{"/work/bin/skill-cli", "v0.0.0-20261201000000-abcdef123456", "", "", "standalone"},
		{"/work/bin/skill-cli", "v0.1.0", "h1:module", "standalone", "standalone"},
		{"/opt/homebrew/Cellar/skill-cli/1.0/bin/skill-cli", "v0.1.0", "h1:module", "standalone", "homebrew"},
		{`C:\Users\test\scoop\apps\skill-cli\current\skill-cli.exe`, "v0.1.0", "h1:module", "standalone", "scoop"},
		{"/work/bin/skill-cli", "v0.1.0", "h1:module", "other", "unknown"},
	} {
		if got := detectInstallMethod(tc.path, tc.version, tc.sum, tc.distribution); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	u := &updater{method: "go", current: "0.1.0"}
	info, err := u.run(context.Background(), "", false)
	code, _ := capability.ErrorDetails(err)
	if code != "UPDATE_MANAGED_INSTALL" || info["installed"] != false {
		t.Fatal(info, err)
	}
}

func TestUpgradeRejectsConflictAndRollsBack(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "owned-executable")
			os.WriteFile(target, []byte("original"), 0700)
			digest, _ := executableDigest(target)
			os.WriteFile(target, []byte("another updater installed this"), 0700)
			if _, err := installBinaryChecked(target, []byte("candidate"), platform, digest, nil); err == nil {
				t.Fatal("concurrent replacement overwritten")
			}
			os.WriteFile(target, []byte("original"), 0700)
			digest, _ = executableDigest(target)
			_, err := installBinaryChecked(target, []byte("candidate"), platform, digest, func(path string) error {
				if path == target {
					return errors.New("post-install probe failed")
				}
				return nil
			})
			code, _ := capability.ErrorDetails(err)
			got, _ := os.ReadFile(target)
			if code != "UPDATE_ROLLED_BACK" || string(got) != "original" {
				t.Fatal("rollback did not restore original", err)
			}
			lock := flock.New(target + ".update.lock")
			if ok, e := lock.TryLock(); e != nil || !ok {
				t.Fatal(e)
			}
			defer lock.Close()
			if _, err = installBinary(target, []byte("other"), platform); err == nil {
				t.Fatal("concurrent lock ignored")
			}
		})
	}
}

func TestUpgradeRealBinaryVerificationAndInstallation(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a disposable executable")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	code := `package main
import("fmt";"os")
func main(){if len(os.Args)>1 && os.Args[len(os.Args)-1]=="version" {fmt.Print("{\"ok\":true,\"data\":{\"version\":\"v0.2.0\"}}")}}
`
	os.WriteFile(source, []byte(code), 0600)
	candidate := filepath.Join(dir, "candidate")
	if runtime.GOOS == "windows" {
		candidate += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", candidate, source)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build candidate: %v %s", err, out)
	}
	binary, _ := os.ReadFile(candidate)
	if err := validateReleaseBinary(binary, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatal(err)
	}
	if err := validateReleaseBinary([]byte("not a program"), runtime.GOOS, runtime.GOARCH); err == nil {
		t.Fatal("invalid executable accepted")
	}
	if err := probeReleaseBinary(context.Background(), candidate, "v0.3.0"); err == nil {
		t.Fatal("wrong version accepted")
	}
	var srv *httptest.Server
	sum := sha256.Sum256(binary)
	asset := "skill-cli_" + runtime.GOOS + "_" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		asset += ".exe"
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.2.0", "assets": []map[string]string{{"name": asset, "browser_download_url": srv.URL + "/binary"}, {"name": "checksums.txt", "browser_download_url": srv.URL + "/checksums"}}})
		case "/checksums":
			fmt.Fprintf(w, "%x  %s\n", sum, asset)
		case "/binary":
			w.Write(binary)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	target := filepath.Join(dir, "installed")
	if runtime.GOOS == "windows" {
		target += ".exe"
	}
	os.WriteFile(target, []byte("original fixture"), 0700)
	u := &updater{client: srv.Client(), api: srv.URL, validateURL: func(string) error { return nil }, target: target, goos: runtime.GOOS, arch: runtime.GOARCH, current: "0.1.0-dev", validateBinary: validateReleaseBinary, probe: probeReleaseBinary}
	info, err := u.run(context.Background(), "", false)
	if err != nil || info["installed"] != true {
		t.Fatal(info, err)
	}
	if err = probeReleaseBinary(context.Background(), target, "v0.2.0"); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(info["backup"].(string))
	if err != nil || string(backup) != "original fixture" {
		t.Fatal("backup not preserved", err)
	}
	info, err = u.run(context.Background(), "", true)
	if err != nil || info["status"] != "update_available" {
		t.Fatal(info, err)
	}
	if strings.Contains(fmt.Sprint(info), "token") {
		t.Fatal("unexpected credential field")
	}
	// Upgrade a running copy, without replacing the user's executable.
	running := filepath.Join(dir, "running-updater")
	if runtime.GOOS == "windows" {
		running += ".exe"
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(running, self, 0700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(running, "-test.run=^TestUpgradeRunningProcessHelper$")
	child.Env = append(os.Environ(), "SKILL_CLI_UPGRADE_TEST_API="+srv.URL)
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("running replacement: %v %s", err, out)
	}
	var result map[string]any
	if json.Unmarshal(out, &result) != nil || result["installed"] != true {
		t.Fatal("running process did not install", string(out))
	}
	if err = probeReleaseBinary(context.Background(), running, "v0.2.0"); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeRunningProcessHelper(t *testing.T) {
	api := os.Getenv("SKILL_CLI_UPGRADE_TEST_API")
	if api == "" {
		return
	}
	target, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	u := &updater{client: &http.Client{}, api: api, validateURL: func(string) error { return nil }, target: target, goos: runtime.GOOS, arch: runtime.GOARCH, current: "0.1.0-dev", validateBinary: validateReleaseBinary, probe: probeReleaseBinary}
	info, err := u.run(context.Background(), "", false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	json.NewEncoder(os.Stdout).Encode(info)
	os.Exit(0)
}
