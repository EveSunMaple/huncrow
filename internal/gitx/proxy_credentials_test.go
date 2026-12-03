package gitx

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestGitProxyCredentialPersistence(t *testing.T) {
	for _, tc := range []struct{ mode, scheme, host string }{
		{settings.ProxyModeHTTP, "http", "proxy.example"},
		{settings.ProxyModeSOCKS5, "socks5h", "2001:db8::1"},
		{settings.ProxyModeSystem, "http", "proxy.example"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			git := newTestGit(t)
			if _, err := git.run(t.Context(), "", commandOptions{}, "config", "--global", "credential.helper", "store"); err != nil {
				t.Fatal(err)
			}
			service := gitProxyService(t, &gitTestSecrets{})
			cfg := service.Current().Config
			cfg.Mode, cfg.Host, cfg.Port = tc.mode, tc.host, 7894
			endpoint := url.URL{Scheme: tc.scheme, Host: net.JoinHostPort(tc.host, "7894"), User: url.UserPassword(testProxyUsername, testProxyPassword)}
			if tc.mode == settings.ProxyModeSystem {
				git.Env = append(git.Env, "http_proxy="+endpoint.String())
				saveGitProxy(t, service, cfg, nil)
			} else {
				cfg.Auth, cfg.Username = true, testProxyUsername
				saveGitProxy(t, service, cfg, []byte(testProxyPassword))
			}
			git = git.WithProxy(service)
			// Git's HTTP transport submits its proxy credential to the same approve operation.
			runGitCredential(t, git, "approve", "url="+endpoint.String())
			assertGitCredentialStore(t, git, tc.host, tc.mode == settings.ProxyModeSystem)
		})
	}
}

func assertGitCredentialStore(t *testing.T, git Git, proxyHost string, wantProxy bool) {
	t.Helper()
	// Git's helper must still persist and retrieve credentials for a repository
	// on the same host as the proxy and a different port.
	origin := url.URL{Scheme: "http", Host: net.JoinHostPort(proxyHost, "4188"), Path: "/project.git"}
	const originPassword = "fixture-origin-password"
	input := "url=" + origin.String() + "\nusername=fixture-origin"
	runGitCredential(t, git, "approve", input+"\npassword="+originPassword)
	if filled := runGitCredential(t, git, "fill", input); !strings.Contains(filled, "password="+originPassword+"\n") {
		t.Fatal("Git credential helper did not retrieve the origin credential")
	}
	data, err := os.ReadFile(filepath.Join(processProxyValue(git.Env, "HOME"), ".git-credentials"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := url.PathUnescape(string(data))
	if err != nil {
		t.Fatal("invalid test credential store entry")
	}
	if proxyStored := strings.Contains(decoded, testProxyPassword); proxyStored != wantProxy {
		t.Fatalf("credential helper stored proxy=%t, want %t", proxyStored, wantProxy)
	}
}

func runGitCredential(t *testing.T, git Git, action, input string) string {
	t.Helper()
	cmd, _, err := git.command(t.Context(), "", commandOptions{network: true}, []string{"credential", action})
	if err != nil {
		t.Fatal(err)
	}
	requireGitProxySanitized(t, strings.Join(cmd.Args, "\x00"))
	cmd.Stdin = strings.NewReader(input + "\n\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git credential %s: %v", action, err)
	}
	return string(out)
}
