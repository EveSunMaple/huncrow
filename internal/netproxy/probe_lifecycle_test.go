package netproxy

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxyProbeErrorsAndCancellation(t *testing.T) {
	t.Run("typed DNS failure without external resolution", func(t *testing.T) {
		service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
		draft := probeDraft(t, service, settings.ProxyModeDirect, "", "http://"+probeHost)
		base := &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return nil, &net.DNSError{Err: "no such host", Name: addr}
			},
		}
		result, err := service.test(t.Context(), draft, base)
		requireProbe(t, result, err, RouteDirect, 0, KindDNS)
		if _, exposed := errors.AsType[*net.DNSError](err); exposed {
			t.Fatal("probe error exposed raw DNS diagnostic")
		}
	})
	t.Run("TCP failure never retries direct", testProbeRefusedProxy)
	t.Run("untrusted local certificate fails verification", func(t *testing.T) {
		target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("HEAD reached untrusted TLS server")
		}))
		target.Config.ErrorLog = log.New(io.Discard, "", 0)
		target.StartTLS()
		t.Cleanup(target.Close)
		service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
		draft := probeDraft(t, service, settings.ProxyModeDirect, "", target.URL)
		result, err := service.Test(t.Context(), draft)
		requireProbe(t, result, err, RouteDirect, 0, KindTLS)
	})
	t.Run("invalid URL, canceled context and stale revision send nothing", testInvalidOrStaleProbe)
	t.Run("missing and unavailable credentials", testProbeCredentialErrors)
	t.Run("canceled credential read cannot dial after replacement", testProbeLateCredential)
	t.Run("canceled PAC result cannot dial", testProbeLateSystemProxy)
	t.Run("ten second total budget", testProbeTimeout)
}

func testProbeRefusedProxy(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	base := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			attempts.Add(1)
			if addr != address {
				t.Error("proxy failure retried a direct connection")
				return nil, errors.New("unexpected dial")
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
	draft := probeDraft(t, service, settings.ProxyModeHTTP, address, "http://"+probeHost)
	result, err := service.test(t.Context(), draft, base)
	requireProbe(t, result, err, RouteManual, 0, KindTCP)
	if attempts.Load() != 1 {
		t.Fatalf("proxy dial attempts = %d, want 1", attempts.Load())
	}
}

func testInvalidOrStaleProbe(t *testing.T) {
	var attempts atomic.Int32
	target := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
	})
	service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
	draft := probeDraft(t, service, settings.ProxyModeDirect, "", target.URL)
	for _, invalid := range []string{
		"//" + probeHost, "ftp://" + probeHost, "http://user:password@" + probeHost,
		target.URL + "?", target.URL + "#", target.URL + "\n", "http://" + probeHost + ":65536",
	} {
		bad := draft
		bad.Config.TestURL = invalid
		_, err := service.Test(t.Context(), bad)
		requireProxyError(t, err, KindConfig, "testURL")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := service.Test(ctx, draft)
	requireProbe(t, result, err, "", 0, KindCanceled)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("canceled probe lost context.Canceled")
	}
	saveProxy(t, service, draft)
	_, err = service.Test(t.Context(), draft)
	requireProxyError(t, err, KindConflict, "")
	if attempts.Load() != 0 {
		t.Fatal("invalid, canceled, or outdated draft contacted the target")
	}
}

func testProbeCredentialErrors(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
	})
	secrets := newMemorySecrets()
	service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), secrets)
	draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), "http://"+probeHost))
	saved := saveProxy(t, service, draft)
	for _, scenario := range []struct {
		kind  string
		cause error
	}{
		{KindCredentialMissing, ErrSecretNotFound},
		{KindCredentialUnavailable, errors.ErrUnsupported},
	} {
		t.Run(scenario.kind, func(t *testing.T) {
			secrets.getError = errors.Join(scenario.cause, errors.New(testPassword))
			result, err := service.test(t.Context(), edit(saved), localProbeTransport(t, nil))
			requireProbe(t, result, err, RouteManual, 0, scenario.kind)
			if !errors.Is(err, scenario.cause) {
				t.Fatal("probe credential error lost typed cause")
			}
		})
	}
	if proxyHits.Load() != 0 || secrets.gets != 2 || secrets.sets != 1 || secrets.deletes != 0 {
		t.Fatal("a failed credential read led to traffic or writes")
	}
}

type delayedProbeSecrets struct {
	*memorySecrets
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}
}

func (s *delayedProbeSecrets) Get(key string) ([]byte, error) {
	close(s.started)
	<-s.release
	defer close(s.finished)
	return s.memorySecrets.Get(key)
}

func testProbeLateCredential(t *testing.T) {
	var hits atomic.Int32
	proxy := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodHead || !hasProbeBasicAuth(r) {
			t.Error("replacement did not use a HEAD with its temporary credential")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	secrets := &delayedProbeSecrets{
		memorySecrets: newMemorySecrets(),
		started:       make(chan struct{}),
		release:       make(chan struct{}),
		finished:      make(chan struct{}),
	}
	unblock := sync.OnceFunc(func() { close(secrets.release) })
	t.Cleanup(unblock)
	path := filepath.Join(t.TempDir(), "settings.json")
	service := newProxy(t, path, secrets)
	draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), "http://"+probeHost))
	saved := saveProxy(t, service, draft)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending := make(chan error, 1)
	go func() {
		_, err := service.test(ctx, edit(saved), localProbeTransport(t, nil))
		pending <- err
	}()
	awaitProbeSignal(t, secrets.started)
	cancel()
	if err := awaitProbeSignal(t, pending); !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked credential lookup did not return context cancellation: %v", err)
	}

	draft = authenticateProbe(edit(saved))
	draft.Config.TestURL += "/new-draft"
	result, err := service.test(t.Context(), draft, localProbeTransport(t, nil))
	requireProbe(t, result, err, RouteManual, http.StatusNoContent, "")
	unblock()
	awaitProbeSignal(t, secrets.finished)
	if hits.Load() != 1 || service.Current().Revision != saved.Revision || secrets.sets != 1 || secrets.deletes != 0 {
		t.Fatal("late credential access affected the replacement probe or persisted state")
	}
}

func testProbeLateSystemProxy(t *testing.T) {
	for _, key := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY", "no_proxy", "NO_PROXY"} {
		t.Setenv(key, "")
	}
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var hits atomic.Int32
	proxy := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	})
	service, err := New(Options{
		Path:        filepath.Join(t.TempDir(), "settings.json"),
		Environment: func(context.Context) ([]string, error) { return nil, nil },
		SystemProxy: func(r *http.Request) (*url.URL, error) {
			if r.URL.Hostname() != probeHost {
				t.Error("resolver received the wrong target")
			}
			close(started)
			<-release
			defer close(finished)
			return url.Parse(proxy.URL)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := probeDraft(t, service, settings.ProxyModeSystem, "", "http://"+probeHost)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending := make(chan error, 1)
	go func() {
		_, err := service.test(ctx, draft, localProbeTransport(t, nil))
		pending <- err
	}()
	awaitProbeSignal(t, started)
	cancel()
	if err := awaitProbeSignal(t, pending); !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked resolver did not return context cancellation: %v", err)
	}
	unblock()
	awaitProbeSignal(t, finished)
	if hits.Load() != 0 {
		t.Fatal("late PAC result dialed a proxy")
	}
}

func testProbeTimeout(t *testing.T) {
	var attempts atomic.Int32
	target := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		<-r.Context().Done()
	})
	service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
	draft := probeDraft(t, service, settings.ProxyModeDirect, "", target.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	result, err := service.Test(ctx, draft)
	requireProbe(t, result, err, RouteDirect, 0, KindTimeout)
	if !errors.Is(err, context.DeadlineExceeded) || result.Elapsed < 10*time.Second ||
		result.Elapsed >= 15*time.Second || attempts.Load() != 1 {
		t.Fatalf("probe did not honor one-request ten-second budget: result=%+v error=%v", result, err)
	}
}

func awaitProbeSignal[T any](t *testing.T, signal <-chan T) T {
	t.Helper()
	select {
	case value := <-signal:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for probe")
		var zero T
		return zero
	}
}
