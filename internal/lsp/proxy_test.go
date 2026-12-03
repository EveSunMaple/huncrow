package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

const proxyTestPassword = "test@proxy:password"

type proxyTestSecrets struct{ values sync.Map }

func (s *proxyTestSecrets) Get(key string) ([]byte, error) {
	value, ok := s.values.Load(key)
	if !ok {
		return nil, netproxy.ErrSecretNotFound
	}
	return bytes.Clone(value.([]byte)), nil
}

func (s *proxyTestSecrets) Set(key string, value []byte) error {
	s.values.Store(key, bytes.Clone(value))
	return nil
}

func (s *proxyTestSecrets) Delete(key string) error {
	s.values.Delete(key)
	return nil
}

func newProxyTestService(t *testing.T) (*netproxy.Service, *proxyTestSecrets) {
	t.Helper()
	secrets := new(proxyTestSecrets)
	service, err := netproxy.New(netproxy.Options{
		Path: filepath.Join(t.TempDir(), "settings.json"), Secrets: secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, secrets
}

func saveProxyTestConfig(t *testing.T, service *netproxy.Service, mode, password string) string {
	t.Helper()
	current := service.Current()
	config := current.Config
	config.Mode = mode
	config.Auth = false
	if mode == settings.ProxyModeHTTP || mode == settings.ProxyModeSOCKS5 {
		config.Host, config.Port, config.Auth, config.Username = "127.0.0.1", 17890, true, "proxy@user"
	}
	_, err := service.Save(t.Context(), netproxy.Draft{
		BaseRevision: current.Revision, Config: config, Password: []byte(password),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !config.Auth {
		return ""
	}
	scheme := "http"
	if mode == settings.ProxyModeSOCKS5 {
		scheme = "socks5h"
	}
	endpoint := url.URL{Scheme: scheme, Host: net.JoinHostPort(config.Host, strconv.Itoa(config.Port)),
		User: url.UserPassword(config.Username, password)}
	return endpoint.String()
}

func TestManagerProxyOnNextLaunch(t *testing.T) {
	root := t.TempDir()
	service, secrets := newProxyTestService(t)
	firstProxy := saveProxyTestConfig(t, service, settings.ProxyModeHTTP, proxyTestPassword)
	logMessage, err := json.Marshal(map[string]any{"type": 2, "message": "proxy warning: " + firstProxy})
	if err != nil {
		t.Fatal(err)
	}
	spec, transcript := fakeProbeSpec(t, fakeConfig{
		EnvironmentKeys: []string{"http_proxy", "HUNCROW_TEST_PROBE"}, ProxyDiagnostics: true,
		CrashAt: 2, CrashFirstOnly: true,
		QueryEvents: [][]rpcMessage{{{Version: "2.0", Method: "window/showMessage", Params: logMessage}}},
	})
	spec.Name, spec.Languages = "fake", []string{"go"}
	spec.Env = append(spec.Env, "http_proxy=http://overlay.invalid")
	m := NewManager(root, []string{"http_proxy=http://base.invalid"}, []ServerSpec{spec})
	cleanupManager(t, m)
	m.SetProxy(service)
	var log lockedLog
	m.SetLog(&log)
	messages := make(chan ServerMessage, 8)
	m.OnMessage(func(msg ServerMessage) { messages <- msg })
	path := filepath.Join(root, "file.go")
	m.Open(path, "go", 1, "a")
	managerReady(t, m)
	assertProxyBoots(t, transcript, firstProxy)

	saveProxyTestConfig(t, service, settings.ProxyModeDirect, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := m.Hover(ctx, path, 0); err != nil {
		t.Fatalf("existing server: %v", err)
	}
	select {
	case got := <-messages:
		if got.Message != "proxy warning: [redacted]" {
			t.Fatalf("window notification was not redacted by the running process's environment")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertProxyBoots(t, transcript, firstProxy)
	if _, err := m.Hover(ctx, path, 0); err == nil {
		t.Fatal("expected the original server to crash")
	}
	waitFor(t, 5*time.Second, "new automatic launch", func() bool {
		status := m.Status()[0]
		return status.State == Ready && status.Restarts == 1
	})
	assertProxyBoots(t, transcript, firstProxy, "")
	assertProxyDiagnostic(t, log.String(), "endpoint: [redacted]")
	assertProxyDiagnostic(t, log.String(), "encoded: [redacted]")

	manualProxy := saveProxyTestConfig(t, service, settings.ProxyModeSOCKS5, "another:password@secret")
	if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	managerReady(t, m)
	assertProxyBoots(t, transcript, firstProxy, "", manualProxy)

	secrets.values.Clear()
	if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "failed proxy preparation", func() bool { return m.Status()[0].State == Crashed })
	if got := m.Status()[0]; !strings.Contains(got.Err, netproxy.KindCredentialMissing) || got.Restarts != 0 {
		t.Fatalf("launch failure status = %+v", got)
	}
	assertProxyBoots(t, transcript, firstProxy, "", manualProxy)
}

func TestProbeProxyProcessEnvironment(t *testing.T) {
	service, secrets := newProxyTestService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	base := []string{"http_proxy=http://base.invalid", "HUNCROW_TEST_PROBE=base"}
	spec, transcript := fakeProbeSpec(t, fakeConfig{EnvironmentKeys: []string{"http_proxy", "HUNCROW_TEST_PROBE"}})
	spec.Env = append(spec.Env, "http_proxy=http://overlay.invalid")
	options := ProbeOptions{Env: base, Spec: spec, Proxy: service}
	if _, err := ProbeWithOptions(ctx, options); err != nil {
		t.Fatal(err)
	}
	assertProxyBoots(t, transcript, "http://overlay.invalid")
	assertFakeProbeExited(t, transcript)

	endpoint := saveProxyTestConfig(t, service, settings.ProxyModeHTTP, proxyTestPassword)
	options.Spec, transcript = fakeProbeSpec(t, fakeConfig{ProbeMode: "reject", ProxyDiagnostics: true,
		EnvironmentKeys: []string{"http_proxy", "HUNCROW_TEST_PROBE"}})
	_, err := ProbeWithOptions(ctx, options)
	failure := assertProbeError(t, err, ProbeRejected)
	var rpcFailure *rpcError
	if !errors.As(failure, &rpcFailure) || rpcFailure.Code != -32603 {
		t.Fatalf("probe did not retain the RPC failure code")
	}
	assertProxyDiagnostic(t, failure.Error(), "initialization rejected: [redacted]")
	assertProxyDiagnostic(t, failure.Stderr, "last proxy diagnostic")
	if len(failure.Stderr) > stderrTailSize {
		t.Fatalf("probe returned %d bytes of stderr", len(failure.Stderr))
	}
	assertProxyBoots(t, transcript, endpoint)
	assertFakeProbeExited(t, transcript)

	secrets.values.Clear()
	_, err = ProbeWithOptions(ctx, options)
	failure = assertProbeError(t, err, ProbeStartFailed)
	var proxyFailure *netproxy.Error
	if !errors.As(failure, &proxyFailure) || proxyFailure.Kind != netproxy.KindCredentialMissing || failure.Stderr != "" {
		t.Fatalf("probe start failure = %v", failure)
	}
	assertProxyBoots(t, transcript, endpoint)
}

func TestProbeMultilineProxyCredentialIsRedacted(t *testing.T) {
	service, _ := newProxyTestService(t)
	saveProxyTestConfig(t, service, settings.ProxyModeHTTP, "hidden-prefix\r\nhidden-suffix")
	spec, _ := fakeProbeSpec(t, fakeConfig{ProbeMode: "reject", ProxyDiagnostics: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := ProbeWithOptions(ctx, ProbeOptions{Spec: spec, Proxy: service})
	failure := assertProbeError(t, err, ProbeRejected)
	for _, diagnostic := range []string{failure.Stderr, failure.Error()} {
		if !strings.Contains(diagnostic, hiddenDiagnostic) || strings.Contains(diagnostic, "hidden-") ||
			strings.Contains(diagnostic, "%0D%0A") {
			t.Fatal("probe returned part of a multiline credential")
		}
	}
}

func TestProbePreservesLongStderrWithoutProxyCredentials(t *testing.T) {
	service, _ := newProxyTestService(t)
	spec, _ := fakeProbeSpec(t, fakeConfig{ProbeMode: "reject", LongDiagnostic: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const tail = " last unauthenticated diagnostic"
	for _, base := range [][]string{
		{},
		{"http_proxy=http://proxy.invalid/path@domain.invalid"},
	} {
		_, err := ProbeWithOptions(ctx, ProbeOptions{Env: base, Spec: spec, Proxy: service})
		failure := assertProbeError(t, err, ProbeRejected)
		want := strings.Repeat("x", stderrTailSize-len(tail)-1) + tail
		if failure.Stderr != want {
			t.Fatalf("stderr has %d bytes, want the original four KiB tail", len(failure.Stderr))
		}
	}
	saveProxyTestConfig(t, service, settings.ProxyModeDirect, "")
	base := []string{"http_proxy=http://fixture:long-password@proxy.invalid"}
	_, err := ProbeWithOptions(ctx, ProbeOptions{Env: base, Spec: spec, Proxy: service})
	failure := assertProbeError(t, err, ProbeRejected)
	if !strings.HasSuffix(failure.Stderr, tail) || len(failure.Stderr) != stderrTailSize-1 {
		t.Fatal("direct mode lost the unauthenticated stderr tail")
	}
}

func TestProcessRedactorDetectsProxyAuthorityCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, entry string
		redacts     bool
	}{
		{"bare authority", "http_proxy=user:long-password@host:8080", true},
		{"scheme-relative authority", "all_proxy=//user:long-password@host:8080", true},
		{"path includes a scheme", "https_proxy=user:long-password@host:8080/http://test.invalid", true},
		{"malformed escaping", "ALL_PROXY=http://user:long-password%GG@host", true},
		{"at sign in path", "HTTP_PROXY=http://host:8080/path@name", false},
		{"at sign in bare query", "https_proxy=host:8080?q=user@host", false},
		{"at sign in fragment", "all_proxy=http://host:8080/#user@host", false},
		{"ignored variable", "NO_PROXY=user:long-password@host", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redact := processRedactor([]string{tc.entry})
			if (redact != nil) != tc.redacts {
				t.Fatal("selected the wrong diagnostic path for proxy userinfo")
			}
			if redact != nil && strings.Contains(redact("error: long-password"), "long-password") {
				t.Fatal("diagnostic retained the password")
			}
		})
	}
}

func assertProxyBoots(t *testing.T, transcript string, want ...string) {
	t.Helper()
	boots := matchingEvents(t, transcript, "start")
	if len(boots) != len(want) {
		t.Fatalf("started %d processes, want %d", len(boots), len(want))
	}
	for i, boot := range boots {
		env := decodeParams[map[string]string](t, boot)
		if env["http_proxy"] != want[i] || env["HUNCROW_TEST_PROBE"] != "overlay" {
			t.Errorf("launch %d received the wrong effective environment", i+1)
		}
	}
}

func assertProxyDiagnostic(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) || strings.Contains(got, "proxy:password") ||
		strings.Contains(got, "proxy%3Apassword") || strings.Contains(got, "proxy%3apassword") ||
		strings.Contains(got, "proxy%40user") {
		t.Fatalf("diagnostic is missing %q or contains a credential", want)
	}
}
