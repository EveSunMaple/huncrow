package app

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	aiProxyFixtureMode = "HUNCROW_AI_PROXY_FIXTURE_MODE"
	aiProxyFixtureDir  = "HUNCROW_AI_PROXY_FIXTURE_DIR"
	aiProxyPassword    = "probe password/work@node"
)

func TestAITestConnectionProxyEnvironment(t *testing.T) {
	if os.Getenv(aiProxyFixtureMode) != "" {
		runAIProxyFixture(t)
		return
	}
	proxy := newAIProxyFixtureService(t)
	home, root := t.TempDir(), t.TempDir()
	w := New(Options{HomeDir: home, Proxy: proxy, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w.ws = ws
	updates := make(chan func(), 1)
	w.updateFn = func(update func()) { updates <- update }

	checkProbe := func(t *testing.T, dir string) {
		t.Helper()
		agent := aiProxyFixtureAgent(t, dir, "system")
		w.startAITestConnection(agent)
		runNextUpdate(t, updates, "ACP connection test")
		state := w.aiAgents.tests[agent.ID]
		if state.running || state.info == nil {
			t.Fatalf("ACP connection test failed: %s", state.errText)
		}
		display := aiTestSuccessText(*state.info) + "\n" + aiTestSuccessTooltip(*state.info)
		if !strings.Contains(display, "[redacted]") || strings.Contains(display, aiProxyPassword) ||
			strings.Contains(display, url.User(aiProxyPassword).String()) || state.info.AuthMethods[0].ID != "method-id" {
			t.Fatal("ACP settings displayed credential text or changed the authentication method ID")
		}
	}
	t.Run("restricted uses home", func(t *testing.T) { checkProbe(t, home) })
	t.Run("trusted uses workspace", func(t *testing.T) {
		id, err := gitx.InspectWorkspace(ws.Root())
		if err != nil {
			t.Fatal(err)
		}
		w.allowWorkspace(id)
		checkProbe(t, ws.Root())
	})
	t.Run("replaced workspace is rejected", func(t *testing.T) {
		if err := os.Rename(ws.Root(), ws.Root()+"-old"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(ws.Root() + "-old"); err != nil {
				t.Error(err)
			}
		})
		if err := os.Mkdir(ws.Root(), 0o700); err != nil {
			t.Fatal(err)
		}
		agent := aiProxyFixtureAgent(t, ws.Root(), "system")
		w.startAITestConnection(agent)
		runNextUpdate(t, updates, "replaced workspace ACP connection test")
		state := w.aiAgents.tests[agent.ID]
		if state.running || state.info != nil || !strings.Contains(state.errText, gitx.ErrWorkspaceChanged.Error()) {
			t.Fatal("ACP connection test used a replaced trusted directory or left the test running")
		}
	})
	t.Run("canceled workspace finishes the test", func(t *testing.T) {
		w.trust.cancel()
		agent := aiProxyFixtureAgent(t, ws.Root(), "system")
		w.startAITestConnection(agent)
		runNextUpdate(t, updates, "canceled ACP connection test")
		state := w.aiAgents.tests[agent.ID]
		if state.running || state.info != nil || !strings.Contains(state.errText, context.Canceled.Error()) {
			t.Fatal("ACP connection test did not finish after workspace cancellation")
		}
	})
}

func TestAIServiceProxyOnNextLaunch(t *testing.T) {
	proxy := newAIProxyFixtureService(t)
	ws := agents.Workspace{Root: t.TempDir()}
	w := New(Options{Proxy: proxy, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	svc := w.aiService()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	open := func(mode string) agents.ChatInfo {
		t.Helper()
		chat, err := svc.Open(ctx, aiProxyFixtureAgent(t, ws.Root, mode), ws)
		if err != nil {
			t.Fatal(err)
		}
		return chat
	}
	first := open("system")
	current := proxy.Current()
	current.Config.Mode = settings.ProxyModeDirect
	if _, err := proxy.Save(t.Context(), netproxy.Draft{BaseRevision: current.Revision, Config: current.Config}); err != nil {
		t.Fatal(err)
	}
	reused := open("system")
	if reused.Agent.AgentInfo.Version != first.Agent.AgentInfo.Version || reused.SessionID == first.SessionID {
		t.Fatal("proxy settings changed the running ACP process")
	}
	svc.ResetAgent(first.AgentID)
	fresh := open("direct")
	if fresh.Agent.AgentInfo.Version == first.Agent.AgentInfo.Version {
		t.Fatal("ACP agent reset did not start a new process")
	}
}

func newAIProxyFixtureService(t *testing.T) *netproxy.Service {
	t.Helper()
	proxy, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	return proxy
}

func aiProxyFixtureAgent(t *testing.T, dir, mode string) agents.Agent {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://" + url.UserPassword("fixture-probe", aiProxyPassword).String() + "@proxy.test:7894"
	return agents.Agent{ID: "proxy-fixture", Status: agents.Ready, Launch: agents.LaunchCommand{
		Command: executable,
		Args:    []string{"-test.run=^TestAITestConnectionProxyEnvironment$"},
		Env:     []string{aiProxyFixtureDir + "=" + dir, aiProxyFixtureMode + "=" + mode, "HTTP_PROXY=" + endpoint, "GORACE=atexit_sleep_ms=0"},
	}}
}

func runAIProxyFixture(t *testing.T) {
	t.Helper()
	wantDir, wantErr := os.Stat(os.Getenv(aiProxyFixtureDir))
	gotDir, gotErr := os.Stat(".")
	if wantErr != nil || gotErr != nil || !os.SameFile(wantDir, gotDir) {
		t.Fatal("unexpected ACP fixture working directory")
	}
	proxy, hasProxy := os.LookupEnv("http_proxy")
	bypass, hasBypass := os.LookupEnv("no_proxy")
	if os.Getenv(aiProxyFixtureMode) == "direct" {
		if hasProxy || hasBypass {
			t.Fatal("ACP fixture inherited a proxy in direct mode")
		}
	} else if !hasProxy || !strings.Contains(proxy, "proxy.test:7894") || !slices.Contains(strings.Split(bypass, ","), "127.0.0.0/8") {
		t.Fatal("ACP fixture did not receive the effective proxy environment")
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for session := 0; ; {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := decoder.Decode(&request); err == io.EOF {
			return
		} else if err != nil {
			t.Fatal(err)
		}
		var result any
		switch request.Method {
		case "initialize":
			result = acp.AgentInfo{
				ProtocolVersion: 1,
				AgentInfo:       &acp.ClientInfo{Name: "proxy fixture", Title: "login " + aiProxyPassword, Version: strconv.Itoa(os.Getpid())},
				AuthMethods:     []acp.AuthMethod{{ID: "method-id", Name: "use " + proxy}},
			}
		case "session/new":
			session++
			result = map[string]string{"sessionId": strconv.Itoa(session)}
		default:
			t.Fatal("unexpected ACP fixture request")
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}
}
