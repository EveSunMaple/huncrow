package acp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

const (
	acpProxyUser              = "proxy-agent@test"
	acpProxyPassword          = `fixture"secret@part-last-line`
	acpProxyMultilinePassword = "fixture\"secret@part\r\nlast-line"
)

func init() { fakeAgentModes["proxy"] = fakeProxyAgent }

func TestACPProxyProcessEnvironment(t *testing.T) {
	service := newACPProxy(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	info := ClientInfo{Name: "test-client", Version: "1"}
	spec := proxyProcessSpec(t)
	before := slices.Clone(spec.Env)
	users := url.UserPassword(acpProxyUser, acpProxyPassword)
	_, encodedPassword, _ := strings.Cut(users.String(), ":")

	t.Run("complete diagnostics and protocol content", func(t *testing.T) {
		conn, err := Start(ctx, spec, info, nil, WithProxy(service))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if !slices.Equal(spec.Env, before) {
			t.Fatal("Start modified the original launch environment")
		}
		err = conn.call(ctx, "test/proxy_error", nil, nil)
		var rpcErr *RPCError
		if !IsAuthRequired(err) || !errors.As(err, &rpcErr) || rpcErr.Message != "proxy rejected [redacted]" || string(rpcErr.Data) != `"[redacted]"` {
			t.Fatalf("unexpected protocol diagnostic classification: %T", err)
		}
		var content string
		if err := conn.call(ctx, "test/proxy_content", nil, &content); err != nil || content != acpProxyPassword {
			t.Fatal("the normal ACP response changed")
		}
		err = conn.call(ctx, "test/proxy_crash", nil, nil)
		checkACPProxyExit(t, err, encodedPassword, "proxy raw: [redacted]\nproxy URL: [redacted]")
	})

	t.Run("truncated diagnostics", func(t *testing.T) {
		conn, err := Start(ctx, spec, info, nil, WithProxy(service))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		checkACPProxyExit(t, conn.call(ctx, "test/proxy_truncated", nil, nil), encodedPassword, "earlier complete reason\nlast complete reason")
	})

	t.Run("start failure retains its type", func(t *testing.T) {
		spec := spec
		spec.Command = filepath.Join(spec.Dir, "missing-"+encodedPassword)
		t.Setenv("PATHEXT", ".EXE") // Keep Windows executable lookup independent of the host.
		_, err := Start(ctx, spec, info, nil, WithProxy(service))
		if runtime.GOOS == "windows" {
			if _, ok := errors.AsType[*exec.Error](err); !ok || !errors.Is(err, exec.ErrNotFound) {
				t.Fatalf("start diagnostic %T did not preserve the executable lookup error", err)
			}
		} else if _, ok := errors.AsType[*os.PathError](err); !ok || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("start diagnostic %T did not preserve the missing path error", err)
		}
		if strings.Contains(err.Error(), encodedPassword) || !strings.Contains(err.Error(), "acp: start agent") {
			t.Fatal("start diagnostic leaked the encoded password or omitted startup context")
		}
	})

	t.Run("nil environment inherits and empty remains explicit", func(t *testing.T) {
		const inherited = "HUNCROW_TEST_TOOL_ENV=inherited"
		t.Setenv("HUNCROW_TEST_TOOL_ENV", "inherited")
		spec := spec
		spec.Env = nil
		cmd, err := agentCommand(ctx, spec, service)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(cmd.Env, inherited) || runtime.GOOS != "windows" && !slices.Contains(cmd.Env, "PWD="+spec.Dir) {
			t.Fatal("nil environment lost os/exec inheritance")
		}
		spec.Env = []string{}
		cmd, err = agentCommand(ctx, spec, service)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(cmd.Env, inherited) {
			t.Fatal("explicit empty environment inherited a process variable")
		}
	})
}

func TestACPProxyMultilineCredentialDiagnostics(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	service := newACPProxyWithPassword(t, acpProxyMultilinePassword)
	conn, err := Start(ctx, proxyProcessSpec(t), ClientInfo{Name: "test-client", Version: "1"}, nil, WithProxy(service))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	err = conn.call(ctx, "test/proxy_error", nil, nil)
	var rpcErr *RPCError
	if !IsAuthRequired(err) || !errors.As(err, &rpcErr) || rpcErr.Message != "[redacted]" || string(rpcErr.Data) != `"[redacted]"` {
		t.Fatalf("unexpected multiline protocol diagnostic classification: %T", err)
	}
	_, encodedPassword, _ := strings.Cut(url.UserPassword(acpProxyUser, acpProxyMultilinePassword).String(), ":")
	err = conn.call(ctx, "test/proxy_crash", nil, nil)
	checkACPProxyExit(t, err, encodedPassword, "[redacted]\r\n[redacted]\n[redacted]")
}

func proxyProcessSpec(t *testing.T) LaunchSpec {
	t.Helper()
	spec := fakeSpec(t, "proxy")
	spec.Env = []string{fakeAgentModeEnv + "=proxy", "GORACE=atexit_sleep_ms=0", "HTTP_PROXY=http://old.test", "HUNCROW_TEST_TOOL_ENV=keep"}
	return spec
}

func checkACPProxyExit(t *testing.T, err error, encodedPassword, wantStderr string) {
	t.Helper()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("unexpected process exit diagnostic classification: %T", err)
	}
	text := err.Error()
	if strings.Contains(text, encodedPassword) || strings.Contains(text, `fixture"secret@part`) || strings.Contains(text, "last-line") {
		t.Fatal("process exit diagnostics exposed a proxy credential")
	}
	if !strings.HasSuffix(text, "\nstderr: "+wantStderr) {
		t.Fatal("process exit did not preserve the appropriate safe diagnostic")
	}
}

func fakeProxyAgent(w *testWire) error {
	endpoint := os.Getenv("http_proxy")
	u, err := url.Parse(endpoint)
	if err != nil || u.Host != "proxy.test:7894" || u.User == nil || u.User.Username() != acpProxyUser {
		return errors.New("proxy environment has an unexpected endpoint")
	}
	password, _ := u.User.Password()
	knownPassword := password == acpProxyPassword || password == acpProxyMultilinePassword
	if !knownPassword || os.Getenv("HUNCROW_TEST_TOOL_ENV") != "keep" {
		return errors.New("proxy environment lost the expected credential or tool variable")
	}
	for {
		msg, err := w.receive()
		if err != nil {
			return err
		}
		switch msg.Method {
		case "test/proxy_error":
			err = w.send(testMessage{ID: msg.ID, Error: &RPCError{
				Code: -32000, Message: "proxy rejected " + endpoint,
				Data: testJSON(map[string]string{"cause": password}),
			}})
		case "test/proxy_content":
			err = w.send(testMessage{ID: msg.ID, Result: testJSON(password)})
		case "test/proxy_crash":
			return fmt.Errorf("proxy raw: %s\nproxy URL: %s", password, endpoint)
		case "test/proxy_truncated":
			if _, err := fmt.Fprintln(os.Stderr, "earlier complete reason"); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(os.Stderr, strings.Repeat("x", maxAgentStderrLine)+endpoint); err != nil {
				return err
			}
			return errors.New("last complete reason")
		case "test/proxy_eof":
			if _, err := fmt.Fprint(os.Stderr, "normal final reason"); err != nil {
				return err
			}
			os.Exit(7)
		case "test/proxy_signal", "test/proxy_stop":
			return fakeInterruptedProxyAgent(msg.Method)
		default:
			return errors.New("unexpected proxy fixture request")
		}
		if err != nil {
			return err
		}
	}
}

func fakeInterruptedProxyAgent(method string) error {
	// The final four bytes are a credential fragment below Redact's matcher limit.
	if _, err := fmt.Fprint(os.Stderr, "earlier complete reason\nline"); err != nil {
		return err
	}
	if method == "test/proxy_signal" {
		process, err := os.FindProcess(os.Getpid())
		if err != nil {
			return err
		}
		return process.Kill()
	}
	if err := os.WriteFile("stderr-ready", nil, 0o600); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return errors.New("interrupted agent was not stopped")
}

type acpProxyTestSecrets struct{ sync.Map }

func (s *acpProxyTestSecrets) Get(key string) ([]byte, error) {
	if secret, ok := s.Load(key); ok {
		return []byte(secret.(string)), nil
	}
	return nil, netproxy.ErrSecretNotFound
}

func (s *acpProxyTestSecrets) Set(key string, value []byte) error {
	s.Store(key, string(value))
	return nil
}

func (s *acpProxyTestSecrets) Delete(key string) error {
	s.Map.Delete(key)
	return nil
}

func newACPProxy(t *testing.T) *netproxy.Service {
	t.Helper()
	return newACPProxyWithPassword(t, acpProxyPassword)
}

func newACPProxyWithPassword(t *testing.T, password string) *netproxy.Service {
	t.Helper()
	service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json"), Secrets: &acpProxyTestSecrets{}})
	if err != nil {
		t.Fatal(err)
	}
	current := service.Current()
	config := current.Config
	config.Mode, config.Host, config.Auth, config.Username = settings.ProxyModeHTTP, "proxy.test", true, acpProxyUser
	if _, err := service.Save(t.Context(), netproxy.Draft{BaseRevision: current.Revision, Config: config, Password: []byte(password)}); err != nil {
		t.Fatal(err)
	}
	return service
}
