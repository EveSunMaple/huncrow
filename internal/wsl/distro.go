package wsl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Licoy/huncrow/internal/shellenv"
)

var (
	// ErrNotInstalled reports that wsl.exe could not be found.
	ErrNotInstalled = errors.New("wsl: wsl.exe not found")
)

// Distro describes an installed WSL distribution reported by wsl.exe --list --verbose.
type Distro struct {
	Name    string
	State   string
	Version int
	Default bool
}

// FindExecutable locates wsl.exe using SystemRoot or PATH from env.
func FindExecutable(env []string) string {
	if root := envValue(env, "SystemRoot"); root != "" {
		candidate := strings.TrimRight(strings.ReplaceAll(root, "/", `\`), `\`) + `\System32\wsl.exe`
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	found, err := shellenv.LookPath(env, "wsl.exe")
	if err != nil {
		return ""
	}
	return found
}

// ListDistros queries wsl.exe --list --verbose and returns the installed distributions.
func ListDistros(ctx context.Context, env []string) ([]Distro, error) {
	exe := FindExecutable(env)
	if exe == "" {
		return nil, ErrNotInstalled
	}
	return listDistrosWith(ctx, exe, env)
}

func listDistrosWith(ctx context.Context, exe string, env []string) ([]Distro, error) {
	cmd := exec.CommandContext(ctx, exe, "--list", "--verbose")
	cmd.Env = append(slices.Clone(env), "WSL_UTF8=1")
	configureProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("wsl: list distributions: %w", err)
	}
	return ParseDistroList(out), nil
}

// DefaultHome resolves the default user's $HOME directory inside distro.
func DefaultHome(ctx context.Context, env []string, distro string) (string, error) {
	exe := FindExecutable(env)
	if exe == "" {
		return "", ErrNotInstalled
	}
	return defaultHomeWith(ctx, exe, env, distro)
}

func defaultHomeWith(ctx context.Context, exe string, env []string, distro string) (string, error) {
	cmd := exec.CommandContext(ctx, exe, CommandArgs(distro, "", "sh", "-lc", `printf '%s' "$HOME"`)...)
	cmd.Env = slices.Clone(env)
	configureProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("wsl: resolve home for %s: %w", distro, err)
	}
	home := strings.TrimSpace(decodeOutput(out))
	if !strings.HasPrefix(home, "/") {
		return "/", nil
	}
	return path.Clean(home), nil
}

// CommandArgs builds wsl.exe arguments targeting distro and an optional Linux
// working directory. A command runs through -e so wsl.exe execs it directly
// instead of handing it to the distribution's default shell, which would join
// the arguments and interpret characters such as "%(" and spaces.
func CommandArgs(distro, linuxDir string, command ...string) []string {
	args := make([]string, 0, 4+len(command)+1)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	if linuxDir != "" {
		args = append(args, "--cd", linuxDir)
	}
	if len(command) > 0 {
		args = append(args, "-e")
		args = append(args, command...)
	}
	return args
}

// ShellCommandArgs builds wsl.exe arguments that execute command via the
// distribution's login shell so user PATH entries (such as Go, Cargo, nvm, or
// mise) are visible without shell-quoting command arguments.
func ShellCommandArgs(distro, linuxDir string, command []string) []string {
	shellCmd := make([]string, 0, 4+len(command))
	shellCmd = append(shellCmd, "sh", "-lc", `exec "$@"`, "_")
	shellCmd = append(shellCmd, command...)
	return CommandArgs(distro, linuxDir, shellCmd...)
}

// ParseDistroList parses output from "wsl.exe --list --verbose", accepting
// either UTF-8 or UTF-16LE encoding.
func ParseDistroList(raw []byte) []Distro {
	text := decodeOutput(raw)
	lines := strings.Split(text, "\n")
	var distros []Distro
	headerSkipped := false
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !headerSkipped {
			// Skip the localized column header line ("NAME STATE VERSION").
			headerSkipped = true
			continue
		}
		isDefault := false
		if strings.HasPrefix(trimmed, "*") {
			isDefault = true
			trimmed = strings.TrimSpace(trimmed[1:])
		}
		d, ok := parseDistroRow(trimmed, isDefault)
		if ok {
			distros = append(distros, d)
		}
	}
	return distros
}

// parseDistroRow reads the columns from the right so distribution names
// containing spaces (for example "Ubuntu 22.04") stay intact.
func parseDistroRow(row string, isDefault bool) (Distro, bool) {
	fields := strings.Fields(row)
	if len(fields) < 3 {
		return Distro{}, false
	}
	version, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil {
		return Distro{}, false
	}
	name := strings.Join(fields[:len(fields)-2], " ")
	if name == "" {
		return Distro{}, false
	}
	return Distro{Name: name, State: fields[len(fields)-2], Version: version, Default: isDefault}, true
}

func decodeOutput(raw []byte) string {
	// Detect UTF-16LE BOM or embedded NUL bytes from wsl.exe without WSL_UTF8=1.
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16LE(raw[2:])
	}
	if len(raw) >= 2 && len(raw)%2 == 0 && bytes.IndexByte(raw, 0) >= 0 {
		return decodeUTF16LE(raw)
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	return string(raw)
}

func decodeUTF16LE(raw []byte) string {
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	return string(utf16.Decode(u16))
}

func envValue(env []string, key string) string {
	for _, entry := range slices.Backward(env) {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// BaseName returns the display name of a WSL path, falling back to distro for
// the filesystem root.
func (t Target) BaseName() string {
	if t.LinuxPath == "/" {
		return t.Distro
	}
	return path.Base(t.LinuxPath)
}
