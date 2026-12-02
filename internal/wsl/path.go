// Package wsl resolves Windows Subsystem for Linux UNC paths, discovers
// installed distributions, and builds wsl.exe invocations.
package wsl

import (
	"path"
	"strings"
)

// Target identifies a path inside a WSL distribution.
type Target struct {
	Distro    string
	LinuxPath string // Cleaned POSIX path starting with "/".
}

// ParsePath parses a WSL UNC path (\\wsl.localhost\<distro>\... or
// \\wsl$\<distro>\..., with forward or backward slashes).
func ParsePath(raw string) (Target, bool) {
	s := strings.ReplaceAll(raw, `\`, "/")
	if !strings.HasPrefix(s, "//") {
		return Target{}, false
	}
	host, rest, ok := strings.Cut(s[2:], "/")
	if !ok || (!strings.EqualFold(host, "wsl.localhost") && !strings.EqualFold(host, "wsl$")) {
		return Target{}, false
	}
	distro, tail, hasTail := strings.Cut(rest, "/")
	if distro == "" {
		return Target{}, false
	}
	linuxPath := "/"
	if hasTail && tail != "" {
		linuxPath = path.Clean("/" + tail)
	}
	return Target{Distro: distro, LinuxPath: linuxPath}, true
}

// WindowsPath builds the canonical \\wsl.localhost\<distro>\... path for a
// Linux path inside distro.
func WindowsPath(distro, linuxPath string) string {
	cleaned := path.Clean("/" + strings.ReplaceAll(linuxPath, `\`, "/"))
	base := `\\wsl.localhost\` + distro
	if cleaned == "/" {
		return base + `\`
	}
	return base + strings.ReplaceAll(cleaned, "/", `\`)
}

// Parent returns the parent directory for a WSL path using POSIX semantics.
func (t Target) Parent() string {
	return path.Dir(t.LinuxPath)
}
