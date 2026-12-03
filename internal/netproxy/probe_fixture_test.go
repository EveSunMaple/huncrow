package netproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

const (
	probeHost = "probe.example.com" // A fake target covered by httptest's TLS certificate.
	probeUser = "probe-user"
	probeAuth = "Basic "
)

func probeDraft(t *testing.T, s *Service, mode, address, target string) Draft {
	t.Helper()
	draft := edit(s.Current())
	draft.Config.Mode = mode
	draft.Config.TestURL = target
	if address != "" {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}
		draft.Config.Host = host
		draft.Config.Port, err = strconv.Atoi(port)
		if err != nil {
			t.Fatal(err)
		}
	}
	return draft
}

func authenticateProbe(draft Draft) Draft {
	draft.Config.Auth = true
	draft.Config.Username = probeUser
	draft.Password = []byte(testPassword)
	return draft
}

func localhostProbeServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func localProbeTransport(t *testing.T, base *http.Transport) *http.Transport {
	t.Helper()
	transport := &http.Transport{}
	if base != nil {
		transport = base.Clone()
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Error("probe attempted a non-loopback dial")
			return nil, fmt.Errorf("only numeric loopback hosts are allowed during the probe test")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return transport
}

func probeHTTPProxy(t *testing.T, target *httptest.Server, check func(*http.Request) int) *httptest.Server {
	t.Helper()
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	return localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Scheme != "http" || r.URL.Hostname() != probeHost || r.Method != http.MethodHead {
			t.Error("proxy did not receive a HEAD for the fake host")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if check != nil {
			if status := check(r); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		out := r.Clone(r.Context())
		out.URL = &url.URL{Scheme: "http", Host: target.Listener.Addr().String(), Path: r.URL.Path}
		out.RequestURI = ""
		out.Header.Del("Proxy-Authorization")
		response, err := transport.RoundTrip(out)
		if err != nil {
			t.Errorf("local origin request failed: %v", err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		for name, values := range response.Header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.WriteHeader(response.StatusCode)
	})
}

func hasProbeBasicAuth(r *http.Request) bool {
	value := base64.StdEncoding.EncodeToString([]byte(probeUser + ":" + testPassword))
	return r.Header.Get("Proxy-Authorization") == probeAuth+value
}

func probeConnectProxy(t *testing.T, target *httptest.Server, status int) *httptest.Server {
	t.Helper()
	return localhostProbeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != probeHost+":443" || !hasProbeBasicAuth(r) {
			t.Error("proxy did not receive CONNECT with the expected destination and authentication")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if status != http.StatusOK {
			w.Header().Set("Proxy-Authenticate", "Basic realm=probe")
			w.WriteHeader(status)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		upstream, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		relayProbeTraffic(conn, upstream)
	})
}

func relayProbeTraffic(client, upstream net.Conn) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(upstream, client)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	<-done
}

func listenProbeSOCKS(t *testing.T, target *httptest.Server, reply string) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if err := serveProbeSOCKS(conn, target, reply); err != nil {
			t.Error(err)
		}
	}()
	return listener.Addr().String()
}

func serveProbeSOCKS(conn net.Conn, target *httptest.Server, reply string) error {
	reader := bufio.NewReader(conn)
	var greeting [2]byte
	if _, err := io.ReadFull(reader, greeting[:]); err != nil {
		return err
	}
	methods := make([]byte, greeting[1])
	if _, err := io.ReadFull(reader, methods); err != nil {
		return err
	}
	if greeting[0] != 5 || !bytes.Contains(methods, []byte{2}) {
		return fmt.Errorf("expected SOCKS5 with username/password authentication")
	}
	switch reply {
	case "no auth method":
		_, err := conn.Write([]byte{5, 255})
		return err
	case "unknown version":
		_, err := conn.Write([]byte{4, 2})
		return err
	}
	if err := receiveProbeSOCKSAuth(reader, conn, reply == "auth rejected"); err != nil || reply == "auth rejected" {
		return err
	}
	if err := receiveProbeSOCKSTarget(reader); err != nil {
		return err
	}
	upstream, err := net.Dial("tcp", target.Listener.Addr().String())
	if err != nil {
		return err
	}
	defer upstream.Close()
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
		return err
	}
	relayProbeTraffic(conn, upstream)
	return nil
}

func receiveProbeSOCKSAuth(reader *bufio.Reader, conn net.Conn, reject bool) error {
	if _, err := conn.Write([]byte{5, 2}); err != nil {
		return err
	}
	version, err := reader.ReadByte()
	if err != nil {
		return err
	}
	username, err := readProbeSOCKSString(reader)
	if err != nil {
		return err
	}
	password, err := readProbeSOCKSString(reader)
	if err != nil {
		return err
	}
	if version != 1 || username != probeUser || password != testPassword {
		return fmt.Errorf("unexpected SOCKS5 username/password packet")
	}
	status := byte(0)
	if reject {
		status = 1
	}
	_, err = conn.Write([]byte{1, status})
	return err
}

func receiveProbeSOCKSTarget(reader *bufio.Reader) error {
	var command [4]byte
	if _, err := io.ReadFull(reader, command[:]); err != nil {
		return err
	}
	if command != [4]byte{5, 1, 0, 3} {
		return fmt.Errorf("expected SOCKS5 CONNECT with domain address type")
	}
	host, err := readProbeSOCKSString(reader)
	if err != nil {
		return err
	}
	var port uint16
	if err := binary.Read(reader, binary.BigEndian, &port); err != nil {
		return err
	}
	if host != probeHost || port != 80 {
		return fmt.Errorf("unexpected SOCKS5 target")
	}
	return nil
}

func readProbeSOCKSString(reader *bufio.Reader) (string, error) {
	size, err := reader.ReadByte()
	if err != nil {
		return "", err
	}
	data := make([]byte, size)
	_, err = io.ReadFull(reader, data)
	return string(data), err
}
