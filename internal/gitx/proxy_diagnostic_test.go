package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

const (
	testGitDiagnosticText = "HUNCROW_GITX_TEST_DIAGNOSTIC_TEXT"
	testGitDiagnosticMode = "HUNCROW_GITX_TEST_DIAGNOSTIC_MODE"
)

func TestGitProxyDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name, password, input, stderr string
		progress                      []string
	}{
		{
			name: "fragment at end of middle line", password: testProxyPassword,
			input:    "connecting\r\nfatal: Authentication failed " + testProxyPassword[:8] + "\rreason: " + testProxyPassword,
			stderr:   "connecting\r\n[redacted]\rreason: [redacted]",
			progress: []string{"connecting", "[redacted]", "reason: [redacted]"},
		},
		{
			name: "multiline password", password: "fake-left\rfake-middle\nfake-right",
			input:    "fatal: Authentication failed fake-left\rfake-middle\nfake-right",
			stderr:   "[redacted]\r[redacted]\n[redacted]",
			progress: []string{"[redacted]", "[redacted]", "[redacted]"},
		},
		{
			name:  "direct command reaches EOF",
			input: "remote refused request", stderr: "remote refused request",
			progress: []string{"remote refused request"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, callback := range []bool{true, false} {
				git := gitProxyDiagnosticHelper(t, test.password, test.input, "")
				var progress []string
				options := commandOptions{network: true}
				if callback {
					options.progress = func(line string) { progress = append(progress, line) }
				}
				out, err := git.run(t.Context(), "", options, "fetch")
				if len(out) != 0 {
					t.Fatal("network command returned stdout")
				}
				if test.password != "" && !errors.Is(err, ErrAuthRequired) {
					t.Fatal("sanitizing the diagnostic changed the authentication failure type")
				}
				assertGitDiagnosticStderr(t, err, test.stderr)
				if callback && !slices.Equal(progress, test.progress) {
					t.Fatal("progress did not use the sanitized stderr lines")
				}
			}
		})
	}
}

func TestGitProxyIncompleteDiagnosticTail(t *testing.T) {
	for _, mode := range []string{"cancel", "stderr"} {
		t.Run(mode, func(t *testing.T) {
			ctx, timeout := context.WithTimeout(t.Context(), 3*time.Second)
			defer timeout()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			git := gitProxyDiagnosticHelper(t, testProxyPassword, "ready\nfake", mode)
			var progress []string
			_, err := git.run(ctx, "", commandOptions{network: true, progress: func(line string) {
				progress = append(progress, line)
				if mode == "cancel" && line == "ready" {
					cancel()
				}
			}}, "fetch")
			var exit *exec.ExitError
			if !errors.As(err, &exit) || mode == "stderr" && exit.ExitCode() != 13 {
				t.Fatalf("run did not preserve the process exit status: %v", err)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("run did not preserve cancellation: %v", err)
			}
			if string(exit.Stderr) != "ready\n[redacted]" || !strings.Contains(err.Error(), "ready\n[redacted]") || !slices.Equal(progress, []string{"ready"}) {
				t.Fatal("run emitted an incomplete stderr line")
			}
		})
	}
}

func TestGitProxySubmoduleDiagnosticPaths(t *testing.T) {
	const heading = "The following submodule paths contain changes that can\nnot be found on any remote:\n"
	for _, test := range []struct {
		name, password, diagnostic, mode string
		want                             []string
	}{
		{
			name: "truncated path", password: testProxyPassword, mode: "stderr",
			diagnostic: "  safe/module\n  fake",
			want:       []string{"safe/module"},
		},
		{
			name: "credential fragment inside multiline path", password: testProxyPassword,
			diagnostic: "  safe/module\n  modules/" + testProxyPassword[:8] + "\rcontinuation\n\n",
			want:       []string{"safe/module"},
		},
		{
			name: "missing sanitized heading", password: "fake-left\nfake-right",
			diagnostic: "  safe/module\n\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			git := gitProxyDiagnosticHelper(t, test.password, heading+test.diagnostic, test.mode)
			_, err := git.run(t.Context(), "", commandOptions{network: true, isPush: true}, "push")
			var blocked *SubmoduleNotPushedError
			if !errors.As(err, &blocked) || !slices.Equal(blocked.Paths, test.want) {
				t.Fatal("run did not retain only submodule paths appearing unchanged in sanitized stderr")
			}
		})
	}
}

func TestGitNetworkCommandDiscardsStdout(t *testing.T) {
	for _, withProxy := range []bool{true, false} {
		git := gitTestHelper(t, "proxy-diagnostic", testGitDiagnosticMode+"=stdout")
		if withProxy {
			git = gitProxyDiagnosticHelper(t, "", "", "stdout")
		}
		if out, err := git.run(t.Context(), "", commandOptions{network: true}, "fetch"); err != nil || len(out) != 0 {
			t.Fatalf("network command (proxy service %t) blocked on or returned unused stdout: %q, %v", withProxy, out, err)
		}
	}
}

func gitProxyDiagnosticHelper(t *testing.T, password, diagnostic, mode string) Git {
	t.Helper()
	service := gitProxyService(t, &gitTestSecrets{})
	cfg := service.Current().Config
	cfg.Mode = settings.ProxyModeDirect
	if password != "" {
		cfg.Mode, cfg.Auth, cfg.Username = settings.ProxyModeHTTP, true, testProxyUsername
		saveGitProxy(t, service, cfg, []byte(password))
	} else {
		saveGitProxy(t, service, cfg, nil)
	}
	return gitTestHelper(t, "proxy-diagnostic", testGitDiagnosticText+"="+diagnostic, testGitDiagnosticMode+"="+mode).WithProxy(service)
}

func assertGitDiagnosticStderr(t *testing.T, err error, stderr string) {
	t.Helper()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 13 || string(exit.Stderr) != stderr {
		t.Fatal("run did not retain the sanitized stderr and exit status")
	}
	if !strings.Contains(err.Error(), stderr) {
		t.Fatal("Git error did not use sanitized stderr")
	}
}

func runGitProxyDiagnosticTestHelper() int {
	mode := os.Getenv(testGitDiagnosticMode)
	if mode == "stdout" || mode == "stderr" {
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "HUNCROW_GITX_TEST_HELPER=hold-pipes")
		child.Dir = os.TempDir()
		if mode == "stdout" {
			child.Stdout = os.Stdout
		} else {
			child.Stderr = os.Stderr
		}
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := child.Process.Release(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	fmt.Fprint(os.Stdout, "unused stdout")
	fmt.Fprint(os.Stderr, os.Getenv(testGitDiagnosticText))
	switch mode {
	case "cancel":
		time.Sleep(4 * time.Second)
	case "stdout":
		return 0
	}
	return 13
}
