package lsp

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Licoy/huncrow/internal/wsl"
)

func fileURI(path string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if runtime.GOOS == "windows" {
		switch {
		case strings.HasPrefix(u.Path, "//"):
			host, tail, _ := strings.Cut(u.Path[2:], "/")
			u.Host, u.Path = host, "/"+tail
		case !strings.HasPrefix(u.Path, "/"):
			u.Path = "/" + u.Path
		}
	}
	return u.String()
}

func uriPath(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("lsp: parse file URI %q: %w", raw, err)
	}
	if u.Scheme != "file" || u.Opaque != "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		u.Fragment != "" || !strings.HasPrefix(u.Path, "/") || strings.ContainsRune(u.Path, 0) {
		return "", fmt.Errorf("lsp: invalid file URI %q", raw)
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		if len(path) >= 3 && path[2] == ':' && (u.Host == "" || strings.EqualFold(u.Host, "localhost")) {
			path = path[1:]
		} else if u.Host != "" && u.Hostname() == u.Host {
			path = "//" + u.Host + path
		}
	} else if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", fmt.Errorf("lsp: unsupported file URI host %q", u.Host)
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("lsp: non-absolute file URI %q", raw)
	}
	return filepath.Clean(path), nil
}

// serverPathForWSL returns p as a server in distro sees it: the Linux path of
// a path inside distro, and p unchanged otherwise.
func serverPathForWSL(distro, p string) string {
	if distro != "" {
		if target, ok := wsl.ParsePath(p); ok && strings.EqualFold(target.Distro, distro) {
			return target.LinuxPath
		}
	}
	return p
}

func fileURIForWSL(distro, p string) string {
	if distro != "" {
		if target, ok := wsl.ParsePath(p); ok && strings.EqualFold(target.Distro, distro) {
			return (&url.URL{Scheme: "file", Path: target.LinuxPath}).String()
		}
	}
	return fileURI(p)
}

func uriPathForWSL(distro, raw string) (string, error) {
	if distro == "" {
		return uriPath(raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("lsp: parse file URI %q: %w", raw, err)
	}
	if u.Scheme != "file" || u.Opaque != "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		u.Fragment != "" || !strings.HasPrefix(u.Path, "/") || strings.ContainsRune(u.Path, 0) {
		return "", fmt.Errorf("lsp: invalid file URI %q", raw)
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", fmt.Errorf("lsp: unsupported file URI host %q", u.Host)
	}
	return wsl.WindowsPath(distro, u.Path), nil
}
