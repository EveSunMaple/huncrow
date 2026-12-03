package format

import (
	"bytes"
	"io"
	"net/url"
	"strings"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const (
	stderrLineLimit = 64 << 10
	redactedLine    = "[redacted]"
)

type proxyStderr struct {
	tail     *stderrTail
	redact   func(string) string
	pending  []byte
	overlong bool
	complete bool
}

func (out *proxyStderr) ReadFrom(r io.Reader) (int64, error) {
	// A nonzero exit can hide exec's error for a forced pipe closure.
	n, err := io.Copy(struct{ io.Writer }{out}, r)
	out.complete = err == nil
	return n, err
}

func (out *proxyStderr) Write(p []byte) (int, error) {
	size := len(p)
	for len(p) > 0 {
		data, rest, terminated := bytes.Cut(p, []byte{'\n'})
		if len(data) > stderrLineLimit-len(out.pending) {
			out.overlong = true
		}
		if !out.overlong {
			out.pending = append(out.pending, data...)
		}
		if terminated {
			out.flush(true)
		}
		p = rest
	}
	return size, nil
}

func (out *proxyStderr) flush(terminated bool) {
	if !terminated && len(out.pending) == 0 && !out.overlong {
		return
	}
	line, ending := string(out.pending), ""
	if terminated {
		ending = "\n"
		if trimmed, ok := strings.CutSuffix(line, "\r"); ok {
			line, ending = trimmed, "\r\n"
		}
	}
	if out.overlong {
		line = redactedLine
	} else {
		line = out.redact(line)
	}
	out.tail.Write([]byte(line + ending))
	out.pending = out.pending[:0]
	out.overlong = false
}

// proxyStderrRedactor returns nil when stderr needs no proxy credential masking.
func proxyStderrRedactor(env []string) func(string) string {
	var authenticated []string
	for _, entry := range env {
		key, endpoint, ok := strings.Cut(entry, "=")
		if !ok || !proxyEndpointKey(key) {
			continue
		}
		endpoint, ok = authenticatedProxyEndpoint(endpoint)
		if !ok {
			continue
		}
		proxy, err := url.Parse(endpoint)
		if err != nil {
			// An invalid authority can contain userinfo whose forms cannot be determined.
			return func(line string) string {
				if line == "" {
					return ""
				}
				return redactedLine
			}
		}
		if proxy.User == nil {
			continue
		}
		authenticated = append(authenticated, key+"="+endpoint)
	}
	if len(authenticated) == 0 {
		return nil
	}
	return func(line string) string {
		return netproxy.Redact(line, authenticated)
	}
}

func proxyEndpointKey(key string) bool {
	switch strings.ToLower(key) {
	case "http_proxy", "https_proxy", "all_proxy":
		return true
	}
	return false
}

func authenticatedProxyEndpoint(endpoint string) (string, bool) {
	endpoint = strings.TrimSpace(endpoint)
	authority := endpoint
	scheme, rest, hasScheme := strings.Cut(endpoint, "://")
	switch {
	case strings.HasPrefix(endpoint, "//"):
		endpoint, authority = "http:"+endpoint, endpoint[2:]
	case hasScheme && !strings.ContainsAny(scheme, "/?#@"):
		authority = rest
	default:
		endpoint = "http://" + endpoint
	}
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	return endpoint, strings.Contains(authority, "@")
}
