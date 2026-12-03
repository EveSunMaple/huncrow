//go:build unix

package format

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunWSLGuestStdinAndArgs(t *testing.T) {
	for _, shell := range []string{"/bin/sh", "/bin/dash"} {
		t.Run(shell, func(t *testing.T) {
			requireWSLGuestShell(t, shell)
			job := formatterTestJob(t, "echo")
			lease := formatterTestLease(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			args := append([]string{"/usr/bin/env", "--", "HUNCROW_FORMAT_VALUE=some args ' & 家"}, job.Formatter.Command...)
			cmd := formatterGuestCommand(ctx, shell, lease, args)
			cmd.Dir, cmd.Env = job.Workspace, job.Env
			cmd.Stdin = strings.NewReader(job.Text)
			got, err := cmd.Output()
			if err != nil || string(got) != "some args ' & 家:"+job.Text {
				t.Fatalf("guest output = %q, %v", got, err)
			}
			if err := awaitWSLExit(lease); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRunWSLGuestLeasedCancellation(t *testing.T) {
	for _, shell := range []string{"/bin/sh", "/bin/dash"} {
		t.Run(shell, func(t *testing.T) {
			requireWSLGuestShell(t, shell)
			ready := filepath.Join(t.TempDir(), "ready")
			action := "wait-child"
			if _, err := os.Stat("/usr/bin/setsid"); err == nil {
				action = "start-child" // exercise group cleanup when available
			}
			job := formatterTestJob(t, action, ready)
			lease := formatterTestLease(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := formatterGuestCommand(ctx, shell, lease, job.Formatter.Command)
			cmd.Env = job.Env
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if ctx.Err() != nil {
					_ = cmd.Wait()
					t.Fatal("WSL formatter never started")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := os.Remove(lease); err != nil {
				t.Fatal(err)
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 125 {
				t.Fatalf("guest exit = %v", err)
			}
			if err := awaitWSLExit(lease); err != nil {
				t.Fatal(err)
			}
			checkFormatterChildStopped(t, ready)
		})
	}
}

func TestRunWSLGuestWithCanceledLease(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	job := formatterTestJob(t, "wait-child", ready)
	cmd := formatterGuestCommand(t.Context(), "/bin/sh", filepath.Join(t.TempDir(), "no-lease"), job.Formatter.Command)
	cmd.Env = job.Env
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 125 {
		t.Fatalf("guest exit = %v", err)
	}
	if _, err := os.Stat(ready); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guest started after lease was canceled: %v", err)
	}
}

func formatterTestLease(t *testing.T) string {
	t.Helper()
	lease := filepath.Join(t.TempDir(), "guest lease")
	if err := os.WriteFile(lease, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return lease
}

func formatterGuestCommand(ctx context.Context, shell, lease string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", wslLogin, "_", shell, "-c", wslSupervise, "_", lease}, args...)...)
}

func requireWSLGuestShell(t *testing.T, shell string) {
	t.Helper()
	if _, err := os.Stat(shell); errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is unavailable", shell)
	} else if err != nil {
		t.Fatal(err)
	}
}
