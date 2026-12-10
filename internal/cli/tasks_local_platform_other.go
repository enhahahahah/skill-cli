//go:build !unix && !windows

package cli

import (
	"os"
	"os/exec"
)

func detachLocalTask(cmd *exec.Cmd) {}

func openLocalTaskFile(path string) (*os.File, error) {
	return os.Open(path)
}
