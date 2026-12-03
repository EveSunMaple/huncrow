package format

import (
	"context"
	"errors"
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

const formatProxyPassword = "test:pass@word/%"

func TestRunProxyProcessEnvironment(t *testing.T) {
	var secrets formatProxySecrets
	proxy, err := netproxy.New(netproxy.Options{
		Path: filepath.Join(t.TempDir(), "settings.json"), Secrets: &secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	job := formatterTestJob(t, "proxy-env")
	job.Env = []string{
		"HUNCROW_FORMAT_HELPER=1", "GORACE=atexit_sleep_ms=0", "HUNCROW_FORMAT_VALUE=base",
		"http_proxy=http://base.invalid", "all_proxy=http://fallback.invalid", "NO_PROXY=base.invalid",
	}
	job.Formatter.Env = map[string]string{"http_proxy": "http://tool.invalid", "HUNCROW_FORMAT_VALUE": "tool"}
	job.Proxy = proxy
	base := slices.Clone(job.Env)
	const bypass = "skip.invalid,localhost,127.0.0.1,::1,127.0.0.0/8"
	for _, tc := range []struct {
		mode, http, https, all, noProxy string
	}{
		{settings.ProxyModeSystem, "http://tool.invalid", "http://fallback.invalid", "http://fallback.invalid", "base.invalid," + bypass},
		{settings.ProxyModeDirect, "", "", "", ""},
		{settings.ProxyModeSOCKS5, "socks5h", "socks5h", "socks5h", bypass},
		{settings.ProxyModeHTTP, "http", "http", "http", bypass},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			saveFormatterProxy(t, proxy, tc.mode)
			if tc.mode == settings.ProxyModeHTTP || tc.mode == settings.ProxyModeSOCKS5 {
				endpoint := tc.http + "://test%40user:test%3Apass%40word%2F%25@manual.invalid:7894"
				tc.http, tc.https, tc.all = endpoint, endpoint, endpoint
			}
			want := strings.Join([]string{tc.http, tc.https, tc.all, tc.noProxy, "tool"}, "\n")
			got, err := Run(t.Context(), job)
			if err != nil || got != want {
				t.Fatalf("formatter environment or stdout changed for %s: %v", tc.mode, err)
			}
		})
	}
	if !slices.Equal(job.Env, base) || job.Formatter.Env["http_proxy"] != "http://tool.invalid" {
		t.Fatal("formatter modified its input environment")
	}
	t.Run("diagnostics", func(t *testing.T) {
		saveFormatterProxy(t, proxy, settings.ProxyModeHTTP)
		job.Env = append(job.Env, "HUNCROW_FORMAT_PROXY_CHILD_MARKER="+filepath.Join(t.TempDir(), "started"))
		const reason = "formatter failed\n"
		longTail := strings.Repeat("x", stderrTailSize-len(reason)-1) + "\n" + reason
		for _, tc := range []struct{ action, stderr string }{
			{"proxy-fail", "proxy [redacted]\npassword [redacted]\nuserinfo [redacted]\n" + reason},
			{"proxy-truncated", longTail},
			{"proxy-overlong", "[redacted]\n" + reason},
			{"proxy-interrupted", reason},
		} {
			job.Formatter.Command[3] = tc.action
			got, err := Run(t.Context(), job)
			var failure *RunError
			var exit *exec.ExitError
			if got != "" || !errors.As(err, &failure) || !errors.As(err, &exit) ||
				failure.ExitCode != 17 || failure.Stderr != tc.stderr ||
				strings.Contains(err.Error(), formatProxyPassword) {
				t.Fatalf("formatter did not preserve the typed exit or redact %s diagnostic", tc.action)
			}
		}
		job.Formatter.Command[3] = "proxy-timeout"
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := Run(ctx, job)
		var failure *RunError
		if !errors.As(err, &failure) || !errors.Is(err, context.DeadlineExceeded) || failure.Stderr != reason {
			t.Fatal("timeout lost the complete formatter diagnostic or exposed an incomplete credential")
		}
		if runtime.GOOS != "windows" {
			job.Formatter.Command[3] = "proxy-signal"
			_, err := Run(t.Context(), job)
			var exit *exec.ExitError
			if !errors.As(err, &failure) || !errors.As(err, &exit) || exit.Exited() || failure.Stderr != reason {
				t.Fatal("signal lost the complete formatter diagnostic or exposed an incomplete credential")
			}
		}
	})
	t.Run("missing credential", func(t *testing.T) {
		saveFormatterProxy(t, proxy, settings.ProxyModeHTTP)
		secrets.Clear()
		_, err := Run(t.Context(), job)
		var failure *RunError
		var diagnostic *netproxy.Error
		if !errors.As(err, &failure) || !errors.As(err, &diagnostic) || failure.ExitCode != -1 ||
			diagnostic.Kind != netproxy.KindCredentialMissing {
			t.Fatal("formatter did not return the typed credential error before launching")
		}
	})
}

func TestRunProxyStderrWithoutCredentials(t *testing.T) {
	proxy, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	job := formatterTestJob(t, "fail")
	job.Env = []string{"HUNCROW_FORMAT_HELPER=1", "GORACE=atexit_sleep_ms=0"}
	_, baseline := Run(t.Context(), job)
	var baseFailure *RunError
	if !errors.As(baseline, &baseFailure) || len(baseFailure.Stderr) != stderrTailSize {
		t.Fatal("formatter baseline did not return the full diagnostic tail")
	}
	job.Proxy = proxy
	for _, mode := range []string{settings.ProxyModeSystem, settings.ProxyModeDirect, settings.ProxyModeHTTP, settings.ProxyModeSOCKS5} {
		t.Run(mode, func(t *testing.T) {
			current := proxy.Current()
			current.Config.Mode = mode
			if _, err := proxy.Save(t.Context(), netproxy.Draft{Config: current.Config, BaseRevision: current.Revision}); err != nil {
				t.Fatal(err)
			}
			_, err := Run(t.Context(), job)
			var failure *RunError
			var exit *exec.ExitError
			if !errors.As(err, &failure) || !errors.As(err, &exit) || failure.ExitCode != baseFailure.ExitCode ||
				failure.Stderr != baseFailure.Stderr || err.Error() != baseline.Error() {
				t.Fatal("credential-free proxy changed the byte tail or formatter error")
			}
		})
	}
}

func TestRunProxyStderrSchemelessAndMultilineCredentials(t *testing.T) {
	const reason = "formatter failed"
	for _, tc := range []struct{ name, endpoint, stderr, want string }{
		{"schemeless", "fixture:encoded%3Asecret@proxy.invalid", "encoded:secret\n" + reason, "[redacted]\n" + reason},
		{"escaped newline", "http://fixture:firstpiece%0D%0Asecondpiece@proxy.invalid",
			"firstpiece\r\nsecondpiece\nfirstpiece%0D%0Asecondpiece\n" + reason,
			"[redacted]\r\n[redacted]\n[redacted]\n[redacted]"},
		{"path contains at", "http://proxy.invalid:bad/path@description", "Authorization: show\n" + reason, "Authorization: show\n" + reason},
		{"malformed userinfo", "http://fixture:bad%ZZcredential@proxy.invalid", "bad%ZZcredential\n", "[redacted]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := formatterTestJob(t, "proxy-stderr")
			job.Env = []string{"HUNCROW_FORMAT_HELPER=1", "GORACE=atexit_sleep_ms=0",
				"HtTpS_PrOxY=" + tc.endpoint, "HUNCROW_FORMAT_TEST_STDERR=" + tc.stderr}
			_, err := Run(t.Context(), job)
			var failure *RunError
			if !errors.As(err, &failure) || failure.ExitCode != 17 || failure.Stderr != tc.want {
				t.Fatal("formatter lost safe diagnostics or exposed credentials")
			}
		})
	}
}

func saveFormatterProxy(t *testing.T, proxy *netproxy.Service, mode string) {
	t.Helper()
	current := proxy.Current()
	cfg := current.Config
	cfg.Mode, cfg.Host, cfg.NoProxy = mode, "manual.invalid", []string{"skip.invalid"}
	draft := netproxy.Draft{Config: cfg, BaseRevision: current.Revision}
	if mode == settings.ProxyModeHTTP || mode == settings.ProxyModeSOCKS5 {
		draft.Config.Auth, draft.Config.Username = true, "test@user"
		draft.Password = []byte(formatProxyPassword)
	}
	if _, err := proxy.Save(t.Context(), draft); err != nil {
		t.Fatal(err)
	}
}

func proxyFormatterTestProcess(t *testing.T, action string, args []string) {
	t.Helper()
	if len(args) != 0 {
		t.Fatal("formatter proxy data reached argv")
	}
	endpoint := os.Getenv("http_proxy")
	switch action {
	case "proxy-env":
		os.Stdout.WriteString(strings.Join([]string{endpoint, os.Getenv("HTTPS_PROXY"),
			os.Getenv("ALL_PROXY"), os.Getenv("NO_PROXY"), os.Getenv("HUNCROW_FORMAT_VALUE")}, "\n"))
	case "proxy-stderr":
		os.Stderr.WriteString(os.Getenv("HUNCROW_FORMAT_TEST_STDERR"))
		os.Exit(17)
	case "proxy-fail", "proxy-truncated", "proxy-overlong", "proxy-interrupted", "proxy-timeout", "proxy-signal":
		proxy, err := url.Parse(endpoint)
		if err != nil || proxy.User == nil {
			t.Fatal("formatter received an invalid authenticated proxy")
		}
		password, _ := proxy.User.Password()
		switch action {
		case "proxy-truncated":
			os.Stderr.WriteString(endpoint + strings.Repeat("x", stderrTailSize*2) + "\nformatter failed\n")
		case "proxy-overlong":
			os.Stderr.WriteString(endpoint + strings.Repeat("x", 64<<10) + "\nformatter failed\n")
		case "proxy-interrupted", "proxy-timeout", "proxy-signal":
			os.Stderr.WriteString("formatter failed\n" + password[:4])
			interruptProxyFormatter(t, action)
		default:
			os.Stderr.WriteString("proxy " + endpoint + "\npassword " + password +
				"\nuserinfo " + proxy.User.String() + "\nformatter failed\n")
		}
		os.Exit(17)
	}
}

func interruptProxyFormatter(t *testing.T, action string) {
	t.Helper()
	switch action {
	case "proxy-interrupted":
		startFormatterChild(t, "orphan-child", os.Getenv("HUNCROW_FORMAT_PROXY_CHILD_MARKER"))
	case "proxy-timeout":
		time.Sleep(20 * time.Second)
	case "proxy-signal":
		process, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		if err := process.Kill(); err != nil {
			t.Fatal(err)
		}
	}
}

type formatProxySecrets struct{ sync.Map }

func (s *formatProxySecrets) Get(key string) ([]byte, error) {
	if value, ok := s.Load(key); ok {
		return slices.Clone(value.([]byte)), nil
	}
	return nil, netproxy.ErrSecretNotFound
}

func (s *formatProxySecrets) Set(key string, value []byte) error {
	s.Store(key, slices.Clone(value))
	return nil
}

func (s *formatProxySecrets) Delete(key string) error {
	s.Map.Delete(key)
	return nil
}
