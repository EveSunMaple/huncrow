package app

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/internal/wsl"
)

func TestTerminalWSLProxyEnvironment(t *testing.T) {
	const password = terminalWSLTestSecret("fixture p@ss$&")
	proxy := newTerminalTestProxy(t, password)
	root := t.TempDir()
	writeWorkspaceSettings(t, root, `{"terminal.integrated.env.windows":{
		"BASH_ENV":"workspace-startup", "OVERRIDE":"project", "SHELL":"project-shell",
		"WSLENV":"KEEP/u:LINUX_ONLY/w:http_proxy/p:HUNCROW_WSL_HTTP_PROXY/l"
	}}`)
	const windowsWSL = `C:\Windows\System32\wsl.exe`
	for _, tc := range []struct {
		name, mode string
		shell      termsvc.Shell
		trusted    bool
	}{
		{"default direct", settings.ProxyModeDirect, termsvc.Shell{ID: "wsl", Path: windowsWSL}, false},
		{"named authenticated HTTP", settings.ProxyModeHTTP, termsvc.Shell{ID: "wsl:Ubuntu", Path: windowsWSL, Args: wsl.CommandArgs("Ubuntu", "/guest/work dir")}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var secret []byte
			var endpoint string
			if tc.mode == settings.ProxyModeHTTP {
				secret = []byte(password)
				endpoint = "http://" + url.UserPassword("fixture", string(password)).String() + "@127.0.0.1:7894"
			}
			saveTerminalTestProxy(t, proxy, tc.mode, true, secret)
			project, ignored, err := readTerminalWorkspaceEnv(root, "windows", tc.trusted)
			if err != nil || ignored == tc.trusted {
				t.Fatalf("terminal workspace environment trust mismatch: ignored=%t, %v", ignored, err)
			}
			env := terminalEnvironment{
				dir: `\\wsl.localhost\Ubuntu\guest\work dir`, goos: "windows", version: "fixture-version",
				inherited: []string{
					"HtTp_PrOxY=http://inherited.invalid", "HuNcRoW_WsL_HtTp_PrOxY=old-bridge", "HuNcRoW_WsL_No_PrOxY=old-bypass",
					"wSlEnV=KEEP/u:LINUX_ONLY/w:HtTp_PrOxY/u:HuNcRoW_WsL_HtTp_PrOxY/p",
				},
				user:    map[string]string{"OVERRIDE": "user", "https_proxy": "https://user.invalid"},
				project: project, proxy: proxy.Current(),
			}
			base := slices.Concat(env.inherited, []string{"KEEP=retained", "LINUX_ONLY=host-value"})
			env.inherited = append(env.inherited, "Override=old-host")
			launch, err := env.prepare(t.Context(), tc.shell, base)
			if err != nil {
				t.Fatal(err)
			}
			index := len(tc.shell.Args) + 2
			wantPrefix := slices.Concat([]string{windowsWSL}, tc.shell.Args, []string{"-e"})
			if len(launch.command) <= index || !slices.Equal(launch.command[:index], wantPrefix) {
				t.Fatal("WSL bridge changed the native launcher, distro, or cwd arguments")
			}
			argv := strings.Join(launch.command, " ")
			if strings.Contains(argv, string(password)) || strings.Contains(argv, url.User(string(password)).String()) || strings.Contains(argv, "127.0.0.1") {
				t.Fatal("WSL terminal arguments contain a proxy endpoint or credential")
			}
			guest := terminalWSLForwardedEnv(t, launch.env, endpoint)
			if runtime.GOOS != "windows" {
				checkTerminalWSLGuest(t, launch.command[index:], guest, endpoint, tc.trusted)
			}
		})
	}
}

func terminalWSLForwardedEnv(t *testing.T, host []string, endpoint string) []string {
	t.Helper()
	if !slices.Contains(host, "HtTp_PrOxY=") || !slices.Contains(host, "HuNcRoW_WsL_HtTp_PrOxY="+endpoint) {
		t.Fatal("MyGo merge could revive the old host proxy or bridge")
	}
	// WSL's UtilParseWslEnv reads the raw Windows environment by exact name.
	values := make(map[string]string, len(host))
	for _, entry := range host {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	forward := values["WSLENV"]
	if forward == "" || forward != values["wSlEnV"] || !strings.Contains(forward, "KEEP/u:LINUX_ONLY/w") ||
		!slices.Contains(strings.Split(forward, ":"), "Override") {
		t.Fatal("WSLENV failed to replace the host spelling or preserve unrelated flags")
	}
	var guest []string
	for item := range strings.SplitSeq(forward, ":") {
		name, flags, _ := strings.Cut(item, "/")
		key := strings.ToUpper(name)
		switch key {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			t.Fatal("legacy proxy entry was forwarded directly")
		}
		if strings.HasPrefix(key, "HUNCROW_WSL_") && (endpoint == "" || name != key || flags != "u") {
			t.Fatal("unexpected WSL proxy bridge direction or name")
		}
		if !strings.Contains(flags, "w") {
			value, ok := values[name]
			if !ok {
				t.Fatalf("WSLENV points to an absent exact host key %q", name)
			}
			guest = append(guest, name+"="+value)
		}
	}
	return guest
}

func checkTerminalWSLGuest(t *testing.T, command, env []string, endpoint string, trusted bool) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(root, "guest login shell")
	if err := os.WriteFile(shell, []byte(wslTerminalFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	project, bashEnv := "user", ""
	if trusted {
		project, bashEnv = "project", "workspace-startup"
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", command[1:]...)
	cmd.Dir = root
	cmd.Env = slices.Concat([]string{
		"PATH=/usr/bin:/bin", "EXPECT_CWD=" + root, "EXPECT_PROXY=" + endpoint,
		"EXPECT_OVERRIDE=" + project, "EXPECT_BASH_ENV=" + bashEnv,
		"HTTP_PROXY=guest-preexisting", "https_proxy=guest-preexisting", "ALL_PROXY=guest-preexisting", "no_proxy=guest-bypass",
	}, env, []string{"SHELL=" + shell}) // WSL init sets the selected user's SHELL after forwarding.
	cmd.Stdin = strings.NewReader("input to guest\n")
	out, err := cmd.Output()
	if err != nil || string(out) != "fixture ok\n" {
		t.Fatalf("WSL guest proxy/login fixture failed: %v", err)
	}
}

const wslTerminalFixture = `#!/bin/sh
[ "$#" -eq 1 ] && [ "$1" = -l ] || exit 11
[ "$(pwd)" = "$EXPECT_CWD" ] || exit 12
[ "$KEEP" = retained ] && [ "$Override" = "$EXPECT_OVERRIDE" ] && [ "${BASH_ENV-}" = "$EXPECT_BASH_ENV" ] || exit 13
[ "$TERM_PROGRAM" = huncrow ] && [ "$TERM_PROGRAM_VERSION" = fixture-version ] && [ -z "${LINUX_ONLY+x}" ] || exit 14
[ -z "${HUNCROW_WSL_HTTP_PROXY+x}${HUNCROW_WSL_HTTPS_PROXY+x}${HUNCROW_WSL_ALL_PROXY+x}${HUNCROW_WSL_NO_PROXY+x}" ] || exit 15
if [ -n "$EXPECT_PROXY" ]; then
    for endpoint in "$http_proxy" "$HTTP_PROXY" "$https_proxy" "$HTTPS_PROXY" "$all_proxy" "$ALL_PROXY"; do
        [ "$endpoint" = "$EXPECT_PROXY" ] || exit 16
    done
    [ "$no_proxy" = "$NO_PROXY" ] || exit 17
    case ",$no_proxy," in *,skip.invalid,*) ;; *) exit 18 ;; esac
else
    [ -z "${http_proxy+x}${HTTP_PROXY+x}${https_proxy+x}${HTTPS_PROXY+x}${all_proxy+x}${ALL_PROXY+x}${no_proxy+x}${NO_PROXY+x}" ] || exit 19
fi
IFS= read -r line && [ "$line" = 'input to guest' ] || exit 20
printf 'fixture ok\n'
`

type terminalWSLTestSecret string

func (s terminalWSLTestSecret) Get(string) ([]byte, error) { return []byte(s), nil }
func (terminalWSLTestSecret) Set(string, []byte) error     { return nil }
func (terminalWSLTestSecret) Delete(string) error          { return nil }
