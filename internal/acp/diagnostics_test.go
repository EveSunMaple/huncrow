package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

func init() { fakeAgentModes["proxy-diagnostic-tail"] = fakeProxyDiagnosticTail }

const proxyFixtureReason = "Authorization: test output from http://proxy.test:7894"

func TestACPProxyStderrTailWithoutCredentials(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, mode := range []string{settings.ProxyModeSystem, settings.ProxyModeDirect, settings.ProxyModeHTTP} {
		t.Run(mode, func(t *testing.T) {
			service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
			if err != nil {
				t.Fatal(err)
			}
			current := service.Current()
			current.Config.Mode, current.Config.Host = mode, "proxy.test"
			if _, err := service.Save(ctx, netproxy.Draft{BaseRevision: current.Revision, Config: current.Config}); err != nil {
				t.Fatal(err)
			}
			spec := fakeSpec(t, "proxy-diagnostic-tail")
			spec.Env = []string{fakeAgentModeEnv + "=proxy-diagnostic-tail", "GORACE=atexit_sleep_ms=0"}
			if mode == settings.ProxyModeDirect {
				spec.Env = append(spec.Env, "HTTP_PROXY=http://a:fixture-password@proxy.test")
			}
			conn, err := Start(ctx, spec, ClientInfo{Name: "test-client", Version: "1"}, nil, WithProxy(service))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			err = conn.call(ctx, "test/crash", nil, nil)
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("expected exit error, got %T", err)
			}
			want := strings.Repeat("x", stderrTailSize-len(proxyFixtureReason)-1) + proxyFixtureReason
			if !strings.HasSuffix(err.Error(), "\nstderr: "+want) {
				t.Fatal("stderr did not retain the verbatim legacy 4 KiB tail")
			}
		})
	}
}

func fakeProxyDiagnosticTail(w *testWire) error {
	if _, err := w.receive(); err != nil {
		return err
	}
	if _, err := fmt.Fprint(os.Stderr, strings.Repeat("x", maxAgentStderrLine+1)); err != nil {
		return err
	}
	return errors.New(proxyFixtureReason)
}

func TestACPProxyStderrEOFAndReadError(t *testing.T) {
	const raw = "earlier complete reason\nproxy-password"
	diagnostics := newAgentDiagnostics([]string{"HTTP_PROXY=fixture-user:proxy-password@proxy.test:7894"})
	var complete stderrTail
	ending, err := diagnostics.copyStderr(&complete, strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if complete.String() != "earlier complete reason" || ending != "[redacted]" {
		t.Fatal("ordinary EOF did not stage the redacted last line for exit status verification")
	}
	var interrupted stderrTail
	src := io.MultiReader(strings.NewReader(raw), iotest.ErrReader(os.ErrClosed))
	ending, err = diagnostics.copyStderr(&interrupted, src)
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("interrupted stderr returned %v, want os.ErrClosed", err)
	}
	if interrupted.String() != "earlier complete reason" || ending != "" {
		t.Fatal("interrupted stderr discarded a complete line or retained an incomplete one")
	}
}

func TestACPProxyStderrProcessTermination(t *testing.T) {
	proxy := newACPProxy(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := func(t *testing.T) (*Conn, LaunchSpec) {
		t.Helper()
		spec := proxyProcessSpec(t)
		conn, err := Start(ctx, spec, ClientInfo{Name: "test-client", Version: "1"}, nil, WithProxy(proxy))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		})
		return conn, spec
	}
	t.Run("ordinary nonzero exit", func(t *testing.T) {
		conn, _ := start(t)
		err := conn.call(ctx, "test/proxy_eof", nil, nil)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 7 || !strings.HasSuffix(err.Error(), "\nstderr: normal final reason") {
			t.Fatal("ordinary process exit lost its final line")
		}
	})
	t.Run("signal exit", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows exit codes do not identify external termination")
		}
		conn, _ := start(t)
		err := conn.call(ctx, "test/proxy_signal", nil, nil)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Exited() || !strings.HasSuffix(err.Error(), "\nstderr: earlier complete reason") {
			t.Fatal("signal exit exposed incomplete output or lost its complete stderr reason")
		}
	})
	t.Run("forced shutdown", func(t *testing.T) {
		conn, spec := start(t)
		callErr := make(chan error, 1)
		go func() { callErr <- conn.call(ctx, "test/proxy_stop", nil, nil) }()
		waitAgentMarker(t, ctx, spec, "stderr-ready")
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		checkTransportError(t, ctx, callErr, ErrClosed)
		if !strings.HasSuffix(conn.Err().Error(), "\nstderr: earlier complete reason") {
			t.Fatal("forced shutdown exposed incomplete output or lost its complete stderr reason")
		}
	})
}

func TestACPProxyStderrRedactsBeforeTailTruncation(t *testing.T) {
	diagnostics := newAgentDiagnostics([]string{"HTTP_PROXY=fixture-user:proxy-password@proxy.test:7894"})
	suffix := strings.Repeat("x", stderrTailSize-7) + "\n"
	var tail stderrTail
	if _, err := diagnostics.copyStderr(&tail, strings.NewReader("failure: proxy-password"+suffix)); err != nil {
		t.Fatal(err)
	}
	want := "failure: [redacted]" + suffix
	if string(tail) != want[len(want)-stderrTailSize:] {
		t.Fatal("stderr tail was trimmed before the complete line could be redacted")
	}
}

func TestACPProxyDiagnosticCredentialDetection(t *testing.T) {
	for _, tt := range []struct {
		name, env string
		want      bool
	}{
		{"unrelated variable", "NO_PROXY=user:pass@proxy.test", false},
		{"at sign in a path", "HTTP_PROXY=http://proxy.test/path@id", false},
		{"authority with no scheme", "ALL_PROXY=fixture-user@proxy.test", true},
		{"network path reference", "https_proxy=//fixture-user@proxy.test", true},
		{"malformed userinfo", "HTTP_PROXY=http://fixture-user:%z@proxy.test", true},
		{"mixed case key", "hTtP_pRoXy=http://fixture-user@proxy.test", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newAgentDiagnostics([]string{tt.env})
			const diagnostic = "fixture-user"
			if got := d.text(diagnostic); (got != diagnostic) != tt.want {
				t.Fatal("unexpected diagnostic redaction decision")
			}
		})
	}
}
