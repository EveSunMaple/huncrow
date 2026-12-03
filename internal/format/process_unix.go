//go:build unix

package format

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func localCommand(ctx context.Context, target commandTarget, args []string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = target.env
	return cmd, nil
}

func runProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	err := cmd.Run()
	if cmd.Process != nil {
		// The leader can exit while descendants still hold pipes or run in
		// the background. Darwin can report EPERM for a reaped leader.
		if cleanupErr := cmd.Cancel(); cleanupErr != nil &&
			!errors.Is(cleanupErr, os.ErrProcessDone) && !errors.Is(cleanupErr, syscall.EPERM) {
			return errors.Join(err, cleanupErr)
		}
	}
	return err
}
