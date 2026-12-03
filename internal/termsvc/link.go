package termsvc

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/wsl"
)

// LinkTarget is the file or directory selected in terminal output.
type LinkTarget struct {
	Path         string // Clean, absolute path.
	Line, Column int    // One-based; zero when unspecified.
	IsDir        bool
}

var linkScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// IsLinkURL identifies URL targets, including file URLs. The caller decides
// which URL schemes can be opened in the system.
func IsLinkURL(link string) bool {
	scheme, rest, ok := strings.Cut(link, ":")
	if !ok {
		return false
	}
	// OSC 8 can also point to a URL without //.
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto":
		return true
	}
	return strings.HasPrefix(rest, "//") && linkScheme.MatchString(scheme)
}

// ResolveLink resolves a terminal link to an existing file or directory.
// Relative paths are tried from cwd first, then from each workspace root.
func ResolveLink(link, cwd, home string, roots []string) (LinkTarget, bool) {
	if link == "" || IsLinkURL(link) {
		return LinkTarget{}, false
	}
	target := splitLinkLocation(link)
	name := wslLinkPath(target.Path, cwd)
	if len(name) >= 2 && name[0] == '~' && os.IsPathSeparator(name[1]) {
		if home == "" {
			return LinkTarget{}, false
		}
		return statLinkTarget(target, filepath.Join(home, name[2:]))
	}
	if filepath.IsAbs(name) {
		return statLinkTarget(target, name)
	}
	for _, base := range append([]string{cwd}, roots...) {
		if base != "" {
			if found, ok := statLinkTarget(target, filepath.Join(base, name)); ok {
				return found, true
			}
		}
	}
	return LinkTarget{}, false
}

var linkLocation = regexp.MustCompile(`:([0-9]+)(?::([0-9]+))?$`)

func splitLinkLocation(link string) LinkTarget {
	loc := linkLocation.FindStringSubmatch(link)
	if loc == nil {
		return LinkTarget{Path: link}
	}
	end := len(link) - len(loc[0])
	if end == 0 || end < len(filepath.VolumeName(link)) {
		return LinkTarget{Path: link}
	}
	line, err := strconv.Atoi(loc[1])
	if err != nil || line == 0 {
		return LinkTarget{Path: link}
	}
	target := LinkTarget{Path: link[:end], Line: line}
	if loc[2] != "" {
		column, err := strconv.Atoi(loc[2])
		if err != nil {
			return LinkTarget{Path: link}
		}
		target.Column = column
	}
	return target
}

func wslLinkPath(name, cwd string) string {
	if strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "//") {
		if target, ok := wsl.ParsePath(cwd); ok {
			return wsl.WindowsPath(target.Distro, name)
		}
	}
	return name
}

func statLinkTarget(target LinkTarget, name string) (LinkTarget, bool) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return LinkTarget{}, false
	}
	info, err := os.Stat(absolute)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return LinkTarget{}, false
	}
	return LinkTarget{Path: absolute, Line: target.Line, Column: target.Column, IsDir: info.IsDir()}, true
}
