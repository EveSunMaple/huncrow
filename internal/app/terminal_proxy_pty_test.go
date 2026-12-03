package app

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

const terminalProxyTarget = "http://terminal-proxy-target.invalid/check"

func testTerminalProxyPTY(t *testing.T) {
	library := strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT"))
	if library == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local library for PTY verification")
	}
	if _, err := os.Stat(library); err != nil {
		t.Fatal(err)
	}
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{})
	writeWorkspaceSettings(t, root, `{
		"terminal.integrated.env.osx":{"PATH":"/invalid/project","BASH_ENV":"project-env","WSLENV":"project-env"},
		"terminal.integrated.env.linux":{"PATH":"/invalid/project","BASH_ENV":"project-env","WSLENV":"project-env"},
		"terminal.integrated.env.windows":{"PATH":"C:\\invalid\\project","BASH_ENV":"project-env","WSLENV":"project-env"}
	}`)
	w.opts.Proxy = newTerminalTestProxy(t, nil)
	w.gitEnv.env = []string{"PATH=", "http_proxy=http://base.invalid", "GORACE=atexit_sleep_ms=0"}
	w.set.TerminalEnv = map[string]string{"PATH": "user-path", "http_proxy": "http://user.invalid"}
	t.Setenv("http_proxy", "http://ancestor.invalid")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestTerminalProxyEnvironment$", "--", terminalProxyArg}
	w.set.TerminalShell = `"` + exe + `" ` + strings.Join(args, " ") + " existing"
	updates := make(chan func(), 16)
	w.updateFn = func(update func()) { updates <- update }
	existing := w.newTerminal(root)
	waitTestTerminal(t, updates, existing)
	deadline := time.Now().Add(8 * time.Second)
	for !strings.Contains(existing.term.Text(), "ready") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(existing.term.Text(), "ready") {
		t.Fatal("default-off terminal did not receive the user environment")
	}

	saveTerminalTestProxy(t, w.opts.Proxy, settings.ProxyModeDirect, true, nil)
	w.ai.chat = &aiChatSession{agent: agents.Agent{Name: "fixture", Launch: agents.LaunchCommand{
		Command: exe, Args: args, Env: w.gitEnv.env,
	}}}
	w.aiLaunchTerminalLogin(acp.AuthMethod{Type: "terminal", Args: []string{"login"}, Env: map[string]string{"METHOD_ENV": "method"}})
	login := w.term.current()
	waitTestTerminal(t, updates, login)
	waitTerminalProxyExit(t, login)
	for !login.exited {
		runNextUpdate(t, updates, "terminal login exit")
	}

	proxy, requests := recordTerminalTestProxy(t)
	snapshot := w.opts.Proxy.Current()
	snapshot.Config.Mode, snapshot.Config.Port = settings.ProxyModeHTTP, proxy.Listener.Addr().(*net.TCPAddr).Port
	if _, err := w.opts.Proxy.Save(t.Context(), netproxy.Draft{Config: snapshot.Config, BaseRevision: snapshot.Revision}); err != nil {
		t.Fatal(err)
	}
	w.set.TerminalEnv["HUNCROW_PROXY_FIXTURE_ADDRESS"] = proxy.Listener.Addr().String()
	w.set.TerminalShell = `"` + exe + `" ` + strings.Join(args, " ") + " git"
	w.git.repoState = &repoState{}
	w.offerGitTerminal(root, "git fixture")
	w.toasts[len(w.toasts)-1].OnAction()
	git := w.term.current()
	waitTestTerminal(t, updates, git)
	git.term.Send([]byte("\n"))
	waitTerminalProxyExit(t, git)
	select {
	case target := <-requests:
		if target != terminalProxyTarget {
			t.Fatal("terminal proxy did not receive the absolute request target")
		}
	default:
		t.Fatal("terminal tool did not send the request through the proxy")
	}

	existing.term.Send([]byte("verify\n"))
	waitTerminalProxyExit(t, existing)
}

func recordTerminalTestProxy(t *testing.T) (*httptest.Server, <-chan string) {
	t.Helper()
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 1)
	server := &httptest.Server{Listener: local, Config: &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case requests <- r.RequestURI:
			default:
			}
			w.WriteHeader(http.StatusNoContent)
		}),
	}}
	server.Start()
	t.Cleanup(server.Close)
	return server, requests
}

func waitTestTerminal(t *testing.T, updates <-chan func(), s *termSession) {
	t.Helper()
	for s.term == nil && !s.closed {
		runNextUpdate(t, updates, "terminal startup")
	}
	if s.term == nil {
		t.Fatal("terminal startup failed")
	}
}

func waitTerminalProxyExit(t *testing.T, s *termSession) {
	t.Helper()
	waitSignal(t, s.term.Done(), "terminal helper exit")
	if code := s.term.ExitCode(); code != 0 {
		t.Fatalf("terminal helper failed environment assertions with code %d", code)
	}
}

func runTerminalProxyFixture(args []string) {
	if len(args) != 1 {
		os.Exit(2)
	}
	if os.Getenv("BASH_ENV") != "" || os.Getenv("WSLENV") != "" {
		os.Exit(3)
	}
	switch args[0] {
	case "existing":
		if os.Getenv("PATH") != "user-path" || os.Getenv("http_proxy") != "http://user.invalid" {
			os.Exit(4)
		}
		fmt.Println("ready")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil || os.Getenv("http_proxy") != "http://user.invalid" {
			os.Exit(5)
		}
	case "login":
		if os.Getenv("METHOD_ENV") != "method" || os.Getenv("http_proxy") != "" || os.Getenv("HTTP_PROXY") != "" {
			os.Exit(6)
		}
	case "git":
		address := os.Getenv("HUNCROW_PROXY_FIXTURE_ADDRESS")
		if os.Getenv("http_proxy") != "http://"+address || os.Getenv("PATH") != "user-path" {
			os.Exit(7)
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "git fixture" {
			os.Exit(8)
		}
		if err := terminalFixtureRequest(address); err != nil {
			os.Exit(10)
		}
	default:
		os.Exit(9)
	}
}

func terminalFixtureRequest(address string) error {
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if target != address {
				return nil, fmt.Errorf("test dial denied")
			}
			return new(net.Dialer).DialContext(ctx, network, target)
		},
	}}
	defer client.CloseIdleConnections()
	response, err := client.Head(terminalProxyTarget)
	if err != nil {
		return err
	}
	if err := response.Body.Close(); err != nil {
		return err
	}
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("test proxy returned HTTP %d", response.StatusCode)
	}
	return nil
}
