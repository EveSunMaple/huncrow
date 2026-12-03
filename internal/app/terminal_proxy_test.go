package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/locales"
)

const terminalProxyArg = "huncrow-terminal-proxy-fixture"

func TestTerminalProxyEnvironment(t *testing.T) {
	if i := slices.Index(os.Args, terminalProxyArg); i >= 0 {
		runTerminalProxyFixture(os.Args[i+1:])
		os.Exit(0)
	}
	t.Run("environment policy", testTerminalProxyPolicy)
	t.Run("trust changes during credential lookup", testTerminalProxyTrustChanges)
	t.Run("local PTY", testTerminalProxyPTY)
}

func newTerminalTestProxy(t *testing.T, secrets netproxy.SecretStore) *netproxy.Service {
	t.Helper()
	proxy, err := netproxy.New(netproxy.Options{
		Path: filepath.Join(t.TempDir(), "settings.json"), Secrets: secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	return proxy
}

func saveTerminalTestProxy(t *testing.T, proxy *netproxy.Service, mode string, enabled bool, password []byte) {
	t.Helper()
	snapshot := proxy.Current()
	snapshot.Config.Mode, snapshot.Config.Terminal = mode, enabled
	snapshot.Config.Host, snapshot.Config.Port = "127.0.0.1", 7894
	snapshot.Config.NoProxy = []string{"skip.invalid"}
	if password != nil {
		snapshot.Config.Auth, snapshot.Config.Username = true, "fixture"
	}
	_, err := proxy.Save(t.Context(), netproxy.Draft{
		Config: snapshot.Config, BaseRevision: snapshot.Revision, Password: password,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func testTerminalProxyPolicy(t *testing.T) {
	proxy := newTerminalTestProxy(t, nil)
	e := terminalEnvironment{
		goos:      runtime.GOOS,
		inherited: []string{"http_proxy=http://host.invalid", "WSLENV=preexisting"},
		user:      map[string]string{"http_proxy": "http://user.invalid", "OVERRIDE": "user"},
		project:   map[string]string{"http_proxy": "http://project.invalid", "OVERRIDE": "project"},
	}
	base := []string{"http_proxy=http://base.invalid", "OVERRIDE=base"}
	wantUnchanged := blankInherited(e.resolve(base, e.project), e.inherited, runtime.GOOS)
	if proxy.Current().Config.Terminal {
		t.Fatal("terminal proxy is enabled by default")
	}
	local := termsvc.Shell{ID: "custom", Path: "wsl.exe", Args: []string{"custom-arg"}}
	for _, tc := range []struct {
		mode, endpoint string
		enabled        bool
	}{
		{settings.ProxyModeHTTP, "http://project.invalid", false},
		{settings.ProxyModeSystem, "http://project.invalid", true},
		{settings.ProxyModeDirect, "", true},
		{settings.ProxyModeHTTP, "http://127.0.0.1:7894", true},
		{settings.ProxyModeSOCKS5, "socks5h://127.0.0.1:7894", true},
	} {
		saveTerminalTestProxy(t, proxy, tc.mode, tc.enabled, nil)
		e.proxy = proxy.Current()
		got, err := e.prepare(t.Context(), local, base)
		if err != nil || !slices.Contains(got.env, "http_proxy="+tc.endpoint) || !slices.Contains(got.env, "OVERRIDE=project") {
			t.Fatalf("terminal proxy or layer precedence differs in %s: %v", tc.mode, err)
		}
		if !tc.enabled && !slices.Equal(got.env, wantUnchanged) {
			t.Fatal("disabled terminal proxy changed order or values")
		}
		if !slices.Equal(got.command, []string{local.Path, "custom-arg"}) {
			t.Fatal("terminal rewriting changed a custom launcher command")
		}
	}
	saveTerminalTestProxy(t, proxy, settings.ProxyModeHTTP, false, nil)
	e.proxy = proxy.Current()
	for _, shell := range []termsvc.Shell{
		{ID: "wsl", Path: "wsl.exe"},
		{ID: "wsl:Ubuntu", Path: "wsl.exe", Args: []string{"-d", "Ubuntu", "--cd", "/work"}},
	} {
		want := wantUnchanged
		if shell.ID == "wsl:Ubuntu" {
			want = termsvc.ForwardToWSL(want, e.wslKeys(want))
		}
		got, err := e.prepare(t.Context(), shell, base)
		if err != nil || !slices.Equal(got.env, want) || !slices.Equal(got.command, append([]string{shell.Path}, shell.Args...)) {
			t.Fatalf("disabled terminal proxy changed WSL launch %s: %v", shell.ID, err)
		}
	}
	inherited := []string{"HtTp_PrOxY=http://old.invalid"}
	if got := blankInherited([]string{"http_proxy=http://proxy.invalid"}, inherited, "windows"); !slices.Equal(got, []string{"HtTp_PrOxY=http://proxy.invalid"}) {
		t.Fatal("Windows override missed the inherited case spelling")
	}
	if got := blankInherited(nil, inherited, "windows"); !slices.Equal(got, []string{"HtTp_PrOxY="}) {
		t.Fatal("Windows direct mode revived an inherited proxy")
	}
}

type terminalProxySecretGate struct {
	started chan struct{}
	release chan struct{}
}

func (s terminalProxySecretGate) Get(string) ([]byte, error) {
	s.started <- struct{}{}
	<-s.release
	return []byte("fixture-credential"), nil
}
func (terminalProxySecretGate) Set(string, []byte) error { return nil }
func (terminalProxySecretGate) Delete(string) error      { return nil }

func testTerminalProxyTrustChanges(t *testing.T) {
	integrationRoot := t.TempDir()
	t.Setenv("TMPDIR", integrationRoot)
	for _, automatic := range []bool{false, true} {
		w := newTestWorkbench(t, "")
		root := attachTestWorkspace(t, w, map[string]string{})
		writeWorkspaceSettings(t, root, `{"terminal.integrated.env.osx":{"BASH_ENV":"project-env"},"terminal.integrated.env.linux":{"BASH_ENV":"project-env"},"terminal.integrated.env.windows":{"BASH_ENV":"project-env"}}`)
		id, err := gitx.InspectWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		w.allowWorkspace(id)
		w.gitEnv.env = []string{"PATH="}
		w.set.TerminalShell = "zsh"
		gate := terminalProxySecretGate{started: make(chan struct{}, 1), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(gate.release) })
		t.Cleanup(release)
		w.opts.Proxy = newTerminalTestProxy(t, gate)
		saveTerminalTestProxy(t, w.opts.Proxy, settings.ProxyModeHTTP, true, []byte("fixture-credential"))
		updates := make(chan func(), 8)
		w.updateFn = func(update func()) { updates <- update }
		// A regression must fail locally without letting a missing VT library download.
		t.Setenv("MYGO_GHOSTTY_VT", " ")
		s := w.newTerminalSession(root, automatic)
		waitSignal(t, gate.started, "proxy credential lookup")
		w.stopWorkspaceTrust()
		release()
		runNextUpdate(t, updates, "terminal trust failure")
		if !s.closed || s.term != nil || len(w.toasts) == 0 || !strings.Contains(w.toasts[0].Title, "context canceled") {
			t.Fatal("terminal did not report revoked trust before launching")
		}
		if dirs, err := filepath.Glob(filepath.Join(integrationRoot, "huncrow-zsh-*")); err != nil || len(dirs) != 0 {
			t.Fatalf("terminal trust failure did not clean up the Zsh directory: %v", err)
		}
	}
}

func TestTerminalProxyDisabledRevocationDuringPreparation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{name: "silent cancellation"},
		{name: "actual startup error", failure: errors.New("fixture startup error")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integrationRoot := t.TempDir()
			t.Setenv("TMPDIR", integrationRoot)
			t.Setenv("MYGO_GHOSTTY_VT", " ")
			w := newTestWorkbench(t, "")
			root := attachTestWorkspace(t, w, map[string]string{})
			writeWorkspaceSettings(t, root, `{"terminal.integrated.env.osx":{"BASH_ENV":"project-env"},"terminal.integrated.env.linux":{"BASH_ENV":"project-env"},"terminal.integrated.env.windows":{"BASH_ENV":"project-env"}}`)
			id, err := gitx.InspectWorkspace(root)
			if err != nil {
				t.Fatal(err)
			}
			w.allowWorkspace(id)
			revoke := w.trust.cancel
			w.gitEnv.env = []string{"PATH="}
			w.set.TerminalShell = `"` + filepath.Join(integrationRoot, "zsh") + `"`
			w.opts.Proxy = newTerminalTestProxy(t, nil)
			updates := make(chan func(), 8)
			w.updateFn = func(update func()) { updates <- update }
			var preparedDir string
			w.term.startFn = func(s *termSession, check func() error) {
				checks := 0
				w.startTerminal(s, func() error {
					checks++
					if checks == 2 {
						dirs, _ := filepath.Glob(filepath.Join(integrationRoot, "huncrow-zsh-*"))
						if len(dirs) == 1 {
							preparedDir = dirs[0]
						}
						revoke()
						if tc.failure != nil {
							return tc.failure
						}
					}
					return check()
				})
			}
			s := w.newTerminalSession(root, true)
			runNextUpdate(t, updates, "terminal startup result")
			if !s.closed || s.term != nil {
				t.Fatal("revoked terminal was not closed")
			}
			if runtime.GOOS != "windows" {
				if preparedDir == "" {
					t.Fatal("zsh environment was not prepared before revocation")
				}
				if _, err := os.Stat(preparedDir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("zsh temporary directory survived: %v", err)
				}
			}
			logs := w.output.lines(outputApp)
			if tc.failure == nil {
				if len(w.toasts) != 0 || slices.ContainsFunc(logs, func(log outputLine) bool { return log.err }) {
					t.Fatalf("cancelled terminal reported a startup failure: %s", context.Canceled)
				}
			} else {
				message := locales.TerminalStartFailed(tc.failure.Error())
				if len(w.toasts) != 1 || w.toasts[0].Title != message ||
					!slices.ContainsFunc(logs, func(log outputLine) bool { return log.err && log.text == message }) {
					t.Fatal("real startup failure was not reported")
				}
			}
		})
	}
}
