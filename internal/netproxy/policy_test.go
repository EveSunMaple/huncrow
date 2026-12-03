package netproxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxyPolicyMatrix(t *testing.T) {
	var originHits atomic.Int32
	origin := localhostProbeServer(t, func(w http.ResponseWriter, _ *http.Request) {
		originHits.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	proxy := probeHTTPProxy(t, origin, func(_ *http.Request) int { return http.StatusAccepted })
	var environmentReads atomic.Int32
	options := Options{
		Secrets: newMemorySecrets(),
		Environment: func(context.Context) ([]string, error) {
			environmentReads.Add(1)
			return []string{"http_proxy=" + proxy.URL}, nil
		},
		SystemProxy: func(*http.Request) (*url.URL, error) {
			t.Error("explicit environment unexpectedly reached the system resolver")
			return nil, nil
		},
	}
	service := newPolicyService(t, options)
	transport := localPolicyTransport(origin.Listener.Addr().String())
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13}
	transport.ForceAttemptHTTP2 = true
	transport.MaxIdleConnsPerHost = 3
	transport.Proxy = func(*http.Request) (*url.URL, error) {
		return nil, errors.New("baseline proxy must be replaced")
	}
	base := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	target := "http://" + probeHost + "/matrix"
	for _, mode := range []string{settings.ProxyModeDirect, settings.ProxyModeHTTP, settings.ProxyModeSOCKS5, settings.ProxyModeSystem} {
		t.Run(mode, func(t *testing.T) {
			draft := probeDraft(t, service, mode, proxy.Listener.Addr().String(), target)
			if mode == settings.ProxyModeSOCKS5 {
				address := listenProbeSOCKS(t, origin, "")
				draft = authenticateProbe(probeDraft(t, service, mode, address, target))
			}
			snapshot := saveProxy(t, service, draft)
			snapshot.Config.Mode = "changed display copy"
			ctx, cancel := context.WithCancel(t.Context())
			client, err := snapshot.Client(ctx, base)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.CloseIdleConnections)
			clone := policyClientTransport(client)
			if clone == transport || client.Timeout != base.Timeout || clone.TLSClientConfig == transport.TLSClientConfig ||
				clone.TLSClientConfig.MinVersion != tls.VersionTLS13 || !clone.ForceAttemptHTTP2 || clone.MaxIdleConnsPerHost != 3 {
				t.Fatal("client did not preserve caller policy in an independent transport")
			}
			want := http.StatusCreated
			if mode == settings.ProxyModeHTTP || mode == settings.ProxyModeSystem {
				want = http.StatusAccepted
			}
			if status, err := localPolicyHEAD(t, client, target); err != nil || status != want {
				t.Fatalf("HEAD status=%d err=%v, want %d", status, err, want)
			}
		})
	}
	if originHits.Load() != 2 || environmentReads.Load() != 1 {
		t.Fatalf("unexpected origin hits=%d environment reads=%d", originHits.Load(), environmentReads.Load())
	}
	t.Run("manual proxy failure does not try the origin", func(t *testing.T) {
		snapshot := saveProxy(t, service, probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), target))
		proxy.Close()
		client, err := snapshot.Client(t.Context(), base)
		if err != nil {
			t.Fatal(err)
		}
		defer client.CloseIdleConnections()
		if _, err := localPolicyHEAD(t, client, target); err == nil || originHits.Load() != 2 {
			t.Fatalf("unavailable proxy unexpectedly fell through to the origin, err=%v", err)
		}
	})
	t.Run("caller policy and CONNECT errors", testPolicyClientCloning)
}

func testPolicyClientCloning(t *testing.T) {
	const reason = "proxy-supplied sensitive status text"
	proxy := localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Error("expected a proxy CONNECT")
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 407 "+reason+"\r\nContent-Length: 0\r\n\r\n"); err != nil {
			t.Error(err)
		}
	})
	service := newPolicyService(t, Options{})
	target := "https://" + probeHost
	snapshot := saveProxy(t, service, probeDraft(t, service, settings.ProxyModeHTTP, proxy.Listener.Addr().String(), target))
	transport := localPolicyTransport("")
	var connectCalls atomic.Int32
	transport.OnProxyConnectResponse = func(context.Context, *url.URL, *http.Request, *http.Response) error {
		connectCalls.Add(1)
		return nil
	}
	client, err := snapshot.Client(t.Context(), &http.Client{Transport: transport, CheckRedirect: rejectPolicyRedirect})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if !errors.Is(client.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
		t.Fatal("client lost the caller's redirect policy")
	}
	_, err = localPolicyHEAD(t, client, target)
	requireProxyError(t, err, KindAuth, "")
	if connectCalls.Load() != 1 || strings.Contains(err.Error(), reason) {
		t.Fatalf("CONNECT hook calls=%d or proxy error exposed its status text", connectCalls.Load())
	}
	_, err = snapshot.Client(t.Context(), &http.Client{Transport: policyTestRoundTripper{}})
	requireProxyError(t, err, KindConfig, "transport")
}

func rejectPolicyRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type policyTestRoundTripper struct{}

func (policyTestRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected custom round trip")
}

func TestProxyNoProxy(t *testing.T) {
	secrets := newMemorySecrets()
	service := newPolicyService(t, Options{Secrets: secrets})
	draft := authenticateProbe(probeDraft(t, service, settings.ProxyModeHTTP, "127.0.0.1:8080", "https://"+probeHost))
	draft.Config.NoProxy = []string{".corp.test, *.dev.test", "10.0.0.0/8", "192.0.2.12", "2001:db8::/32", "printer"}
	snapshot := saveProxy(t, service, draft)
	client, err := snapshot.Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	for _, host := range []string{"LOCALHOST", "sub.localhost.", "127.4.5.6", "[::1]", "[::ffff:127.4.5.6]",
		"corp.test", "SUB.dev.test:8000", "SUB.CORP.TEST.:8001", "10.2.3.4", "192.0.2.12", "[2001:db8::12]", "printer"} {
		t.Run("bypass "+host, func(t *testing.T) {
			checkPolicyProxy(t, client, "http://"+host, "")
		})
	}
	if secrets.gets != 0 {
		t.Fatal("a bypassed target caused a credential lookup")
	}
	for _, host := range []string{"notcorp.test", "corp.test.other.test", "10.2.3.4.test", "10.2.3.4.", "[2001:db9::1]"} {
		t.Run("proxy "+host, func(t *testing.T) {
			checkPolicyProxy(t, client, "https://"+host, "127.0.0.1:8080")
		})
	}
	if secrets.gets != 1 {
		t.Fatal("the operation failed to reuse its stored credential")
	}
	t.Run("global bypass", func(t *testing.T) {
		draft := edit(snapshot)
		draft.Config.NoProxy = []string{"*"}
		client, err := saveProxy(t, service, draft).Client(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer client.CloseIdleConnections()
		checkPolicyProxy(t, client, "http://"+probeHost, "")
		if secrets.gets != 1 {
			t.Fatal("global bypass caused a credential lookup")
		}
	})
}

func newPolicyService(t *testing.T, opts Options) *Service {
	t.Helper()
	opts.Path = filepath.Join(t.TempDir(), "settings.json")
	service, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func localPolicyTransport(origin string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == probeHost+":80" && origin != "" {
			address = origin
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil || host != "127.0.0.1" {
			return nil, errors.New("unexpected non-local test address")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
}

func localPolicyHEAD(t *testing.T, client *http.Client, target string) (int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}

func checkPolicyProxy(t *testing.T, client *http.Client, target, wantHost string) {
	t.Helper()
	proxy, err := checkPolicyEndpoint(t, client, target)
	if err != nil {
		t.Fatal(err)
	}
	if wantHost == "" {
		if proxy != nil {
			t.Fatal("proxy selected for a direct or bypass route")
		}
	} else if proxy == nil || proxy.Host != wantHost {
		t.Fatalf("expected proxy host %q", wantHost)
	}
}

func checkPolicyEndpoint(t *testing.T, client *http.Client, target string) (*url.URL, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return policyClientTransport(client).Proxy(req)
}

func policyClientTransport(client *http.Client) *http.Transport {
	if routed, ok := client.Transport.(*systemTransport); ok {
		return routed.template
	}
	return client.Transport.(*http.Transport)
}
