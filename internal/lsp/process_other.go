//go:build unix

package lsp

import (
	"errors"
	"os/exec"
	"syscall"
)

// hideConsole is unnecessary where console programs do not open windows.
func hideConsole(*exec.Cmd) {}

func startProcessGroup(cmd *exec.Cmd) (func() error, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		// ESRCH: the group is gone. EPERM: macOS reports it for a group
		// whose only member is the already reaped leader.
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
			return nil
		}
		return err
	}, nil
}
