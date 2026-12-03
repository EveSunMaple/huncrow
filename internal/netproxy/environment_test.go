package netproxy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

const childEnvironmentCheck = "check-netproxy-child-environment"

func TestProxyChildEnvironment(t *testing.T) {
	if os.Args[len(os.Args)-1] == childEnvironmentCheck {
		endpoint, err := url.Parse(os.Getenv("http_proxy"))
		if err != nil || endpoint.User == nil || endpoint.Scheme != "http" {
			t.Fatal("child did not receive the authenticated proxy")
		}
		if password, _ := endpoint.User.Password(); password != testPassword {
			t.Fatal("child could not read its proxy password")
		}
		if os.Getenv("GOPROXY") != "off" {
			t.Fatal("child environment lost a tool-specific variable")
		}
		return
	}
	t.Run("system sources priorities and non-proxy environment", testSystemChildEnvironment)
	t.Run("system with no proxy endpoints or inherited star", func(t *testing.T) {
		service := childSystemProxy(t)
		snapshot := service.Current()
		for _, base := range [][]string{nil, {"NO_PROXY=corp.test,*,other.test"}} {
			env, err := snapshot.ChildEnv(t.Context(), base, Tool)
			values := readProxyEnvironment(env)
			want := "localhost,127.0.0.1,::1,127.0.0.0/8"
			if base != nil {
				want = "*"
			}
			if err != nil || values != (proxyEnvironment{noProxy: want}) {
				t.Fatal("system set an unconfigured endpoint or did not preserve the bypass")
			}
		}
	})
	t.Run("direct removes proxy keys", func(t *testing.T) {
		service := childSystemProxy(t)
		draft := edit(service.Current())
		draft.Config.Mode = settings.ProxyModeDirect
		snapshot := saveProxy(t, service, draft)
		base := []string{`=C:=C:\work`, "PATH=tools", "GOPROXY=off"}
		for _, names := range proxyEnvKeys {
			base = append(base, names[0]+"=ignored", names[1]+"=ignored")
		}
		for _, windows := range []bool{false, true} {
			env, err := snapshot.childEnv(t.Context(), base, Tool, windows)
			if err != nil || !slices.Equal(env, base[:3]) {
				t.Fatal("direct changed unrelated keys or left stale proxy values")
			}
		}
		env, err := snapshot.ChildEnv(t.Context(), base[3:], Tool)
		if err != nil || env == nil || len(env) != 0 {
			t.Fatal("direct must provide an explicit empty environment when all entries were removed")
		}
	})
	t.Run("manual scope credential and actual subprocess", testManualChildEnvironment)
	t.Run("SOCKS5 URL and exclusive star", func(t *testing.T) {
		service := childSystemProxy(t)
		draft := edit(service.Current())
		draft.Config.Mode = settings.ProxyModeSOCKS5
		draft.Config.Host = "[2001:db8::1]"
		draft.Config.NoProxy = []string{"*"}
		snapshot := saveProxy(t, service, draft)
		env, err := snapshot.ChildEnv(t.Context(), []string{"NO_PROXY=old.test"}, Tool)
		endpoint := "socks5h://[2001:db8::1]:7894"
		if err != nil || readProxyEnvironment(env) != (proxyEnvironment{endpoint, endpoint, endpoint, "*"}) {
			t.Fatal("SOCKS child did not receive the correctly formatted URL and exclusive bypass")
		}
	})
}

func childSystemProxy(t *testing.T) *Service {
	t.Helper()
	service, err := New(Options{
		Path: filepath.Join(t.TempDir(), "settings.json"),
		Environment: func(context.Context) ([]string, error) {
			panic("child derivation read an unrelated login environment")
		},
		SystemProxy: func(*http.Request) (*url.URL, error) {
			panic("child derivation invoked the system proxy resolver")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func testSystemChildEnvironment(t *testing.T) {
	service := childSystemProxy(t)
	draft := edit(service.Current())
	draft.Config.NoProxy = []string{"CORP.test", "*.user.test", "192.0.2.0/24"}
	snapshot := saveProxy(t, service, draft)
	unrelated := []string{"PATH=tools", `=C:=C:\work`, `=D:=D:\data`, "GOPROXY=off", "npm_config_registry=private"}
	base := append(slices.Clone(unrelated),
		"http_proxy=old", "HTTP_PROXY=upper", "http_proxy=lower", "hTtP_pRoXy=mixed",
		"HTTPS_PROXY=", "hTtPs_PrOxY=mixed", "ALL_PROXY=all", "no_proxy=", "NO_PROXY=.source.test:443,CORP.test")
	before := slices.Clone(base)
	bypass := ".source.test:443,CORP.test,user.test,192.0.2.0/24,localhost,127.0.0.1,::1,127.0.0.0/8"
	for _, windows := range []bool{false, true} {
		want := slices.Clone(unrelated)
		if windows {
			want = append(want, "http_proxy=lower", "https_proxy=mixed", "all_proxy=all", "no_proxy="+bypass)
		} else {
			want = append(want, "hTtP_pRoXy=mixed", "hTtPs_PrOxY=mixed",
				"http_proxy=lower", "HTTP_PROXY=lower", "https_proxy=all", "HTTPS_PROXY=all",
				"all_proxy=all", "ALL_PROXY=all", "no_proxy="+bypass, "NO_PROXY="+bypass)
		}
		env, err := snapshot.childEnv(t.Context(), base, Tool, windows)
		if err != nil || !slices.Equal(env, want) || !slices.Equal(base, before) {
			t.Fatalf("incorrect variable precedence, alias count, preservation, or input ownership on Windows=%t", windows)
		}
	}
}

func testManualChildEnvironment(t *testing.T) {
	_, secrets, service, saved := savedProxy(t)
	base := []string{"http_proxy=http://old.test", "NO_PROXY=old.test", "GOPROXY=off"}
	before := os.Environ()
	terminal, err := saved.ChildEnv(t.Context(), base, Terminal)
	if err != nil || !slices.Equal(terminal, base) || secrets.gets != 0 {
		t.Fatal("disabled terminal scope changed an existing environment or read credentials")
	}
	terminal[0] = "mutated"
	if terminal[0] == base[0] {
		t.Fatal("terminal scope returned the base slice")
	}
	draft := edit(saved)
	draft.Config.Terminal = true
	snapshot := saveProxy(t, service, draft)
	snapshot.Config.Mode = settings.ProxyModeDirect
	terminal, err = snapshot.ChildEnv(t.Context(), base, Terminal)
	if err != nil || secrets.gets != 1 {
		t.Fatal("enabled terminal scope could not derive the frozen authenticated environment")
	}
	values := readProxyEnvironment(terminal)
	endpoint, err := url.Parse(values.http)
	if err != nil || endpoint.User == nil || endpoint.Scheme != "http" || endpoint.Host != "proxy.example:7894" {
		t.Fatal("manual mode did not provide the expected proxy endpoint")
	}
	if password, _ := endpoint.User.Password(); password != testPassword ||
		values.https != values.http || values.all != values.http || values.noProxy != "localhost,127.0.0.1,::1,127.0.0.0/8" {
		t.Fatal("manual mode lost credentials, retained old bypasses, or used inconsistent endpoints")
	}
	if runtime.GOOS == "windows" && slices.Contains(terminal, "HTTP_PROXY="+values.http) {
		t.Fatal("Windows native child received a duplicate proxy key")
	}
	if !slices.Equal(before, os.Environ()) {
		t.Fatal("application environment changed")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestProxyChildEnvironment$", "--", childEnvironmentCheck)
	cmd.Env = terminal
	if err := cmd.Run(); err != nil {
		t.Fatalf("offline child environment verification failed: %v", err)
	}
	secrets.getError = errors.New(testPassword)
	env, err := snapshot.ChildEnv(t.Context(), base, Tool)
	if env != nil {
		t.Fatal("credential failure returned a usable environment")
	}
	var diagnostic *Error
	if !errors.As(err, &diagnostic) || diagnostic.Kind != KindCredentialUnavailable {
		t.Fatal("credential failure did not return a safe diagnostic")
	}
}
