package lspinstall

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestHTTPClientProxyUsesSuppliedEnv(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		t.Setenv(key, "http://process-proxy.test:8080")
	}
	t.Setenv("NO_PROXY", "*")
	env := []string{
		"http_proxy=http://http-proxy.test:8080",
		"HTTPS_PROXY=http://https-proxy.test:8080",
		"no_proxy=internal.test,10.0.0.0/8",
	}
	for _, tc := range []struct {
		url, want string
	}{
		{"http://example.test/a", "http://http-proxy.test:8080"},
		{"https://example.test/a", "http://https-proxy.test:8080"},
		{"https://a.internal.test", ""},
		{"http://10.0.2.3", ""},
		{"http://localhost:8080", ""},
	} {
		t.Run(tc.url, func(t *testing.T) {
			checkRequestProxy(t, env, tc.url, tc.want)
		})
	}
	checkRequestProxy(t, nil, "https://example.test/a", "")
}

func checkRequestProxy(t *testing.T, env []string, target, want string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := newHTTPClient(env).Transport.(*http.Transport).Proxy(req)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if result != nil {
		got = result.String()
	}
	if got != want {
		t.Errorf("proxy for %s = %q, want %q", target, got, want)
	}
}

func testInstallProxyArchiveDiagnostics(t *testing.T) {
	const fixturePassword = "echoed-fixture-password"
	for _, tc := range []struct{ status, safeMessage string }{
		{"599 " + fixturePassword, "unexpected HTTP status 599"},
		{fixturePassword + " Invalid", "HTTP archive transfer failed"},
	} {
		service := testInstallerProxyService(t, installerTestSecrets(fixturePassword))
		current := service.Current()
		config := current.Config
		config.Mode, config.Auth, config.Username = settings.ProxyModeHTTP, true, "fixture-user"
		proxy, err := service.Save(t.Context(), netproxy.Draft{Config: config, BaseRevision: current.Revision, Password: []byte(fixturePassword)})
		if err != nil {
			t.Fatal(err)
		}
		in := New(Options{Root: t.TempDir(), Client: &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				DialContext: func(context.Context, string, string) (net.Conn, error) {
					client, server := net.Pipe()
					go func() {
						defer server.Close()
						req, err := http.ReadRequest(bufio.NewReader(server))
						if err == nil && req.Header.Get("Proxy-Authorization") != "" {
							_, _ = io.WriteString(server, "HTTP/1.1 "+tc.status+"\r\nContent-Length: 0\r\n\r\n")
						}
					}()
					return client, nil
				},
			},
		}})
		in.packages = map[string]packageSpec{
			"server": installerArchive(in.platform, "v1", installerTestAsset(nil, "http://download.invalid/archive", testExecutable("server"))),
		}
		_, err = in.InstallWithOptions(t.Context(), "server", InstallOptions{Proxy: &proxy})
		if err == nil || !strings.Contains(err.Error(), tc.safeMessage) || strings.Contains(err.Error(), fixturePassword) {
			t.Fatal("archive proxy failure did not produce a safe diagnostic")
		}
		assertEmptyInstallTemp(t, in.root)
	}
}
