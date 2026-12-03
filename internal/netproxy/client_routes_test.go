package netproxy

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"
)

func TestProxyHTTP2RouteChange(t *testing.T) {
	for _, names := range proxyEnvKeys {
		for _, name := range names {
			t.Setenv(name, "")
		}
	}
	const proxyAddress = "test-proxy.invalid:8080"
	var resolves, directDials, connects atomic.Int32
	var useProxy atomic.Bool
	service := newPolicyService(t, Options{SystemProxy: func(*http.Request) (*url.URL, error) {
		resolves.Add(1)
		if useProxy.Load() {
			return &url.URL{Scheme: "http", Host: proxyAddress}, nil
		}
		return nil, nil
	}})
	serverTLS, clientTLS := policyTestTLS(t)
	serveOrigin := func(conn net.Conn) {
		secured := tls.Server(conn, serverTLS)
		if err := secured.Handshake(); err != nil {
			t.Error(err)
			return
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		(&http2.Server{}).ServeConn(secured, &http2.ServeConnOpts{Handler: handler})
	}
	base := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: clientTLS}
	base.DialContext = func(_ context.Context, _, address string) (net.Conn, error) {
		switch address {
		case probeHost + ":443":
			directDials.Add(1)
			return policyPipe(t, serveOrigin), nil
		case proxyAddress:
			return policyPipe(t, func(conn net.Conn) {
				request, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil || request.Method != http.MethodConnect || request.Host != probeHost+":443" {
					t.Errorf("invalid CONNECT request, error=%v", err)
					return
				}
				connects.Add(1)
				if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
					t.Error(err)
					return
				}
				relayProbeTraffic(conn, policyPipe(t, serveOrigin))
			}), nil
		default:
			return nil, fmt.Errorf("unexpected test address %q", address)
		}
	}
	client, err := service.Current().Client(t.Context(), &http.Client{Transport: base, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	request := func() string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, "https://"+probeHost, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.Proto
	}
	first := request()
	useProxy.Store(true)
	second := request()
	t.Logf("protocols=%s/%s resolver calls=%d CONNECT hits=%d", first, second, resolves.Load(), connects.Load())
	if first != "HTTP/2.0" || second != "HTTP/2.0" || resolves.Load() != 2 || connects.Load() != 1 {
		t.Fatal("want HTTP/2.0 twice, 2 resolver calls and 1 CONNECT")
	}
	request()
	useProxy.Store(false)
	request()
	if resolves.Load() != 4 || directDials.Load() != 1 || connects.Load() != 1 {
		t.Fatalf("same-route reuse failed: resolver calls=%d direct dials=%d CONNECT hits=%d", resolves.Load(), directDials.Load(), connects.Load())
	}
	client.CloseIdleConnections()
	request()
	useProxy.Store(true)
	request()
	if resolves.Load() != 6 || directDials.Load() != 2 || connects.Load() != 2 {
		t.Fatalf("idle pools not closed: resolver calls=%d direct dials=%d CONNECT hits=%d", resolves.Load(), directDials.Load(), connects.Load())
	}
}

func policyPipe(t *testing.T, serve func(net.Conn)) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = client.Close()
		<-done
	})
	go func() {
		defer close(done)
		defer server.Close()
		serve(server)
	}()
	return client
}

func policyTestTLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{probeHost}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	server := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private, Leaf: cert}}, NextProtos: []string{"h2"}}
	return server, &tls.Config{RootCAs: roots}
}
