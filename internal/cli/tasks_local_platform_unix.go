//go:build unix

package cli

import (
	"os"
	"os/exec"
	"syscall"
)

func detachLocalTask(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func openLocalTaskFile(path string) (*os.File, error) {
	return os.Open(path)
}
