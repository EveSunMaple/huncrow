package lspinstall

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
)

func (in *Installer) lookPath(name string) (string, error) {
	if runtime.GOOS != "windows" {
		return shellenv.LookPath(in.env, name)
	}
	path, err := shellenv.LookPath(in.env, name+".exe")
	if err == nil && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	return path, err
}

func (in *Installer) command(ctx context.Context, executable string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = in.env
	cmd.WaitDelay = time.Second
	configureProcess(cmd)
	return cmd
}

func (in *Installer) installGo(ctx context.Context, path, version string, opts InstallOptions) (string, error) {
	goPath, err := in.lookPath("go")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNeedsGo, err)
	}
	opts.Progress(Progress{Stage: StageInstall})
	cmd := in.command(ctx, goPath, "install", "golang.org/x/tools/gopls@"+version)
	cmd.Dir = path
	env, err := opts.childEnv(ctx, append(cmd.Environ(), "GOBIN="+filepath.Join(path, "bin")))
	if err != nil {
		return "", err
	}
	cmd.Env = env
	if _, err := runCommand(ctx, cmd, opts.Proxy); err != nil {
		return "", err
	}
	executable := "gopls"
	if in.platform.GOOS == "windows" {
		executable += ".exe"
	}
	return filepath.Join("bin", executable), nil
}

func runCommand(ctx context.Context, cmd *exec.Cmd, proxy *netproxy.Snapshot) (string, error) {
	var stdout, stderr outputTail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		err = errors.Join(ctx.Err(), err)
		output := strings.TrimSpace(stdout.diagnostic(proxy, cmd.Env) + "\n" + stderr.diagnostic(proxy, cmd.Env))
		if output == "" {
			return "", fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
		}
		return "", fmt.Errorf("%s: %w\n%s", filepath.Base(cmd.Path), err, output)
	}
	return string(stdout.data), nil
}

type outputTail struct {
	data      []byte
	truncated bool
}

func (tail outputTail) diagnostic(proxy *netproxy.Snapshot, env []string) string {
	if proxy == nil {
		return string(tail.data)
	}
	// A truncated stream may start mid-credential. The other stream can
	// still be redacted and reported independently.
	if tail.truncated && proxy.Config.Mode != settings.ProxyModeDirect {
		return ""
	}
	return netproxy.Redact(strings.TrimSpace(string(tail.data)), env)
}

func (tail *outputTail) Write(data []byte) (int, error) {
	const limit = 4 << 10
	tail.truncated = tail.truncated || len(tail.data)+len(data) > limit
	if len(data) >= limit {
		tail.data = append(tail.data[:0], data[len(data)-limit:]...)
	} else {
		overflow := max(0, len(tail.data)+len(data)-limit)
		kept := copy(tail.data, tail.data[overflow:])
		tail.data = append(tail.data[:kept], data...)
	}
	return len(data), nil
}
