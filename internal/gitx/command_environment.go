package gitx

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/wsl"
)

func (g Git) command(ctx context.Context, dir string, opts commandOptions, args []string) (*exec.Cmd, []string, error) {
	overrides := slices.Concat([]string{
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GCM_INTERACTIVE=never", "GIT_ASKPASS=",
	}, g.extraEnv, opts.env)
	args = append([]string{"-c", "core.quotepath=false"}, args...)
	applyProxy := opts.network && g.proxy != nil
	program, linuxDir := g.Path, ""
	gitArgsStart := 0
	var base []string
	if g.WSLDistro == "" {
		base = slices.Concat(g.Env, overrides)
	} else {
		var err error
		linuxDir, err = g.execHostPath(dir)
		if err != nil {
			return nil, nil, err
		}
		if linuxDir != "" && !path.IsAbs(linuxDir) {
			return nil, nil, fmt.Errorf("gitx: WSL working directory %q must be absolute", dir)
		}
		var guest []string
		base, guest = g.wslGitEnvironment(overrides, applyProxy)
		args = append(append(guest, g.Path), args...)
		gitArgsStart = len(guest) + 1
		program, dir = g.WSLPath, ""
	}
	var effective []string
	if applyProxy {
		snapshot := g.proxy.Current()
		var err error
		effective, err = snapshot.ChildEnv(ctx, base, netproxy.Tool)
		if err != nil {
			return nil, nil, err
		}
		if override := proxyCredentialOverride(snapshot.Config); override != "" {
			args = slices.Insert(args, gitArgsStart, "-c", override)
		}
		if g.WSLDistro == "" {
			base = effective
		} else {
			base, args = (wsl.ProxyEnvironment{Base: base, Effective: effective, Mode: snapshot.Config.Mode}).Command(args)
		}
	}
	if g.WSLDistro != "" {
		args = wsl.CommandArgs(g.WSLDistro, linuxDir, args...)
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env = dir, base
	return cmd, effective, nil
}

func proxyCredentialOverride(cfg settings.ProxyConfig) string {
	if !cfg.Auth {
		return ""
	}
	var scheme string
	switch cfg.Mode {
	case settings.ProxyModeHTTP:
		scheme = "http"
	case settings.ProxyModeSOCKS5:
		scheme = "socks5h"
	default:
		return ""
	}
	// Git also approves proxy credentials after a successful HTTP request.
	return "credential." + scheme + "://" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)) + ".helper="
}

func (g Git) wslGitEnvironment(overrides []string, applyProxy bool) (host, guest []string) {
	host = slices.Clone(g.Env)
	guest = append(make([]string, 0, 2+len(overrides)), "env")
	if !applyProxy {
		return host, append(guest, overrides...)
	}
	if host == nil {
		host = os.Environ()
	}
	for _, entry := range overrides {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
			host = append(host, entry)
		default:
			guest = append(guest, entry)
		}
	}
	return host, guest
}
