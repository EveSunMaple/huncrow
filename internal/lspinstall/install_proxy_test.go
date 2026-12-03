package lspinstall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestInstallProxySnapshot(t *testing.T) {
	t.Run("archive redirects", testInstallProxyRedirect)
	t.Run("archive diagnostics", testInstallProxyArchiveDiagnostics)
	t.Run("portable Node", testPortableNodeProxySnapshot)
	t.Run("npm environment", testNPMProxyEnvironment)
	t.Run("command diagnostics", testInstallProxyDiagnostics)
}

func testInstallProxyRedirect(t *testing.T) {
	data := installerGzip(t, "proxy archive")
	var first, second atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://other-download.invalid/archive", http.StatusFound)
			return
		}
		_, _ = w.Write(data)
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		second.Add(1)
		_, _ = w.Write(data)
	}))
	defer b.Close()

	service := testInstallerProxyService(t, nil)
	proxyA := testInstallerProxySave(t, service, settings.ProxyModeHTTP, proxyPort(t, a.URL))
	run := New(Options{Root: t.TempDir(), Client: &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr != a.Listener.Addr().String() && addr != b.Listener.Addr().String() {
					return nil, fmt.Errorf("test disallowed archive connection to %s", addr)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			testInstallerProxySave(t, service, settings.ProxyModeHTTP, proxyPort(t, b.URL))
			return nil
		},
	}})
	run.packages = map[string]packageSpec{
		"before": installerArchive(run.platform, "v1", installerTestAsset(data, "http://download.invalid/redirect", testExecutable("server"))),
		"after":  installerArchive(run.platform, "v1", installerTestAsset(data, "http://download.invalid/archive", testExecutable("server"))),
	}
	proxy := proxyA
	for _, name := range []string{"before", "after"} {
		installed, err := run.InstallWithOptions(t.Context(), name, InstallOptions{Proxy: &proxy})
		if err != nil {
			t.Fatal(err)
		}
		assertInstallContents(t, installed.Command[0], "proxy archive")
		proxy = service.Current()
	}
	if gotA, gotB := first.Load(), second.Load(); gotA != 2 || gotB != 1 {
		t.Fatalf("archive and redirect requests by proxy = %d, %d; want 2, 1", gotA, gotB)
	}
	assertEmptyInstallTemp(t, run.root)
}

func testPortableNodeProxySnapshot(t *testing.T) {
	in, spec, _ := newInstallerNPMTest(t, "v13.9.0")
	in.env = append(in.env, testProcessEnv+"=record-proxy")
	service := testInstallerProxyService(t, nil)
	proxyA := testInstallerProxySave(t, service, settings.ProxyModeHTTP, 32110)
	in.archive = func(ctx context.Context, client *http.Client, a asset, path string, _ func(Progress)) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node-download.invalid/", nil)
		if err != nil {
			return err
		}
		selected, err := client.Transport.(*http.Transport).Proxy(req)
		if err != nil || selected == nil || selected.String() != "http://127.0.0.1:32110" {
			return fmt.Errorf("portable Node proxy = %s, error %v", selected, err)
		}
		testInstallerProxySave(t, service, settings.ProxyModeSOCKS5, 32111)
		runner := filepath.Join(path, a.executable)
		copyInstallerTestBinary(t, runner)
		return writeInstallerTestFile(filepath.Join(filepath.Dir(runner), "node_modules", "npm", "bin", "npm-cli.js"), []byte("fixture"))
	}

	for _, tc := range []struct{ name, want string }{
		{"pyright", "http://127.0.0.1:32110"},
		{"other", "socks5h://127.0.0.1:32111"},
	} {
		proxy := service.Current()
		if tc.name == "pyright" {
			proxy = proxyA
		}
		if _, err := in.InstallWithOptions(t.Context(), tc.name, InstallOptions{Proxy: &proxy}); err != nil {
			t.Fatal(err)
		}
		call := readInstallerInvocation(t, filepath.Join(in.root, tc.name, spec.version))
		if call.Proxy != tc.want || call.NPMProxy != tc.want {
			t.Fatalf("Node/npm %s proxies = %q, %q; want %q", tc.name, call.Proxy, call.NPMProxy, tc.want)
		}
	}
}

func testNPMProxyEnvironment(t *testing.T) {
	base := []string{
		"HTTP_PROXY=http://old.invalid:8080", "HtTpS_pRoXy=http://old-mixed.invalid:8080",
		"NO_PROXY=old.invalid", "pRoXy=http://generic.invalid:8080",
		"NPM_CONFIG_PROXY=http://npm-old.invalid:8080", "npm_config_Proxy=http://second-npm-old.invalid:8080",
		"NPM_CONFIG_HTTPS-PROXY=http://npm-https-old.invalid:8080", "NPM_CONFIG_NOPROXY=*",
		"npm_config_registry=https://registry.invalid", "npm_config_cafile=certificate.pem",
	}
	orig := slices.Clone(base)
	service := testInstallerProxyService(t, nil)
	for _, tc := range []struct{ mode, wantHTTP, wantHTTPS, wantNoProxy string }{
		{settings.ProxyModeSystem, "", "", ""},
		{settings.ProxyModeDirect, "false", "null", "*"},
		{settings.ProxyModeHTTP, "http://127.0.0.1:32110", "http://127.0.0.1:32110", "extra.invalid,localhost,127.0.0.1,::1,127.0.0.0/8"},
		{settings.ProxyModeSOCKS5, "socks5h://127.0.0.1:32110", "socks5h://127.0.0.1:32110", "extra.invalid,localhost,127.0.0.1,::1,127.0.0.0/8"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			proxy := testInstallerProxySave(t, service, tc.mode, 32110)
			got, err := (InstallOptions{Proxy: &proxy}).npmEnv(t.Context(), base, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range base[len(base)-2:] {
				if !slices.Contains(got, key) {
					t.Errorf("npm environment dropped %s", key)
				}
			}
			if tc.mode == settings.ProxyModeSystem {
				if !slices.Contains(got, base[3]) || !slices.Contains(got, base[4]) || !slices.Contains(got, base[7]) {
					t.Fatalf("system npm environment changed the tool's own proxy config")
				}
				return
			}
			assertNPMProxyOverrides(t, got, []string{tc.wantHTTP, tc.wantHTTPS, tc.wantNoProxy})
		})
	}
	if !slices.Equal(base, orig) {
		t.Fatal("npm environment mutated its input")
	}
}

func assertNPMProxyOverrides(t *testing.T, env []string, want []string) {
	t.Helper()
	var matched []string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ReplaceAll(strings.ToLower(key), "-", "_") {
		case "npm_config_proxy", "npm_config_https_proxy", "npm_config_noproxy":
			matched = append(matched, value)
		case "proxy":
			t.Error("stale generic PROXY variable reached npm")
		case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
			if want[2] == "*" || key != strings.ToLower(key) && key != strings.ToUpper(key) {
				t.Error("stale proxy environment variable reached npm")
			}
		}
	}
	if !slices.Equal(matched, want) {
		t.Fatalf("npm proxy/https-proxy/noproxy = %q; want %q", matched, want)
	}
}

func testInstallProxyDiagnostics(t *testing.T) {
	const username, password = "fixture-user", "fixture-password-%!z"
	service := testInstallerProxyService(t, installerTestSecrets(password))
	current := service.Current()
	config := current.Config
	config.Mode, config.Auth, config.Username = settings.ProxyModeHTTP, true, username
	proxy, err := service.Save(t.Context(), netproxy.Draft{Config: config, BaseRevision: current.Revision, Password: []byte(password)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, name, detail string }{
		{"managed-proxy-error", "pyright", "child process test diagnostic"},
		{"managed-proxy-truncated", "gopls", "child process test diagnostic"},
		{"managed-proxy-truncated-stderr", "gopls", "complete stdout diagnostic"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			in, _, node := newInstallerNPMTest(t, "v22.22.2")
			copyInstallerTestBinary(t, filepath.Join(filepath.Dir(node), testExecutable("go")))
			if err := writeInstallerTestFile(filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js"), []byte("fixture")); err != nil {
				t.Fatal(err)
			}
			in.env = append(in.env, testProcessEnv+"="+tc.mode, "NPM_CONFIG_LOGS-DIR="+t.TempDir(), "NPM_CONFIG_LOGS_MAX=99",
				"NPM_CONFIG_TIMING=true", "NPM_CONFIG_Cache="+t.TempDir(), "NpM_cOnFiG_cAcHe="+t.TempDir())
			in.packages["gopls"] = packageSpec{version: "v0.24.0", kind: kindGo}
			_, err := in.InstallWithOptions(t.Context(), tc.name, InstallOptions{Proxy: &proxy})
			exit, ok := errors.AsType[*exec.ExitError](err)
			if !ok || exit.ExitCode() != 7 {
				t.Fatalf("child diagnostic lost its exit status")
			}
			got := err.Error()
			if strings.Contains(got, username) || strings.Contains(got, password) || strings.Contains(got, "!z") {
				t.Fatal("child diagnostic leaked proxy credentials")
			}
			if !strings.Contains(got, tc.detail) || !strings.Contains(got, "[redacted]") || strings.Contains(got, "xxxxx") {
				t.Fatal("child diagnostic did not safely retain the expected details")
			}
			assertEmptyInstallTemp(t, in.root)
		})
	}
}

func testManagedProxyProcess(mode string, args []string) error {
	value := os.Getenv("https_proxy")
	endpoint, err := url.Parse(value)
	if err != nil || endpoint.User == nil {
		return errors.New("test proxy credential missing")
	}
	password, hasPassword := endpoint.User.Password()
	if !hasPassword || slices.ContainsFunc(args, func(arg string) bool {
		return strings.Contains(arg, password) || strings.Contains(arg, endpoint.User.String())
	}) {
		return errors.New("test proxy credentials or argument isolation failed")
	}
	if len(args) > 4 {
		staging := filepath.Dir(args[3])
		if os.Getenv("npm_config_https_proxy") != value || os.Getenv("npm_config_logs_max") != "0" ||
			os.Getenv("npm_config_timing") != "false" || os.Getenv("npm_config_logs_dir") != filepath.Join(staging, "npm-logs") ||
			os.Getenv("npm_config_cache") != filepath.Join(staging, "npm-cache") {
			return errors.New("test npm authentication environment or log isolation failed")
		}
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if key != "npm_config_cache" && strings.EqualFold(key, "npm_config_cache") {
				return errors.New("test inherited npm cache reached child")
			}
		}
	}
	const diagnostic = "child process test diagnostic"
	switch mode {
	case "managed-proxy-truncated":
		// Only the last two bytes of the password fit in the retained tail.
		fmt.Fprint(os.Stdout, password, strings.Repeat("x", (4<<10)-2))
	case "managed-proxy-truncated-stderr":
		fmt.Fprintln(os.Stdout, "complete stdout diagnostic", password)
		fmt.Fprint(os.Stderr, password, strings.Repeat("x", (4<<10)-2-len(diagnostic)-1))
		return errors.New(diagnostic)
	default:
		fmt.Fprintln(os.Stdout, endpoint.User.Username(), password, endpoint.String())
	}
	return fmt.Errorf("%s %s", diagnostic, password)
}

type installerTestSecrets string

func (s installerTestSecrets) Get(string) ([]byte, error) { return []byte(s), nil }
func (s installerTestSecrets) Set(string, []byte) error   { return nil }
func (s installerTestSecrets) Delete(string) error        { return nil }

func testInstallerProxyService(t *testing.T, secrets netproxy.SecretStore) *netproxy.Service {
	t.Helper()
	service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.jsonc"), Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func testInstallerProxySave(t *testing.T, service *netproxy.Service, mode string, port int) netproxy.Snapshot {
	t.Helper()
	current := service.Current()
	config := current.Config
	config.Mode, config.Port, config.NoProxy = mode, port, []string{"extra.invalid"}
	next, err := service.Save(t.Context(), netproxy.Draft{Config: config, BaseRevision: current.Revision})
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func proxyPort(t *testing.T, rawURL string) int {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(target.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}
