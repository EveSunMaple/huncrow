package gitx

import (
	"encoding/base64"
	"encoding/json"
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

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

const (
	testProxyCapture    = "HUNCROW_GITX_PROXY_CAPTURE"
	testProxyDiagnostic = "HUNCROW_GITX_PROXY_DIAGNOSTIC"
	testProxyUsername   = "fake-user@'/%"
	testProxyPassword   = "fake-pass:@'/%?&!"
)

type gitTestSecrets struct {
	mu         sync.Mutex
	values     map[string][]byte
	reads      int
	beforeRead func()
}

func (s *gitTestSecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		s.values = make(map[string][]byte)
	}
	s.values[key] = slices.Clone(value)
	return nil
}

func (s *gitTestSecrets) Get(key string) ([]byte, error) {
	if s.beforeRead != nil {
		s.beforeRead()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if value, ok := s.values[key]; ok {
		return slices.Clone(value), nil
	}
	return nil, netproxy.ErrSecretNotFound
}

func (s *gitTestSecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func testAuthenticatedGitProxy(t *testing.T) (*netproxy.Service, *gitTestSecrets) {
	t.Helper()
	secrets := &gitTestSecrets{}
	service := gitProxyService(t, secrets)
	cfg := service.Current().Config
	cfg.Mode, cfg.Auth, cfg.Username = settings.ProxyModeHTTP, true, testProxyUsername
	saveGitProxy(t, service, cfg, []byte(testProxyPassword))
	return service, secrets
}

type gitProxyProcessCapture struct{ Args, Env []string }

func runProxyGitTestHelper() int {
	data, err := json.Marshal(gitProxyProcessCapture{Args: os.Args[1:], Env: os.Environ()})
	if err != nil {
		return 2
	}
	if err := os.WriteFile(os.Getenv(testProxyCapture), data, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if os.Getenv(testProxyDiagnostic) == "yes" {
		return writeGitProxyTestDiagnostic()
	}
	return 0
}

func writeGitProxyTestDiagnostic() int {
	endpoint := os.Getenv("HUNCROW_WSL_HTTP_PROXY")
	if endpoint == "" {
		endpoint = os.Getenv("http_proxy")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.User == nil {
		fmt.Fprintln(os.Stderr, "test proxy credentials did not reach the subprocess")
		return 4
	}
	password, _ := parsed.User.Password()
	authorization := base64.StdEncoding.EncodeToString([]byte(parsed.User.Username() + ":" + password))
	fmt.Fprintln(os.Stderr, "connecting through", endpoint)
	fmt.Fprint(os.Stderr, "fatal: Authentication failed for proxy ", parsed.User.Username()+":"+password, "\r")
	fmt.Fprintln(os.Stderr, "Proxy-Authorization: Basic "+authorization)
	return 13
}

func readGitProxyCapture(t *testing.T, path string) gitProxyProcessCapture {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var captured gitProxyProcessCapture
	if err := json.Unmarshal(data, &captured); err != nil {
		t.Fatal(err)
	}
	return captured
}

func processProxyValue(env []string, key string) string {
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		if k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func processHasProxyVar(env []string, key string) bool {
	return slices.ContainsFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, key)
	})
}

func requireGitProxySanitized(t *testing.T, text string) {
	t.Helper()
	encoded := url.UserPassword(testProxyUsername, testProxyPassword).String()
	_, encodedPassword, _ := strings.Cut(encoded, ":")
	encodedUser := url.User(testProxyUsername).String()
	base64Pair := base64.StdEncoding.EncodeToString([]byte(testProxyUsername + ":" + testProxyPassword))
	for _, form := range []string{testProxyUsername, testProxyPassword, encodedUser, encodedPassword, base64Pair} {
		if strings.Contains(text, form) {
			t.Fatal("Git process invocation or diagnostic leaked a proxy credential")
		}
	}
}

func assertGitProxyDiagnostic(t *testing.T, err error, progress []string) {
	t.Helper()
	var exit *exec.ExitError
	if !errors.Is(err, ErrAuthRequired) || !errors.As(err, &exit) || exit.ExitCode() != 13 {
		t.Fatal("Git did not preserve the authentication failure and exit status")
	}
	for _, diagnostic := range []string{err.Error(), string(exit.Stderr), strings.Join(progress, "\n")} {
		requireGitProxySanitized(t, diagnostic)
		if !strings.Contains(diagnostic, "Authentication failed") || !strings.Contains(diagnostic, "[redacted]") {
			t.Fatal("Git diagnostic did not retain the sanitized authentication failure")
		}
	}
}

func testGitProxyNativeProcessEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	helper := gitTestHelper(t, "proxy-env", testProxyCapture+"="+path,
		"http_proxy=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:2", "ALL_PROXY=http://127.0.0.1:3", "NO_PROXY=tool.invalid",
		"GIT_TERMINAL_PROMPT=1", "EXISTING_TOOL_VAR=kept")
	service := gitProxyService(t, nil)
	git := helper.WithProxy(service)
	base := slices.Clone(git.Env)
	for _, mode := range []string{settings.ProxyModeSystem, settings.ProxyModeDirect, settings.ProxyModeSOCKS5} {
		t.Run(mode, func(t *testing.T) {
			cfg := service.Current().Config
			cfg.Mode, cfg.NoProxy = mode, []string{"app.invalid"}
			saveGitProxy(t, service, cfg, nil)
			options := commandOptions{network: true, env: []string{"http_proxy=http://127.0.0.1:4"}}
			if _, err := git.run(t.Context(), "", options, "sample"); err != nil {
				t.Fatal(err)
			}
			capture := readGitProxyCapture(t, path)
			assertNativeGitProxyMode(t, capture.Env, mode)
			if processProxyValue(capture.Env, "GIT_TERMINAL_PROMPT") != "0" || processProxyValue(capture.Env, "EXISTING_TOOL_VAR") != "kept" {
				t.Fatal("proxy environment changed Git flags or unrelated variables")
			}
			if !slices.Equal(git.Env, base) {
				t.Fatal("Git mutated its shared base environment")
			}
		})
	}
}

func assertNativeGitProxyMode(t *testing.T, env []string, mode string) {
	t.Helper()
	for i, key := range gitTestProxyKeys {
		got := processProxyValue(env, key)
		switch mode {
		case settings.ProxyModeDirect:
			if processHasProxyVar(env, key) {
				t.Fatalf("direct left %s in Git's environment", key)
			}
		case settings.ProxyModeSystem:
			want := []string{"http://127.0.0.1:4", "http://127.0.0.1:2", "http://127.0.0.1:3", "tool.invalid,app.invalid"}[i]
			if !strings.HasPrefix(got, want) {
				t.Fatalf("system Git environment did not preserve effective %s", key)
			}
		case settings.ProxyModeSOCKS5:
			if want := []string{"socks5h://127.0.0.1:7894", "socks5h://127.0.0.1:7894", "socks5h://127.0.0.1:7894", "app.invalid"}[i]; !strings.HasPrefix(got, want) {
				t.Fatalf("SOCKS5 Git environment did not override %s", key)
			}
		}
	}
}
