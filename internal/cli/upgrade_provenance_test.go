package cli

import (
	"archive/zip"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func provenanceGo(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
}
func provenanceVersion(t *testing.T, binary string) map[string]string {
	t.Helper()
	cmd := exec.Command(binary, "version")
	cmd.Env = append(os.Environ(), "SKILL_CLI_HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("version: %v %s", err, out)
	}
	var envelope struct {
		OK   bool              `json:"ok"`
		Data map[string]string `json:"data"`
	}
	if json.Unmarshal(out, &envelope) != nil || !envelope.OK {
		t.Fatalf("version envelope: %s", out)
	}
	return envelope.Data
}

func TestActualSourceAndReleaseBuildProvenance(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles actual CLI artifacts")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
	}
	source := filepath.Join(t.TempDir(), "skill-cli"+extension)
	provenanceGo(t, root, []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off"}, "build", "-o", source, "./cmd/skill-cli")
	meta, err := buildinfo.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Main.Sum != "" {
		t.Fatalf("local source build unexpectedly has checksum: %#v", meta.Main)
	}
	if got := provenanceVersion(t, source); got["installation_method"] != "standalone" || got["distribution"] != "" {
		t.Fatal(got)
	}
	release := filepath.Join(t.TempDir(), "skill-cli"+extension)
	const linker = "-X github.com/wolvever/skill-cli/internal/cli.Version=0.99.0 -X github.com/wolvever/skill-cli/internal/cli.buildDistribution=standalone"
	provenanceGo(t, root, []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off"}, "build", "-ldflags", linker, "-o", release, "./cmd/skill-cli")
	if got := provenanceVersion(t, release); got["installation_method"] != "standalone" || got["distribution"] != "standalone" || got["version"] != "0.99.0" {
		t.Fatal(got)
	}
}

func TestActualVersionedGoInstallProvenance(t *testing.T) {
	if testing.Short() {
		t.Skip("installs local offline module fixture")
	}
	// The fixture compiles the exact production detector/ReadBuildInfo source,
	// with a tiny stdlib-only entrypoint. A fresh module cache + file GOPROXY
	// ensures this is a genuine versioned go install without network access.
	detector, err := os.ReadFile("upgrade_installation.go")
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/wolvever/skill-cli"
	const version = "v0.99.1"
	fixture := map[string]string{
		"go.mod":                               "module " + module + "\n\ngo 1.25.0\n",
		"internal/cli/upgrade_installation.go": string(detector),
		"internal/cli/probe.go": `package cli
import "os"
var Version="0.1.0-dev"
func Probe()map[string]string{p,_:=os.Executable();v,s:=buildModuleIdentity();return map[string]string{"version":effectiveVersion(),"installation_method":detectInstallMethod(p,v,s,buildDistribution),"module_sum":s}}
`,
		"cmd/skill-cli/main.go": `package main
import("encoding/json";"os";"github.com/wolvever/skill-cli/internal/cli")
func main(){_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok":true,"data":cli.Probe()})}
`,
	}
	proxy := t.TempDir()
	folder := filepath.Join(proxy, filepath.FromSlash(module), "@v")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(version+".mod", fixture["go.mod"])
	write(version+".info", fmt.Sprintf(`{"Version":%q,"Time":"2026-01-01T00:00:00Z"}`, version))
	write("list", version+"\n")
	archive, err := os.Create(filepath.Join(folder, version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(archive)
	for name, value := range fixture {
		entry, err := writer.Create(module + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(proxy)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	proxyURL := (&url.URL{Scheme: "file", Path: slash}).String()
	bin := t.TempDir()
	env := []string{"GOPROXY=" + proxyURL, "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-modcacherw", "GOBIN=" + bin, "GOMODCACHE=" + t.TempDir(), "GOPRIVATE=", "GONOPROXY=", "GONOSUMDB="}
	provenanceGo(t, t.TempDir(), env, "install", module+"/cmd/skill-cli@"+version)
	executable := filepath.Join(bin, "skill-cli")
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	meta, err := buildinfo.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Main.Version != version || !strings.HasPrefix(meta.Main.Sum, "h1:") {
		t.Fatalf("not a versioned module install: %#v", meta.Main)
	}
	got := provenanceVersion(t, executable)
	if got["installation_method"] != "go" || got["version"] != version || got["module_sum"] != meta.Main.Sum {
		t.Fatal(got)
	}
}
