package cli

import (
	"bytes"
	"context"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/wolvever/skill-cli/internal/capability"
)

func validateReleaseBinary(data []byte, goos, arch string) error {
	valid := false
	switch goos {
	case "linux":
		f, err := elf.NewFile(bytes.NewReader(data))
		if err == nil {
			defer f.Close()
			valid = (arch == "amd64" && f.Machine == elf.EM_X86_64) || (arch == "arm64" && f.Machine == elf.EM_AARCH64)
		}
	case "darwin":
		f, err := macho.NewFile(bytes.NewReader(data))
		if err == nil {
			defer f.Close()
			valid = (arch == "amd64" && f.Cpu == macho.CpuAmd64) || (arch == "arm64" && f.Cpu == macho.CpuArm64)
		}
	case "windows":
		f, err := pe.NewFile(bytes.NewReader(data))
		if err == nil {
			defer f.Close()
			valid = (arch == "amd64" && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64) || (arch == "arm64" && f.Machine == pe.IMAGE_FILE_MACHINE_ARM64)
		}
	}
	if !valid {
		return capability.NewFault("UPDATE_INVALID_BINARY", "release binary does not match this platform", "The installed executable was not modified. Check the release OS and architecture.", nil)
	}
	return nil
}

type updateProbeOutput struct{ data bytes.Buffer }

func (b *updateProbeOutput) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 16<<10 {
		return 0, errors.New("version probe output exceeded limit")
	}
	return b.data.Write(p)
}

// Execute only the verified candidate's read-only version command. Output is
// bounded and never echoed on failure. This tests actual startup, not just bytes.
func probeReleaseBinary(ctx context.Context, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--proxy=", "--no-proxy=", "version")
	cmd.WaitDelay = time.Second
	var out updateProbeOutput
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	bad := func() error {
		return capability.NewFault("UPDATE_VERIFICATION_FAILED", "new executable failed its version/startup check", "Check platform compatibility and the release binary; installation is aborted or rolled back.", nil)
	}
	if cmd.Run() != nil {
		return bad()
	}
	var result struct {
		OK   bool `json:"ok"`
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	d := json.NewDecoder(bytes.NewReader(out.data.Bytes()))
	if d.Decode(&result) != nil || d.Decode(new(any)) != io.EOF || !result.OK || strings.TrimPrefix(result.Data.Version, "v") != strings.TrimPrefix(version, "v") {
		return bad()
	}
	return nil
}
