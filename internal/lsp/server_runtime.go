package lsp

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Licoy/huncrow/internal/wsl"
)

type serverRuntime struct {
	wslDistro string
	wslExe    string
}

func serverRuntimeFor(goos, root string, env []string) serverRuntime {
	if goos != "windows" {
		return serverRuntime{}
	}
	if target, ok := wsl.ParsePath(root); ok {
		if exe := wsl.FindExecutable(env); exe != "" {
			return serverRuntime{wslDistro: target.Distro, wslExe: exe}
		}
	}
	return serverRuntime{}
}

func (r serverRuntime) lookCommand(ctx context.Context, env, command []string) (string, error) {
	if r.wslDistro != "" {
		return lookWSLCommand(ctx, r.wslExe, r.wslDistro, env, command)
	}
	return lookCommand(env, command)
}

func (r serverRuntime) command(root, executable string, env []string, spec ServerSpec) *exec.Cmd {
	if r.wslDistro == "" {
		cmd := exec.Command(executable, spec.Command[1:]...)
		cmd.Dir, cmd.Env = root, env
		return cmd
	}
	linuxRoot := ""
	if target, ok := wsl.ParsePath(root); ok && strings.EqualFold(target.Distro, r.wslDistro) {
		linuxRoot = target.LinuxPath
	}
	wslCmd := wslServerCommand(spec.Env, append([]string{executable}, spec.Command[1:]...))
	cmd := exec.Command(r.wslExe, wsl.ShellCommandArgs(r.wslDistro, linuxRoot, wslCmd)...)
	cmd.Env = env
	return cmd
}

func lookWSLCommand(ctx context.Context, wslExe, distro string, env, command []string) (string, error) {
	if len(command) == 0 {
		return "", errors.New("lsp: empty server command")
	}
	bin := command[0]
	check := `command -v "$1"`
	if strings.HasPrefix(bin, "/") {
		check = `test -x "$1" && printf '%s\n' "$1"`
	}
	cmd := exec.CommandContext(ctx, wslExe, wsl.CommandArgs(distro, "", "sh", "-lc", check, "_", bin)...)
	cmd.Env = env
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("lsp: %q not found in WSL %s: %w", bin, distro, err)
	}
	resolved := strings.TrimSpace(string(out))
	if resolved == "" {
		return "", fmt.Errorf("lsp: %q not found in WSL %s", bin, distro)
	}
	return resolved, nil
}

func wslServerCommand(specEnv, command []string) []string {
	if len(specEnv) == 0 {
		return command
	}
	out := make([]string, 0, 1+len(specEnv)+len(command))
	out = append(out, "env")
	out = append(out, specEnv...)
	out = append(out, command...)
	return out
}
