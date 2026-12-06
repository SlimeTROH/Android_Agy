//go:build !windows

package acp

import (
	"os/exec"
	"syscall"
)

func platformCommand(path string, args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

func childTree(cmd *exec.Cmd) (func(), error) {
	return func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }, nil
}
