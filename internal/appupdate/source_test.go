package appupdate

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const githubConfig = `{"updates":{"github":"owner/repo"}}`

func TestUpdateSourceManifestLocation(t *testing.T) {
	var snapshot netproxy.Snapshot
	for _, target := range []string{"darwin-amd64", "darwin-arm64", "darwin-universal", "windows-amd64", "windows-arm64", "linux-amd64", "linux-arm64"} {
		t.Run(target, func(t *testing.T) {
			source, err := NewSource([]byte(githubConfig), target, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			want := "https://github.com/owner/repo/releases/latest/download/update-" + target + ".json"
			if source.manifestURL != want {
				t.Fatalf("manifest URL = %q, want %q", source.manifestURL, want)
			}
		})
	}
	for _, directory := range []string{"https://example.com/files%2Fstable/", "https://example.com/files%2Fstable"} {
		config := fmt.Appendf(nil, `{"updates":{"url":%q,"tagPrefix":"v"}}`, directory)
		source, err := NewSource(config, "linux-arm64", snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if source.manifestURL != "https://example.com/files%2Fstable/update-linux-arm64.json" {
			t.Fatalf("custom manifest URL = %q", source.manifestURL)
		}
		if body, err := source.Manifest(t.Context(), true); body != nil || err == nil || !strings.Contains(err.Error(), "prerelease") {
			t.Fatal("expected an explicit unsupported prerelease error")
		}
	}
	for _, config := range []string{
		`{`, `{}`, `{"updates":{"github":"owner/repo","url":"https://example.com"}}`,
		`{"updates":{"github":"owner/repo","tagPrefix":"desktop-v"}}`, `{"updates":{"github":"owner/.."}}`,
		`{"updates":{"url":"http://localhost"}}`, `{"updates":{"url":"https://user:test-secret@example.com"}}`,
		`{"updates":{"url":"https://example.com?"}}`, `{"updates":{"url":"https://example.com#"}}`,
	} {
		if source, err := NewSource([]byte(config), "darwin-arm64", snapshot); source != nil || err == nil || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected a safe configuration error")
		}
	}
	if _, err := NewSource([]byte(githubConfig), "../darwin-arm64", snapshot); err == nil {
		t.Fatal("expected invalid target error")
	}
}

func TestUpdateSourceRedirects(t *testing.T) {
	var destination, loop atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.UserAgent() != "mygo-updater" || r.Header.Get("Authorization") != "" {
			t.Error("update origin did not receive a credential-free GET with the updater user agent")
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/archive?signed=token", http.StatusFound)
		case "/archive":
			destination.Add(1)
			fmt.Fprint(w, r.URL.Query().Get("signed"))
		case "/downgrade":
			http.Redirect(w, r, "http://"+r.Host+"/archive", http.StatusFound)
		case "/credential":
			http.Redirect(w, r, "https://user:test-secret@"+r.Host+"/archive", http.StatusFound)
		case "/loop":
			loop.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			w.WriteHeader(http.StatusPartialContent)
		}
	}))
	t.Cleanup(origin.Close)
	source := localSource(t, origin, "/start", proxyService(t, netproxy.Options{}).Current())
	readUpdate(t, "token", func() (io.ReadCloser, error) { return source.Manifest(t.Context(), false) })
	for _, raw := range []string{"http://" + origin.Listener.Addr().String(), "https://user:test-secret@" + origin.Listener.Addr().String(), origin.URL + "/downgrade", origin.URL + "/credential"} {
		if body, err := source.Open(t.Context(), raw); body != nil || !errors.Is(err, ErrHTTPS) || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected a safe HTTPS policy error")
		}
	}
	if body, err := source.Open(t.Context(), origin.URL+"/loop"); body != nil || !errors.Is(err, ErrRedirects) || loop.Load() != 10 {
		t.Fatalf("redirect limit: requests=%d err=%v", loop.Load(), err)
	}
	if body, err := source.Open(t.Context(), origin.URL+"/partial"); body != nil || err == nil || !strings.Contains(err.Error(), "206") {
		t.Fatalf("non-200 response: %v", err)
	}
	if destination.Load() != 1 {
		t.Fatalf("unsafe redirects reached the archive: requests=%d", destination.Load())
	}
}

func TestUpdateSourceRetryAndCancellation(t *testing.T) {
	var requests atomic.Int32
	first := make(chan struct{})
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cancel" {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			close(first)
			return
		}
		if requests.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, "archive")
	}))
	t.Cleanup(origin.Close)
	source := localSource(t, origin, "/archive", proxyService(t, netproxy.Options{}).Current())
	readUpdate(t, "archive", func() (io.ReadCloser, error) { return source.Open(t.Context(), origin.URL+"/archive") })
	if requests.Load() != 3 || retryDelay(http.StatusTooManyRequests, "300") != 30*time.Second {
		t.Fatal("retry attempts or Retry-After cap changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		body, err := source.Open(ctx, origin.URL+"/cancel")
		if body != nil || !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	}()
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("request did not reach the local server")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt the request or retry delay")
	}
}

func TestUpdateSourceTimeouts(t *testing.T) {
	var requests atomic.Int32
	streamClosed := make(chan string, 2)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/headers" {
			requests.Add(1)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "a")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		<-r.Context().Done()
		streamClosed <- r.URL.Path
	}))
	t.Cleanup(origin.Close)
	baseline := origin.Client().Transport.(*http.Transport).Clone()
	baseline.ResponseHeaderTimeout = 100 * time.Millisecond
	source := newSource(origin.URL+"/headers", proxyService(t, netproxy.Options{}).Current(), baseline)
	source.retries = [2]time.Duration{}
	source.stallTimeout = 150 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if body, err := source.Manifest(ctx, false); body != nil || !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 3 || ctx.Err() != nil {
		t.Fatalf("response header timeout: requests=%d parent=%v err=%v", requests.Load(), ctx.Err(), err)
	}
	body, err := source.Open(ctx, origin.URL+"/stall")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := body.Close(); err != nil {
			t.Error(err)
		}
	}()
	result, err := io.ReadAll(body)
	if string(result) != "a" || !errors.Is(err, ErrStalled) || ctx.Err() != nil {
		t.Fatalf("stalled stream: body=%q parent=%v err=%v", result, ctx.Err(), err)
	}
	select {
	case path := <-streamClosed:
		if path != "/stall" {
			t.Fatalf("unexpected response closed: %s", path)
		}
	case <-ctx.Done():
		t.Fatal("stalled request was not canceled")
	}
	body, err = source.Open(ctx, origin.URL+"/close")
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-streamClosed:
		if path != "/close" {
			t.Fatalf("unexpected response closed: %s", path)
		}
	case <-ctx.Done():
		t.Fatal("closing the body did not cancel its request")
	}
}

func TestUpdateSourceTLSValidation(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("received an update request using an untrusted server certificate")
	}))
	t.Cleanup(origin.Close)
	config := fmt.Appendf(nil, `{"updates":{"url":%q}}`, origin.URL)
	source, err := NewSource(config, "darwin-arm64", proxyService(t, netproxy.Options{}).Current())
	if err != nil {
		t.Fatal(err)
	}
	body, err := source.Manifest(t.Context(), false)
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); body != nil || !ok {
		t.Fatalf("expected certificate verification error, got %v", err)
	}
}

func proxyService(t *testing.T, options netproxy.Options) *netproxy.Service {
	t.Helper()
	options.Path = filepath.Join(t.TempDir(), "settings.jsonc")
	service, err := netproxy.New(options)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func localSource(t *testing.T, origin *httptest.Server, path string, snapshot netproxy.Snapshot) *Source {
	t.Helper()
	transport := origin.Client().Transport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 2 * time.Second
	source := newSource(origin.URL+path, snapshot, transport)
	source.retries = [2]time.Duration{}
	return source
}

func readUpdate(t *testing.T, want string, open func() (io.ReadCloser, error)) {
	t.Helper()
	body, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil || string(data) != want {
		t.Fatalf("response = %q, %v, want %q", data, err, want)
	}
}

func serverPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return number
}
