package netproxy

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxySystemResolution(t *testing.T) {
	for _, names := range proxyEnvKeys {
		for _, name := range names {
			t.Setenv(name, "")
		}
	}
	t.Run("ALL fills both protocols", func(t *testing.T) {
		client := systemEnvironmentClient(t, []string{"ALL_PROXY=all.test:8888"})
		checkPolicyProxy(t, client, "http://"+probeHost, "all.test:8888")
		checkPolicyProxy(t, client, "https://"+probeHost, "all.test:8888")
	})
	t.Run("each protocol prefers a non-empty lowercase value", func(t *testing.T) {
		client := systemEnvironmentClient(t, []string{
			"HTTP_PROXY=http://upper.test:7000", "http_proxy=http://lower.test:8000/",
			"HTTPS_PROXY=https://secure.test:8443", "https_proxy=", "ALL_PROXY=socks5://all.test:1080",
		})
		checkPolicyProxy(t, client, "http://"+probeHost, "lower.test:8000")
		proxy, err := checkPolicyEndpoint(t, client, "https://"+probeHost)
		if err != nil || proxy == nil || proxy.Scheme != "https" || proxy.Host != "secure.test:8443" {
			t.Fatalf("HTTPS did not select the explicit HTTPS endpoint: %v", err)
		}
	})
	t.Run("NO_PROXY alone disables further fallback", func(t *testing.T) {
		t.Setenv("http_proxy", "http://process.test:8000")
		client := systemEnvironmentClient(t, []string{"no_proxy=.corp.test"})
		checkPolicyProxy(t, client, "http://"+probeHost, "")
		checkPolicyProxy(t, client, "http://sub.corp.test", "")
	})
	t.Run("inherited bypass keeps subdomain and port matching", func(t *testing.T) {
		client := systemEnvironmentClient(t, []string{"all_proxy=http://chosen.test:8000", "no_proxy=.corp.test,exact.test:81"})
		checkPolicyProxy(t, client, "http://sub.corp.test", "")
		checkPolicyProxy(t, client, "http://corp.test", "chosen.test:8000")
		checkPolicyProxy(t, client, "http://exact.test:81", "")
		checkPolicyProxy(t, client, "http://exact.test", "chosen.test:8000")
	})
	t.Run("inherited star bypasses malformed endpoints", func(t *testing.T) {
		client := systemEnvironmentClient(t, []string{"http_proxy=socks4://ignored.test:1080", "no_proxy=corp.test, *,unused.test"})
		checkPolicyProxy(t, client, "http://"+probeHost, "")
	})
	t.Run("malformed or unsupported endpoint produces a safe error", testInvalidProxyEndpoints)
	t.Run("process environment if login environment has no override", func(t *testing.T) {
		t.Setenv("https_proxy", "https://process.test:8443")
		client := systemEnvironmentClient(t, []string{"PATH=/bin"})
		checkPolicyProxy(t, client, "https://"+probeHost, "process.test:8443")
		checkPolicyProxy(t, client, "http://"+probeHost, "")
	})
	t.Run("process fallback emits a fixed diagnostic", testProcessProxyFallback)
	t.Run("native resolver runs per target after overrides and bypass", testNativeProxyResolution)
}

func systemEnvironmentClient(t *testing.T, env []string) *http.Client {
	t.Helper()
	var reads atomic.Int32
	service := newPolicyService(t, Options{
		Environment: func(context.Context) ([]string, error) {
			reads.Add(1)
			return env, nil
		},
		SystemProxy: func(*http.Request) (*url.URL, error) {
			t.Error("explicit proxy environment reached the native resolver")
			return nil, nil
		},
	})
	client, err := service.Current().Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		client.CloseIdleConnections()
		if count := reads.Load(); count != 1 {
			t.Errorf("read login environment %d times; want 1", count)
		}
	})
	return client
}

func testInvalidProxyEndpoints(t *testing.T) {
	for label, value := range map[string]string{
		"scheme":            "socks4://account:diagnostic-secret@proxy.test:1080",
		"path":              "http://account:diagnostic-secret@proxy.test:80/private",
		"encoded separator": "http://proxy.test:80/%2f",
		"query":             "http://proxy.test:80?token=diagnostic-secret",
		"empty query":       "http://proxy.test:80?",
		"fragment":          "http://proxy.test:80#",
		"empty host":        "http://account:diagnostic-secret@:80",
		"invalid port":      "http://proxy.test:0",
		"large port":        "http://proxy.test:65536",
		"empty port":        "http://proxy.test:",
		"host punctuation":  "http://!.test:80",
		"empty DNS label":   "http://proxy..test:80",
		"malformed IPv6":    "http://[bad.test]:80",
	} {
		t.Run(label, func(t *testing.T) {
			client := systemEnvironmentClient(t, []string{"all_proxy=" + value, "https_proxy=https://valid.test:443"})
			_, err := checkPolicyEndpoint(t, client, "http://"+probeHost)
			requireProxyError(t, err, KindConfig, "all_proxy")
			if strings.Contains(err.Error(), "diagnostic-secret") || errors.Unwrap(err) != nil {
				t.Fatal("configuration error exposed its raw input or a raw cause")
			}
			checkPolicyProxy(t, client, "https://"+probeHost, "valid.test:443")
		})
	}
}

func TestProxySystemSOCKSCredentialLength(t *testing.T) {
	const proxyAddress = "proxy.test:1080"
	utf8Password255 := url.UserPassword("user", strings.Repeat("é", 127)+"x").String()
	utf8Password256 := url.UserPassword("user", strings.Repeat("é", 128)).String()
	utf8Username256 := url.UserPassword(strings.Repeat("é", 128), "password").String()
	for _, tc := range []struct {
		name, envKey, targetScheme, proxyScheme, userinfo, errorField string
	}{
		{"255-byte encoded token", "HTTP_PROXY", "http", "socks5", strings.Repeat("%41", 255), ""},
		{"256-byte encoded token", "HTTP_PROXY", "http", "socks5", strings.Repeat("%41", 256), "http_proxy"},
		{"255-byte UTF-8 password", "HTTPS_PROXY", "https", "socks5h", utf8Password255, ""},
		{"256-byte UTF-8 password", "HTTPS_PROXY", "https", "socks5h", utf8Password256, "https_proxy"},
		{"256-byte UTF-8 username from ALL_PROXY", "ALL_PROXY", "http", "socks5h", utf8Username256, "all_proxy"},
		{"HTTP accepts longer credentials", "ALL_PROXY", "http", "http", "user:" + strings.Repeat("%41", 256), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newPolicyService(t, Options{
				Environment: func(context.Context) ([]string, error) {
					endpoint := tc.proxyScheme + "://" + tc.userinfo + "@" + proxyAddress
					return []string{tc.envKey + "=" + endpoint}, nil
				},
			})
			var attempts atomic.Int32
			base := &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
				attempts.Add(1)
				if address != proxyAddress {
					t.Error("dial did not target the configured proxy")
				}
				return nil, &net.OpError{Op: "dial", Err: errors.New("test dial stopped")}
			}}
			draft := probeDraft(t, service, settings.ProxyModeSystem, "", tc.targetScheme+"://"+probeHost)
			result, err := service.test(t.Context(), draft, base)
			if tc.errorField == "" {
				requireProbe(t, result, err, RouteSystem, 0, KindTCP)
				if got := attempts.Load(); got != 1 {
					t.Fatalf("dial attempts = %d, want 1", got)
				}
				return
			}
			requireProxyError(t, err, KindConfig, tc.errorField)
			if result.Route != RouteSystem || result.StatusCode != 0 || attempts.Load() != 0 {
				t.Fatalf("invalid credentials reached the transport: result %+v, dial attempts %d", result, attempts.Load())
			}
			if err.Error() != "proxy: config ("+tc.errorField+")" || errors.Unwrap(err) != nil {
				t.Fatal("configuration error exposed its raw input or a raw cause")
			}
		})
	}
}

func testProcessProxyFallback(t *testing.T) {
	t.Setenv("http_proxy", "http://process.test:8000")
	var diagnostic bytes.Buffer
	output := log.Writer()
	log.SetOutput(&diagnostic)
	t.Cleanup(func() { log.SetOutput(output) })
	service := newPolicyService(t, Options{
		Environment: func(context.Context) ([]string, error) {
			return []string{"http_proxy=http://partial.test:8888"}, errors.New(testPassword)
		},
	})
	client, err := service.Current().Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	checkPolicyProxy(t, client, "http://"+probeHost, "process.test:8000")
	if !strings.Contains(diagnostic.String(), "using process environment") || strings.Contains(diagnostic.String(), testPassword) {
		t.Fatal("fallback diagnostic was missing or disclosed an unsafe resolver error")
	}
}

func testNativeProxyResolution(t *testing.T) {
	var called atomic.Int32
	service := newPolicyService(t, Options{
		SystemProxy: func(req *http.Request) (*url.URL, error) {
			called.Add(1)
			switch req.URL.Hostname() {
			case "a.test":
				return &url.URL{Scheme: "http", Host: "a-proxy.test:8000"}, nil
			case "b.test":
				return &url.URL{Scheme: "socks5", Host: "b-proxy.test:1080"}, nil
			case "resolver-error.test":
				return nil, errors.New(testPassword)
			default:
				return nil, nil
			}
		},
	})
	draft := edit(service.Current())
	draft.Config.NoProxy = []string{"corp.test"}
	client, err := saveProxy(t, service, draft).Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	checkPolicyProxy(t, client, "http://sub.corp.test", "")
	checkPolicyProxy(t, client, "http://sub.localhost", "")
	checkPolicyProxy(t, client, "http://a.test/one", "a-proxy.test:8000")
	checkPolicyProxy(t, client, "http://b.test/two", "b-proxy.test:1080")
	checkPolicyProxy(t, client, "https://other.test", "")
	_, err = checkPolicyEndpoint(t, client, "https://resolver-error.test")
	requireProxyError(t, err, KindConfig, "systemProxy")
	if called.Load() != 4 || strings.Contains(err.Error(), testPassword) {
		t.Fatal("resolver did not run per eligible destination or disclosed an unsafe error")
	}
}
