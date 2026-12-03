package format

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/wsl"
)

// Look resolves the configured executable using the supplied environment and workspace.
// For a WSL file, pass its WSL workspace to select the distribution.
// Look can expand ${workspaceFolder} in the executable name. Use Run when
// the executable name depends on file or editor-setting placeholders.
func Look(env []string, workspace string, f settings.Formatter) (string, error) {
	if field, err := f.Validate(); err != nil {
		return "", fmt.Errorf("invalid %s: %w", field, err)
	}
	target, err := runTarget(Job{Workspace: workspace, Env: env}, f.Env)
	if err != nil {
		return "", err
	}
	// A WSL lookup may start a distribution; bound it since Look has no context.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := strings.ReplaceAll(f.Command[0], "${workspaceFolder}", target.workspace)
	return target.resolve(ctx, name)
}

type commandTarget struct {
	file, workspace, dir string
	distro, wslExe       string
	env, overlay         []string
}

func runTarget(job Job, overlay map[string]string) (commandTarget, error) {
	var target commandTarget
	target.env = job.Env
	if target.env == nil {
		target.env = os.Environ()
	}
	for _, name := range slices.Sorted(maps.Keys(overlay)) {
		target.overlay = append(target.overlay, name+"="+overlay[name])
	}
	file, fileWSL := wsl.ParsePath(job.Path)
	workspace, workspaceWSL := wsl.ParsePath(job.Workspace)
	if fileWSL || (job.Path == "" && workspaceWSL) {
		target.setWSLTarget(file, workspace)
		if target.wslExe == "" {
			return commandTarget{}, wsl.ErrNotInstalled
		}
		return target, nil
	}
	return target.local(job)
}

func (target *commandTarget) setWSLTarget(file, workspace wsl.Target) {
	target.distro = file.Distro
	if target.distro == "" {
		target.distro = workspace.Distro
	}
	target.file = file.LinuxPath
	target.wslExe = wsl.FindExecutable(target.env)
	if target.file != "" {
		target.dir = path.Dir(target.file)
	}
	if strings.EqualFold(workspace.Distro, target.distro) {
		target.workspace = workspace.LinuxPath
		rootPrefix := strings.TrimRight(target.workspace, "/") + "/"
		if target.file == "" || target.file == target.workspace || strings.HasPrefix(target.file, rootPrefix) {
			target.dir = target.workspace
		}
	}
}

func (target commandTarget) local(job Job) (commandTarget, error) {
	var err error
	target.env = slices.Concat(target.env, target.overlay)
	if target.env == nil {
		target.env = []string{}
	}
	if job.Workspace != "" {
		target.workspace, err = filepath.Abs(job.Workspace)
		if err != nil {
			return commandTarget{}, err
		}
		target.dir = target.workspace
	}
	if job.Path != "" {
		target.file, err = filepath.Abs(job.Path)
		if err != nil {
			return commandTarget{}, err
		}
		rel, relErr := filepath.Rel(target.workspace, target.file)
		if target.workspace == "" || relErr != nil || !filepath.IsLocal(rel) {
			target.dir = filepath.Dir(target.file)
		}
	}
	return target, nil
}

func (target commandTarget) filename() string {
	if target.file == "" {
		return ""
	}
	if target.distro != "" {
		if target.file == "/" {
			return ""
		}
		return path.Base(target.file)
	}
	if filepath.Base(target.file) == string(filepath.Separator) {
		return ""
	}
	return filepath.Base(target.file)
}

func (target commandTarget) dirname() string {
	if target.file == "" {
		return ""
	}
	if target.distro != "" {
		return path.Dir(target.file)
	}
	return filepath.Dir(target.file)
}

func (target commandTarget) toolPath(hostPath string) (string, error) {
	if target.distro == "" {
		return hostPath, nil
	}
	// WSL exposes Windows drive-letter volumes under /mnt.
	normalized := strings.ReplaceAll(hostPath, `\`, "/")
	normalized = strings.TrimPrefix(normalized, "//?/")
	if len(normalized) < 3 || normalized[1:3] != ":/" {
		return "", fmt.Errorf("formatter temporary file has no Windows drive: %q", hostPath)
	}
	drive := strings.ToLower(normalized[:1])
	if drive[0] < 'a' || drive[0] > 'z' {
		return "", fmt.Errorf("formatter temporary file has an invalid Windows drive: %q", hostPath)
	}
	return "/mnt/" + drive + normalized[2:], nil
}

func (target commandTarget) resolve(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	if target.distro != "" {
		return target.lookWSL(ctx, name)
	}
	if filepath.Base(name) != name || filepath.VolumeName(name) != "" || name == "." || name == ".." {
		if target.dir != "" && !filepath.IsAbs(name) && filepath.VolumeName(name) == "" {
			name = filepath.Join(target.dir, name)
		}
	} else if target.workspace != "" {
		env := target.env
		if runtime.GOOS == "windows" {
			env = append(slices.Clip(env), "PATHEXT=.cmd;.exe")
		}
		bin := filepath.Join(target.workspace, "node_modules", ".bin", name)
		if found, err := shellenv.LookPath(env, bin); err == nil {
			return found, nil
		}
	}
	executable, err := shellenv.LookPath(target.env, name)
	if err != nil {
		return "", err
	}
	return filepath.Abs(executable)
}

func (target commandTarget) command(ctx context.Context, proxy *netproxy.Service, args []string) (*formatterCommand, []string, error) {
	if target.distro != "" {
		return target.wslFormatterCommand(ctx, proxy, args)
	}
	if proxy != nil {
		var err error
		target.env, err = proxy.Current().ChildEnv(ctx, target.env, netproxy.Tool)
		if err != nil {
			return nil, nil, err
		}
	}
	cmd, err := localCommand(ctx, target, args)
	if err != nil {
		return nil, nil, err
	}
	cmd.Dir = target.dir
	return &formatterCommand{Cmd: cmd}, cmd.Environ(), nil
}
