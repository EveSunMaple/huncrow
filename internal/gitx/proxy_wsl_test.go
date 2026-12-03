package gitx

import (
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

const originalGitWSLEnv = "KEEP/p:PATH/l:HTTP_PROXY/w:no_proxy/p"

func TestGitWSLProxyEnvironment(t *testing.T) {
	capturePath := filepath.Join(t.TempDir(), "capture.json")
	helper := gitTestHelper(t, "proxy-env", testProxyCapture+"="+capturePath,
		"WSLENV="+originalGitWSLEnv, "http_proxy=http://127.0.0.1:1", "KEEP=untouched")
	service, _ := testAuthenticatedGitProxy(t)
	git := Git{Path: "git", Env: helper.Env, WSLPath: helper.Path, WSLDistro: "Ubuntu",
		extraEnv: []string{"GIT_COMMON_DIR=/home/user/git-common"}}.WithProxy(service)
	base := slices.Clone(git.Env)
	for _, mode := range []string{settings.ProxyModeHTTP, settings.ProxyModeSOCKS5} {
		t.Run(mode+" credentials only in bridge environment", func(t *testing.T) {
			cfg := service.Current().Config
			if cfg.Mode != mode {
				cfg.Mode = mode
				saveGitProxy(t, service, cfg, []byte(testProxyPassword))
			}
			withDiagnostic := git
			withDiagnostic.Env = slices.Concat(git.Env, []string{testProxyDiagnostic + "=yes"})
			repo := &Repo{git: withDiagnostic, root: testWSLRepo, commonDir: testWSLRepo + `\.git`}
			var progress []string
			options := SubmoduleUpdateOptions{Paths: []string{"modules/a b"}, Init: true, Recursive: true}
			err := repo.SubmoduleUpdate(t.Context(), options, func(line string) { progress = append(progress, line) })
			assertGitProxyDiagnostic(t, err, progress)
			assertGitWSLManualCapture(t, readGitProxyCapture(t, capturePath), mode)
		})
	}
	t.Run("local submodule sync", func(t *testing.T) {
		repo := &Repo{git: git, root: testWSLRepo, commonDir: testWSLRepo + `\.git`}
		if err := repo.SubmoduleSync(t.Context(), nil, true); err != nil {
			t.Fatal(err)
		}
		capture := readGitProxyCapture(t, capturePath)
		if !slices.Equal(capture.Args[:min(6, len(capture.Args))], []string{"-d", "Ubuntu", "--cd", testWSLLinuxRepo, "-e", "env"}) ||
			processProxyValue(capture.Env, "WSLENV") != originalGitWSLEnv ||
			processProxyValue(capture.Env, "HUNCROW_WSL_HTTP_PROXY") != "" {
			t.Fatal("local WSL command received a proxy wrapper or changed the original environment")
		}
	})
	t.Run("system WSL fetch without host endpoint", func(t *testing.T) {
		cfg := service.Current().Config
		cfg.Mode, cfg.NoProxy = settings.ProxyModeSystem, []string{"workspace.invalid"}
		saveGitProxy(t, service, cfg, nil)
		withoutEndpoint := git
		withoutEndpoint.Env = slices.DeleteFunc(slices.Clone(git.Env), func(entry string) bool { return strings.HasPrefix(entry, "http_proxy=") })
		repo := &Repo{git: withoutEndpoint, root: testWSLRepo, commonDir: testWSLRepo + `\.git`}
		if err := repo.Fetch(t.Context(), RemoteOptions{Remote: "origin"}, nil); err != nil {
			t.Fatal(err)
		}
		capture := readGitProxyCapture(t, capturePath)
		assertGitWSLWrapper(t, capture.Args)
		if processProxyValue(capture.Env, "WSLENV") != "KEEP/p:PATH/l:HUNCROW_WSL_NO_PROXY/u" ||
			!strings.Contains(processProxyValue(capture.Env, "HUNCROW_WSL_NO_PROXY"), "workspace.invalid") {
			t.Fatal("system WSL fetch without a host endpoint must forward only bypass rules")
		}
	})
	t.Run("direct WSL fetch", func(t *testing.T) {
		cfg := service.Current().Config
		cfg.Mode = settings.ProxyModeDirect
		saveGitProxy(t, service, cfg, nil)
		repo := &Repo{git: git, root: testWSLRepo, commonDir: testWSLRepo + `\.git`}
		if err := repo.Fetch(t.Context(), RemoteOptions{Remote: "origin"}, nil); err != nil {
			t.Fatal(err)
		}
		capture := readGitProxyCapture(t, capturePath)
		assertGitWSLWrapper(t, capture.Args)
		if env := processProxyValue(capture.Env, "WSLENV"); env != "KEEP/p:PATH/l" {
			t.Fatalf("direct WSLENV = %q", env)
		}
		for _, key := range gitTestProxyKeys {
			if processHasProxyVar(capture.Env, key) || processHasProxyVar(capture.Env, "HUNCROW_WSL_"+key) {
				t.Fatalf("direct WSL process inherited %s", key)
			}
		}
	})
	if !slices.Equal(git.Env, base) {
		t.Fatal("WSL Git mutated its shared base environment")
	}
}

func assertGitWSLManualCapture(t *testing.T, capture gitProxyProcessCapture, mode string) {
	t.Helper()
	requireGitProxySanitized(t, strings.Join(capture.Args, "\x00"))
	assertGitWSLWrapper(t, capture.Args)
	scheme := "http"
	if mode == settings.ProxyModeSOCKS5 {
		scheme = "socks5h"
	}
	want := []string{"env", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GCM_INTERACTIVE=never", "GIT_ASKPASS=",
		"GIT_COMMON_DIR=/home/user/git-common", "GIT_LITERAL_PATHSPECS=0", "GIT_GLOB_PATHSPECS=0", "GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0",
		"git", "-c", "credential." + scheme + "://127.0.0.1:7894.helper=", "-c", "core.quotepath=false", "submodule", "update", "--init", "--recursive", "--progress", "--", "modules/a b"}
	if !slices.Equal(capture.Args[9:], want) {
		t.Fatal("proxy wrapper changed WSL Git arguments")
	}
	forward := strings.Split(processProxyValue(capture.Env, "WSLENV"), ":")
	if !slices.Equal(forward, []string{"KEEP/p", "PATH/l", "HUNCROW_WSL_HTTP_PROXY/u", "HUNCROW_WSL_HTTPS_PROXY/u", "HUNCROW_WSL_ALL_PROXY/u", "HUNCROW_WSL_NO_PROXY/u"}) ||
		processProxyValue(capture.Env, "KEEP") != "untouched" {
		t.Fatal("WSL proxy forwarding replaced unrelated inherited variables or flags")
	}
	endpoint := (&url.URL{Scheme: scheme, Host: "127.0.0.1:7894", User: url.UserPassword(testProxyUsername, testProxyPassword)}).String()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		if processProxyValue(capture.Env, "HUNCROW_WSL_"+key) != endpoint || processHasProxyVar(capture.Env, key) {
			t.Fatalf("WSL did not exclusively bridge the encoded credential for %s", key)
		}
	}
}

func assertGitWSLWrapper(t *testing.T, args []string) {
	t.Helper()
	want := []string{"-d", "Ubuntu", "--cd", testWSLLinuxRepo, "-e", "sh", "-c"}
	if len(args) < 9 || !slices.Equal(args[:7], want) || args[8] != "_" || !strings.Contains(args[7], `exec "$@"`) {
		t.Fatal("WSL did not wrap Git with its original distribution and working directory")
	}
}
