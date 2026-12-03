package wsl

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testProxyURL = "http://u%40example:p%24%26%20%27%28%29@proxy.example:8080"

func TestProxyEnvironmentCommand(t *testing.T) {
	base := []string{
		`=C:=C:\work`, "Path=base-path", "KEEP=base", "WSLENV=STALE/u",
		"wSLEnv=KEEP/pl:Http_Proxy/p:HUNCROW_WSL_https_PROXY/l:SECOND/w:No_Proxy/w",
		"hTtP_PrOxY=inherited", "HTTPS_PROXY=inherited", "ALL_PROXY=inherited", "no_proxy=inherited",
		"huncrow_WSL_http_proxy=inherited", "HUNCROW_WSL_NO_PROXY=inherited",
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	guestArgs := []string{"--format=%(objectname)", `a b & "'$`, "", "λ"}
	guest := slices.Concat([]string{exe}, guestArgs)
	for _, tc := range proxyCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			e := ProxyEnvironment{Base: slices.Clone(base), Effective: slices.Clone(tc.effective), Mode: tc.mode}
			env, argv := e.Command(guest)
			wantHost := slices.Concat(base[:3], tc.bridges, []string{"WSLENV=KEEP/pl:SECOND/w" + tc.forward})
			if !slices.Equal(env, wantHost) {
				t.Fatal("unexpected host environment or WSLENV forwarding")
			}
			if len(argv) != 4+len(guest) || argv[0] != "sh" || argv[1] != "-c" || argv[3] != "_" || !slices.Equal(argv[4:], guest) {
				t.Fatal("guest command changed")
			}
			if strings.Contains(strings.Join(argv, " "), testProxyURL) || strings.Contains(argv[2], "p%24%26%20%27%28%29") {
				t.Fatal("guest argv contains proxy credentials")
			}
			if runtime.GOOS != "windows" {
				checkProxyGuest(t, argv, tc)
			}
			env[0], argv[len(argv)-1] = "changed", "changed"
			if !slices.Equal(e.Base, base) || !slices.Equal(e.Effective, tc.effective) || !slices.Equal(guest[1:], guestArgs) {
				t.Fatal("Command modified or aliased an input")
			}
		})
	}
}

type proxyCommandCase struct {
	name, mode, forward string
	effective, bridges  []string
	guestExtra, want    []string
}

func proxyCommandCases() []proxyCommandCase {
	unchangedProxies := []string{
		"http_proxy=lower-http", "HTTP_PROXY=upper-http", "https_proxy=lower-https", "HTTPS_PROXY=upper-https",
		"all_proxy=lower-all", "ALL_PROXY=upper-all",
	}
	bypassAll := slices.Concat(unchangedProxies, []string{"no_proxy=*", "NO_PROXY=*"})
	return []proxyCommandCase{
		{
			name: "direct", mode: "direct",
			effective:  []string{"http_proxy=" + testProxyURL, "no_proxy=app.example"},
			guestExtra: []string{"HUNCROW_WSL_HTTPS_PROXY=stale", "HUNCROW_WSL_NO_PROXY=stale"},
		},
		{
			name: "HTTP replacement", mode: "http",
			effective: []string{"HTTPS_PROXY=" + testProxyURL, "http_proxy=" + testProxyURL, "All_Proxy=" + testProxyURL, "NO_PROXY=app.example", "KEEP=effective"},
			bridges: []string{
				"HUNCROW_WSL_HTTP_PROXY=" + testProxyURL, "HUNCROW_WSL_HTTPS_PROXY=" + testProxyURL,
				"HUNCROW_WSL_ALL_PROXY=" + testProxyURL, "HUNCROW_WSL_NO_PROXY=app.example",
			},
			forward: ":HUNCROW_WSL_HTTP_PROXY/u:HUNCROW_WSL_HTTPS_PROXY/u:HUNCROW_WSL_ALL_PROXY/u:HUNCROW_WSL_NO_PROXY/u",
			want: []string{
				"http_proxy=" + testProxyURL, "HTTP_PROXY=" + testProxyURL, "https_proxy=" + testProxyURL, "HTTPS_PROXY=" + testProxyURL,
				"all_proxy=" + testProxyURL, "ALL_PROXY=" + testProxyURL, "no_proxy=app.example", "NO_PROXY=app.example",
			},
		},
		{
			name: "system partial override", mode: "system",
			effective:  []string{"https_proxy=old", "hTtPs_PrOxY=" + testProxyURL, "No_Proxy=app.example"},
			bridges:    []string{"HUNCROW_WSL_HTTPS_PROXY=" + testProxyURL, "HUNCROW_WSL_NO_PROXY=app.example"},
			forward:    ":HUNCROW_WSL_HTTPS_PROXY/u:HUNCROW_WSL_NO_PROXY/u",
			guestExtra: []string{"HUNCROW_WSL_HTTP_PROXY=stale", "HUNCROW_WSL_ALL_PROXY=stale"},
			want: []string{
				"http_proxy=lower-http", "HTTP_PROXY=upper-http", "https_proxy=" + testProxyURL, "HTTPS_PROXY=" + testProxyURL,
				"all_proxy=lower-all", "ALL_PROXY=upper-all",
				"no_proxy=lower.example,::1,app.example", "NO_PROXY=lower.example,::1,app.example",
			},
		},
		{
			name: "system bypass ignores shadowed wildcard", mode: "system",
			effective:  []string{"no_proxy=app.example"},
			bridges:    []string{"HUNCROW_WSL_NO_PROXY=app.example"},
			forward:    ":HUNCROW_WSL_NO_PROXY/u",
			guestExtra: []string{"NO_PROXY=upper.example,*"},
			want: slices.Concat(unchangedProxies, []string{
				"no_proxy=lower.example,::1,app.example", "NO_PROXY=lower.example,::1,app.example",
			}),
		},
		{
			name: "system bypass falls back to uppercase", mode: "system",
			effective:  []string{"no_proxy=app.example"},
			bridges:    []string{"HUNCROW_WSL_NO_PROXY=app.example"},
			forward:    ":HUNCROW_WSL_NO_PROXY/u",
			guestExtra: []string{"no_proxy=", "NO_PROXY=upper.example,*"},
			want:       bypassAll,
		},
		{
			name: "system bypass preserves lowercase wildcard", mode: "system",
			effective:  []string{"no_proxy=app.example"},
			bridges:    []string{"HUNCROW_WSL_NO_PROXY=app.example"},
			forward:    ":HUNCROW_WSL_NO_PROXY/u",
			guestExtra: []string{"no_proxy=*"},
			want:       bypassAll,
		},
		{
			name: "system bypass preserves application wildcard", mode: "system",
			effective: []string{"no_proxy=*"},
			bridges:   []string{"HUNCROW_WSL_NO_PROXY=*"},
			forward:   ":HUNCROW_WSL_NO_PROXY/u",
			want:      bypassAll,
		},
	}
}

func checkProxyGuest(t *testing.T, argv []string, tc proxyCommandCase) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const input = "line 1\nline 2\x00"
	guestEnv := []string{
		"HUNCROW_TEST_WSL_HELPER=proxy-guest", "GORACE=atexit_sleep_ms=0", "bypass=keep",
		"http_proxy=lower-http", "HTTP_PROXY=upper-http", "https_proxy=lower-https", "HTTPS_PROXY=upper-https",
		"all_proxy=lower-all", "ALL_PROXY=upper-all", "no_proxy=lower.example,::1", "NO_PROXY=upper.example,10.0.0.0/8",
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", argv[1:]...)
	cmd.Dir = dir
	cmd.Env = slices.Concat(guestEnv, tc.guestExtra, tc.bridges)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run fixed guest wrapper: %v", err)
	}
	var state proxyGuestState
	if err := json.Unmarshal(out, &state); err != nil {
		t.Fatal(err)
	}
	if state.Directory != dir || !slices.Equal(state.Argv, argv[5:]) || state.Stdin != input || !slices.Contains(state.Env, "bypass=keep") {
		t.Fatal("guest wrapper changed working directory, arguments, stdin, or an unrelated variable")
	}
	var got []string
	for _, entry := range state.Env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			got = append(got, entry)
		default:
			if strings.HasPrefix(key, "HUNCROW_WSL_") {
				t.Fatalf("guest retained bridge variable %s", key)
			}
		}
	}
	want := slices.Clone(tc.want)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatal("incorrect guest proxy policy")
	}
}

type proxyGuestState struct {
	Argv, Env        []string
	Directory, Stdin string
}

func runProxyGuestHelper() int {
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	state := proxyGuestState{Argv: os.Args[1:], Env: os.Environ(), Directory: dir, Stdin: string(stdin)}
	if err := json.NewEncoder(os.Stdout).Encode(state); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
