package colortheme

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const remoteFixtureSecret = "echoed-theme-fixture-secret"
const remoteFixtureURL = "https://theme.invalid/root.json"

func TestFetchRemoteSafeProxyStatus(t *testing.T) {
	for _, test := range []struct{ status, want string }{
		{remoteFixtureSecret + " Invalid", ErrRemoteTransfer.Error()},
		{"407 " + remoteFixtureSecret, "HTTP 407"},
		{"502 " + remoteFixtureSecret, "HTTP 502"},
	} {
		base := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			client, proxy := net.Pipe()
			go func() {
				defer proxy.Close()
				request, err := http.ReadRequest(bufio.NewReader(proxy))
				if err == nil && request.Method == http.MethodConnect {
					_, _ = fmt.Fprintf(proxy, "HTTP/1.1 %s\r\nContent-Length: 0\r\n\r\n", test.status)
				}
			}()
			return client, nil
		}}
		fixtureProxy := func(*http.Request) (*url.URL, error) {
			return &url.URL{Scheme: "http", Host: "proxy.invalid:8080"}, nil
		}
		service, err := netproxy.New(netproxy.Options{
			Path: t.TempDir() + "/settings.json", SystemProxy: fixtureProxy,
			Environment: func(context.Context) ([]string, error) { return []string{"https_proxy=http://proxy.invalid:8080"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		client, err := service.Current().Client(t.Context(), &http.Client{Transport: base, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_, err = FetchRemote(t.Context(), remoteFixtureURL, t.TempDir(), &FetchOptions{Client: client})
		client.CloseIdleConnections()
		checkSafeRemoteError(t, err, test.want)
	}
}

func TestFetchRemoteSafeBodyErrors(t *testing.T) {
	for _, test := range []struct{ raw, want error }{
		{errors.New(remoteFixtureSecret), ErrRemoteTransfer},
		{fmt.Errorf("%s: %w", remoteFixtureSecret, context.Canceled), context.Canceled},
		{fmt.Errorf("%s: %w", remoteFixtureSecret, context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		client := &http.Client{Transport: remoteTestRoundTripper(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.ErrReader(test.raw))}, nil
		})}
		_, err := FetchRemote(t.Context(), remoteFixtureURL, t.TempDir(), &FetchOptions{Client: client})
		if !errors.Is(err, test.want) {
			t.Fatalf("got %v, want %v", err, test.want)
		}
		checkSafeRemoteError(t, err, test.want.Error())
	}
}

func TestFetchRemoteSafeRedirectErrors(t *testing.T) {
	for _, test := range []struct {
		location, body, want string
		status               int
	}{
		{"https://[" + remoteFixtureSecret, "", ErrRemoteTransfer.Error(), 0},
		{"https://user:" + remoteFixtureSecret + "@theme.invalid/theme.json", "", "without credentials", 0},
		{"http://theme.invalid/" + remoteFixtureSecret, "", "downgrades HTTPS to HTTP", 0},
		{"/" + remoteFixtureSecret, "", "HTTP 407", http.StatusProxyAuthRequired},
		{"/" + remoteFixtureSecret, "{}", "missing VS Code theme fields", http.StatusOK},
		{"/" + remoteFixtureSecret, `{"include":"parts.json"}`, "HTTP 407", http.StatusOK},
	} {
		client := &http.Client{Transport: remoteTestRoundTripper(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/root.json":
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {test.location}}, Body: http.NoBody}, nil
			case "/parts.json":
				return &http.Response{StatusCode: http.StatusProxyAuthRequired, Body: http.NoBody}, nil
			default:
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			}
		})}
		_, err := FetchRemote(t.Context(), remoteFixtureURL, t.TempDir(), &FetchOptions{Client: client})
		checkSafeRemoteError(t, err, test.want)
	}
}

func TestFetchRemoteSafeLimitAndProxyCredentials(t *testing.T) {
	for _, kind := range []string{netproxy.KindAuth, netproxy.KindConfig, netproxy.KindCredentialMissing, netproxy.KindCredentialUnavailable} {
		client := &http.Client{Transport: remoteTestRoundTripper(func(*http.Request) (*http.Response, error) {
			return nil, &netproxy.Error{Kind: kind, Field: remoteFixtureSecret}
		})}
		_, err := FetchRemote(t.Context(), remoteFixtureURL, t.TempDir(), &FetchOptions{Client: client})
		if got, ok := errors.AsType[*netproxy.Error](err); !ok || got.Kind != kind {
			t.Fatalf("got %v, want proxy error kind %q", err, kind)
		}
		checkSafeRemoteError(t, err, kind)
	}
	client := &http.Client{Transport: remoteTestRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(remoteFixtureSecret))}, nil
	})}
	fetch := themeDownload{client: client}
	_, _, err := fetch.read(t.Context(), &url.URL{Scheme: "https", Host: "theme.invalid"}, 5)
	checkSafeRemoteError(t, err, "theme payload exceeds 5 bytes")
}

func checkSafeRemoteError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), remoteFixtureSecret) {
		t.Fatalf("remote failure must contain %q without the proxy diagnostic, got %v", want, err)
	}
}
