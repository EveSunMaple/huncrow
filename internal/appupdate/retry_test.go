package appupdate

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestUpdateSourceProxySnapshot(t *testing.T) {
	const target = "https://update.example.com"
	var firstHits, secondHits atomic.Int32
	transport := proxyTestTransport(t, &firstHits, &secondHits)
	secrets := &updateSecrets{values: make(map[string][]byte)}
	service := proxyService(t, netproxy.Options{Secrets: secrets})
	first := saveUpdateProxy(t, service, 8001, "first", "first-test-password")
	old := newSource(target+"/manifest", first, transport)
	old.retries = [2]time.Duration{}
	if secrets.gets.Load() != 0 {
		t.Fatal("constructing the update source read the proxy credential")
	}
	manifest := func() (io.ReadCloser, error) { return old.Manifest(t.Context(), false) }
	readUpdate(t, "/manifest", manifest)
	if firstHits.Load() != 2 || secrets.gets.Load() != 1 {
		t.Fatal("temporary CONNECT failure did not retry within one credential lookup")
	}
	readUpdate(t, "/manifest", manifest)
	if firstHits.Load() != 3 || secrets.gets.Load() != 2 {
		t.Fatal("the independent manifest request did not resolve credentials again")
	}
	second := saveUpdateProxy(t, service, 8002, "second", "second-test-password")
	current := newSource(target+"/manifest", second, transport)
	if body, err := old.Open(t.Context(), target+"/archive"); body != nil || !errors.Is(err, netproxy.ErrSecretNotFound) {
		t.Fatal("the old source did not report its removed credential")
	}
	readUpdate(t, "/archive", func() (io.ReadCloser, error) { return current.Open(t.Context(), target+"/archive") })
	if firstHits.Load() != 3 || secondHits.Load() != 1 || secrets.gets.Load() != 4 {
		t.Fatalf("proxy switch routes: old=%d new=%d credential lookups=%d", firstHits.Load(), secondHits.Load(), secrets.gets.Load())
	}
}

func TestUpdateSourceRetriesTransportErrors(t *testing.T) {
	var attempts atomic.Int32
	failure := errors.New("test transport failure with private details")
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		attempts.Add(1)
		return nil, failure
	}}
	proxy := proxyService(t, netproxy.Options{}).Current()
	source := newSource("https://127.0.0.1/manifest", proxy, transport)
	source.retries = [2]time.Duration{}
	body, err := source.Manifest(t.Context(), false)
	if body != nil || !errors.Is(err, ErrNetwork) || !errors.Is(err, failure) || attempts.Load() != 3 {
		t.Fatalf("ordinary transport failure: attempts=%d error=%v", attempts.Load(), err)
	}
	if strings.Contains(err.Error(), "private details") {
		t.Fatal("update transport error disclosed its cause")
	}
}

func TestUpdateSourceSOCKSAuthenticationFailure(t *testing.T) {
	var attempts atomic.Int32
	transport := &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
		if address != "127.0.0.1:8001" {
			return nil, errors.New("unexpected destination outside the SOCKS fixture")
		}
		attempts.Add(1)
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			var greeting [3]byte
			if _, err := io.ReadFull(server, greeting[:]); err != nil {
				t.Error(err)
				return
			}
			if greeting != [3]byte{5, 1, 0} {
				t.Error("unexpected SOCKS5 greeting")
				return
			}
			if _, err := server.Write([]byte{5, 255}); err != nil {
				t.Error(err)
			}
		}()
		return client, nil
	}}
	service := proxyService(t, netproxy.Options{})
	previous := service.Current()
	config := previous.Config
	config.Mode, config.Host, config.Port = settings.ProxyModeSOCKS5, "127.0.0.1", 8001
	proxy, err := service.Save(t.Context(), netproxy.Draft{Config: config, BaseRevision: previous.Revision})
	if err != nil {
		t.Fatal(err)
	}
	source := newSource("https://update.example.com/manifest", proxy, transport)
	source.retries = [2]time.Duration{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	body, err := source.Manifest(ctx, false)
	diagnostic, ok := errors.AsType[*netproxy.Error](err)
	if body != nil || !ok || diagnostic.Kind != netproxy.KindAuth || attempts.Load() != 1 {
		t.Fatalf("SOCKS authentication: attempts=%d error=%v", attempts.Load(), err)
	}
}

func proxyTestTransport(t *testing.T, firstHits, secondHits *atomic.Int32) *http.Transport {
	t.Helper()
	serverTLS, clientTLS := updateTestTLS(t)
	return &http.Transport{
		TLSClientConfig: clientTLS,
		DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			switch address {
			case "127.0.0.1:8001":
				return proxyTestPipe(t, serverTLS, "first:first-test-password", firstHits.Add(1) == 1), nil
			case "127.0.0.1:8002":
				secondHits.Add(1)
				return proxyTestPipe(t, serverTLS, "second:second-test-password", false), nil
			default:
				return nil, errors.New("unexpected destination outside the update proxy fixture")
			}
		},
	}
}

func proxyTestPipe(t *testing.T, config *tls.Config, auth string, temporaryFailure bool) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close() })
	go func() {
		defer server.Close()
		if err := serveTestProxy(server, config, auth, temporaryFailure); err != nil {
			t.Error(err)
		}
	}()
	return client
}

func serveTestProxy(conn net.Conn, config *tls.Config, auth string, temporaryFailure bool) error {
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	connect, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return err
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
	if connect.Method != http.MethodConnect || connect.Host != "update.example.com:443" || connect.Header.Get("Proxy-Authorization") != wantAuth {
		return errors.New("unexpected update proxy route or authentication")
	}
	if temporaryFailure {
		_, err := io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return err
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return err
	}
	secured := tls.Server(conn, config)
	request, err := http.ReadRequest(bufio.NewReader(secured))
	if err != nil {
		return err
	}
	if request.Header.Get("Proxy-Authorization") != "" || request.Header.Get("Authorization") != "" {
		return errors.New("proxy credentials reached the update origin")
	}
	path := request.URL.Path
	_, err = fmt.Fprintf(secured, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(path), path)
	return err
}

func updateTestTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	certificate := x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		DNSNames: []string{"update.example.com"}, BasicConstraintsValid: true, IsCA: true,
		KeyUsage:    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &certificate, &certificate, public, private)
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}},
		&tls.Config{RootCAs: pool}
}
