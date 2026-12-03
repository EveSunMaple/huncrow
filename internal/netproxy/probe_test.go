package netproxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxyDraftHTTP(t *testing.T) {
	t.Run("forward HEAD, statuses, temporary and saved authentication", testHTTPProbeStatuses)
	t.Run("CONNECT 407 and tunneled origin 407", testHTTPProbeConnect)
	t.Run("direct, loopback and user bypass need no password", testHTTPProbeBypass)
}

func testHTTPProbeStatuses(t *testing.T) {
	var calls atomic.Int32
	target := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.Header.Get("Authorization") != "" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("origin did not get a credential-free HEAD")
		}
		calls.Add(1)
		switch r.URL.Path {
		case "/first":
			w.Header().Set("Location", "/second")
			w.WriteHeader(http.StatusFound)
		case "/broken-location":
			w.Header().Set("Location", "http://[")
			w.WriteHeader(http.StatusFound)
		case "/unauthorized":
			w.WriteHeader(http.StatusUnauthorized)
		case "/invalid-method":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/second":
			t.Error("probe automatically followed a redirect")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	proxy := probeHTTPProxy(t, target, func(r *http.Request) int {
		if r.URL.Path == "/proxy-auth" {
			return http.StatusProxyAuthRequired
		}
		if !hasProbeBasicAuth(r) {
			t.Error("HTTP proxy did not receive the expected Basic authorization")
			return http.StatusProxyAuthRequired
		}
		return 0
	})
	path := filepath.Join(t.TempDir(), "settings.json")
	secrets := newMemorySecrets()
	service := newProxy(t, path, secrets)
	draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), "http://"+probeHost))
	saved := saveProxy(t, service, draft)
	diskBefore := readProxyBytes(t, path)

	for _, tc := range []struct {
		path, kind string
		status     int
	}{
		{"/ok", "", http.StatusNoContent},
		{"/first", "", http.StatusFound},
		{"/broken-location", "", http.StatusFound},
		{"/unauthorized", KindHTTPStatus, http.StatusUnauthorized},
		{"/invalid-method", KindHTTPStatus, http.StatusMethodNotAllowed},
		{"/unavailable", KindHTTPStatus, http.StatusServiceUnavailable},
		{"/proxy-auth", KindAuth, http.StatusProxyAuthRequired},
	} {
		t.Run(tc.path[1:], func(t *testing.T) {
			draft := edit(saved)
			draft.Config.TestURL = "http://" + probeHost + tc.path
			draft.Password = []byte(testPassword)
			result, err := service.test(t.Context(), draft, localProbeTransport(t, nil))
			requireProbe(t, result, err, RouteManual, tc.status, tc.kind)
		})
	}
	if calls.Load() != 6 || secrets.gets != 0 {
		t.Fatal("temporary-secret probes did not use one HEAD each without credential reads")
	}

	retained := edit(saved)
	retained.Config.CredentialRef = "untrusted-draft-reference"
	result, err := service.test(t.Context(), retained, localProbeTransport(t, nil))
	requireProbe(t, result, err, RouteManual, http.StatusNoContent, "")
	retained.Config.Username = "changed-user"
	_, err = service.Test(t.Context(), retained)
	requireProxyError(t, err, KindConfig, "password")
	if secrets.gets != 1 || secrets.sets != 1 || secrets.deletes != 0 ||
		!bytes.Equal(diskBefore, readProxyBytes(t, path)) || service.Current().Revision != saved.Revision {
		t.Fatal("probe changed credential storage, saved file, or published revision")
	}
}

func testHTTPProbeConnect(t *testing.T) {
	t.Run("CONNECT 407", func(t *testing.T) {
		proxy := probeConnectProxy(t, nil, http.StatusProxyAuthRequired)
		service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
		draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), "https://"+probeHost))
		result, err := service.test(t.Context(), draft, localProbeTransport(t, nil))
		requireProbe(t, result, err, RouteManual, http.StatusProxyAuthRequired, KindAuth)
	})
	t.Run("verified TLS target sent 407", func(t *testing.T) {
		target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodHead || r.Header.Get("Authorization") != "" ||
				r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
				t.Error("TLS target did not get a credential-free HEAD")
			}
			w.WriteHeader(http.StatusProxyAuthRequired)
		}))
		t.Cleanup(target.Close)
		proxy := probeConnectProxy(t, target, http.StatusOK)
		service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
		draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), "https://"+probeHost))
		transport := target.Client().Transport.(*http.Transport)
		result, err := service.test(t.Context(), draft, localProbeTransport(t, transport))
		requireProbe(t, result, err, RouteManual, http.StatusProxyAuthRequired, KindHTTPStatus)
	})
}

func testHTTPProbeBypass(t *testing.T) {
	target := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("bypass request was not a credential-free HEAD")
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	})
	var proxyHits atomic.Int32
	proxy := localhostProbeServer(t, func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	path := filepath.Join(t.TempDir(), "settings.json")
	secrets := newMemorySecrets()
	service := newProxy(t, path, secrets)
	draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), target.URL))
	saved := saveProxy(t, service, draft)
	draft = edit(saved)
	result, err := service.Test(t.Context(), draft)
	requireProbe(t, result, err, RouteBypass, http.StatusProxyAuthRequired, KindHTTPStatus)

	draft.Config.Mode = settings.ProxyModeDirect
	result, err = service.Test(t.Context(), draft)
	requireProbe(t, result, err, RouteDirect, http.StatusProxyAuthRequired, KindHTTPStatus)

	draft = edit(saved)
	draft.Config.NoProxy = []string{"example.com"}
	draft.Config.TestURL = "http://" + probeHost
	base := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != probeHost+":80" {
				t.Error("a bypass request attempted to dial the proxy")
				return nil, errors.New("unexpected dial")
			}
			return (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		},
	}
	result, err = service.test(t.Context(), draft, base)
	requireProbe(t, result, err, RouteBypass, http.StatusProxyAuthRequired, KindHTTPStatus)
	if proxyHits.Load() != 0 || secrets.gets != 0 || secrets.sets != 1 || secrets.deletes != 0 {
		t.Fatal("direct or bypass route used the proxy or credential store")
	}
}

func TestProxyDraftSOCKS5(t *testing.T) {
	for _, scenario := range []struct {
		name, kind string
		status     int
	}{
		{"success", "", http.StatusOK},
		{"auth rejected", KindAuth, 0},
		{"no auth method", KindAuth, 0},
		{"unknown version", KindNetwork, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			target := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead || r.Host != probeHost || r.Header.Get("Proxy-Authorization") != "" {
					t.Error("SOCKS5 target did not receive the expected HEAD")
				}
				w.WriteHeader(http.StatusOK)
			})
			proxyAddress := listenProbeSOCKS(t, target, scenario.name)
			service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
			draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeSOCKS5, proxyAddress, "http://"+probeHost))
			result, err := service.test(t.Context(), draft, localProbeTransport(t, nil))
			requireProbe(t, result, err, RouteManual, scenario.status, scenario.kind)
		})
	}
}

func requireProbe(t *testing.T, result ProbeResult, err error, route Route, status int, kind string) {
	t.Helper()
	// A fast probe can start and finish within the same monotonic clock tick.
	if result.Route != route || result.StatusCode != status || result.Elapsed < 0 {
		t.Fatalf("probe result %+v, want route %q, HTTP status %d and non-negative elapsed time", result, route, status)
	}
	if kind == "" {
		if err != nil {
			t.Fatalf("unexpected probe error: %v", err)
		}
		return
	}
	requireProxyError(t, err, kind, "")
	diagnostic, _ := errors.AsType[*Error](err)
	if diagnostic.StatusCode != status {
		t.Fatalf("probe diagnostic status %d, want %d", diagnostic.StatusCode, status)
	}
	for _, value := range []string{
		testPassword, url.UserPassword(probeUser, testPassword).String(),
		probeAuth + base64.StdEncoding.EncodeToString([]byte(probeUser+":"+testPassword)),
	} {
		if strings.Contains(err.Error(), value) || errors.Unwrap(err) != nil &&
			strings.Contains(errors.Unwrap(err).Error(), value) {
			t.Fatal("probe error exposed proxy credentials")
		}
	}
}
