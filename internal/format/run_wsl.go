package format

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/wsl"
)

const wslLookup = `tool=$1
case $tool in
	*/*) [ -f "$tool" ] && [ -x "$tool" ] || exit 127 ;;
	*)
		dirs=${PATH-}:
		while [ -n "$dirs" ]; do
			dir=${dirs%%:*}; dirs=${dirs#*:}
			candidate=${dir:-.}/$tool
			if [ -f "$candidate" ] && [ -x "$candidate" ]; then
				printf '%s\n' "$candidate"
				exit
			fi
		done
		exit 127 ;;
esac
printf '%s\n' "$tool"`

// The launcher can exit while Linux processes keep running. Supervise the
// invocation inside Linux and stop it when the host releases its private lease.
const wslSupervise = `lease=$1
shift
[ -f "$lease" ] || exit 125
: > "$lease.started" || exit 125
[ -f "$lease" ] || { : > "$lease.done"; exit 125; }
trap ':' HUP
set +m
exec 3<&0
if [ -x /usr/bin/setsid ]; then
	/usr/bin/setsid -- "$@" <&3 3<&- &
	group=1
else
	"$@" <&3 3<&- &
	group=0
fi
tool=$!
exec 3<&-
while kill -0 "$tool" 2>/dev/null; do
	if [ ! -f "$lease" ]; then
		if [ "$group" != 1 ] || ! kill -KILL "-$tool" 2>/dev/null; then
			kill -KILL "$tool" 2>/dev/null
		fi
		break
	fi
	command -p sleep 0.05
done
wait "$tool"
status=$?
if [ "$group" = 1 ]; then
	kill -KILL "-$tool" 2>/dev/null
fi
: > "$lease.done"
[ -f "$lease" ] || exit 125
exit "$status"`

// Keep login-shell setup from consuming formatter input or writing to stdout.
const wslLogin = `exec 3>&1 4<&0
exec /bin/sh -lc 'exec 1>&3 3>&- 0<&4 4<&-; exec "$@"' _ "$@" </dev/null 1>&2`

func (target commandTarget) lookWSL(ctx context.Context, name string) (string, error) {
	lookupCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, guest := wslFormatterEnvironment(nil, target.overlay)
	args := withWSLFormatterOverrides(guest, []string{"/bin/sh", "-c", wslLookup, "_", name})
	cmd, err := target.wslCommand(lookupCtx, args)
	if err != nil {
		return "", err
	}
	out := limitedOutput{limit: 16 << 10, cancel: cancel}
	stderr, err := cmd.capture(lookupCtx, &out, nil)
	if err := ctx.Err(); err != nil {
		return "", errors.Join(err, cmd.cleanupErr)
	}
	if out.exceeded {
		return "", errors.Join(errors.New("WSL formatter lookup output is too large"), cmd.cleanupErr)
	}
	if err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 127 {
			return "", errors.Join(&exec.Error{Name: name, Err: exec.ErrNotFound}, cmd.cleanupErr)
		}
		return "", fmt.Errorf("find formatter in WSL %q: %w: %s", target.distro, err, strings.TrimSpace(stderr))
	}
	resolved := strings.TrimSuffix(out.buf.String(), "\n")
	if resolved == "" {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	if !path.IsAbs(resolved) && target.dir != "" {
		resolved = path.Join(target.dir, resolved)
	}
	return resolved, nil
}

func (target commandTarget) wslFormatterCommand(ctx context.Context, proxy *netproxy.Service, args []string) (*formatterCommand, []string, error) {
	if proxy == nil {
		cmd, err := target.wslCommand(ctx, withWSLFormatterOverrides(target.overlay, args))
		return cmd, nil, err
	}
	base, guest := wslFormatterEnvironment(target.env, target.overlay)
	snapshot := proxy.Current()
	effective, err := snapshot.ChildEnv(ctx, base, netproxy.Tool)
	if err != nil {
		return nil, nil, err
	}
	bridge := wsl.ProxyEnvironment{Base: base, Effective: effective, Mode: snapshot.Config.Mode}
	target.env, args = bridge.Command(withWSLFormatterOverrides(guest, args))
	cmd, err := target.wslCommand(ctx, args)
	return cmd, effective, err
}

func wslFormatterEnvironment(base, overrides []string) (host, guest []string) {
	host = slices.Clone(base)
	for _, entry := range overrides {
		key, value, _ := strings.Cut(entry, "=")
		if bridge, reserved := strings.CutPrefix(strings.ToLower(key), "huncrow_wsl_"); reserved &&
			(proxyEndpointKey(bridge) || bridge == "no_proxy") {
			continue
		}
		if !proxyEndpointKey(key) && !strings.EqualFold(key, "no_proxy") {
			guest = append(guest, entry)
			continue
		}
		// An explicit override has Windows-style precedence over every spelling.
		host = slices.DeleteFunc(host, func(inherited string) bool {
			name, _, _ := strings.Cut(inherited, "=")
			return strings.EqualFold(name, key)
		})
		host = append(host, strings.ToLower(key)+"="+value)
	}
	return host, guest
}

func withWSLFormatterOverrides(overrides, args []string) []string {
	if len(overrides) == 0 {
		return args
	}
	return slices.Concat([]string{"/usr/bin/env", "--"}, overrides, args)
}

func (target commandTarget) wslCommand(ctx context.Context, args []string) (*formatterCommand, error) {
	lease, release, err := target.wslLease(ctx)
	if err != nil {
		return nil, err
	}
	args = append([]string{"/bin/sh", "-c", wslLogin, "_", "/bin/sh", "-c", wslSupervise, "_", lease}, args...)
	cmd := exec.CommandContext(ctx, target.wslExe, wsl.CommandArgs(target.distro, target.dir, args...)...)
	cmd.Env = target.env
	return &formatterCommand{Cmd: cmd, release: release}, nil
}

func (target commandTarget) wslLease(ctx context.Context) (string, func() error, error) {
	dir, err := os.MkdirTemp("", "huncrow-format-wsl-")
	if err != nil {
		return "", nil, err
	}
	marker := filepath.Join(dir, "active")
	lease, err := target.toolPath(marker)
	if err != nil {
		return "", nil, errors.Join(err, os.RemoveAll(dir))
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return "", nil, errors.Join(err, os.RemoveAll(dir))
	}
	deactivate := sync.OnceValue(func() error { return os.Remove(marker) })
	stop := context.AfterFunc(ctx, func() { _ = deactivate() })
	return lease, func() error {
		stop()
		err := deactivate()
		if ctx.Err() != nil && err == nil {
			err = awaitWSLExit(marker)
		}
		if err := errors.Join(err, os.RemoveAll(dir)); err != nil {
			return fmt.Errorf("release WSL formatter lease: %w", err)
		}
		return nil
	}, nil
}

func awaitWSLExit(marker string) error {
	if _, err := os.Stat(marker + ".started"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // the guest hasn't launched the formatter
		}
		return err
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker + ".done"); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("WSL formatter did not confirm termination")
}
