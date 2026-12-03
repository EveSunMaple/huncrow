package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

const fakeWSLProxyEnv = "HUNCROW_TEST_WSL_LSP_CAPTURE"
const fakeWSLLookupPath = "HUNCROW_TEST_WSL_LSP_EXECUTABLE"
const fakeWSLLoginPATH = "/bin:/usr/bin:/fixture-login-bin"

var fakeWSLProxyKeys = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}

type fakeWSLCapture struct{ Args, Env []string }

func runFakeWSLProxy() error {
	args := os.Args[1:]
	f, err := os.OpenFile(os.Getenv(fakeWSLProxyEnv), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(fakeWSLCapture{Args: args, Env: os.Environ()})
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if slices.Equal(args, []string{"-d", "Ubuntu", "-e", "sh", "-lc", `command -v "$1"`, "_", "fixture-lsp"}) {
		_, err := fmt.Fprintln(os.Stdout, os.Getenv(fakeWSLLookupPath))
		return err
	}
	if len(args) < 9 || !slices.Equal(args[:3], []string{"-d", "Ubuntu", "--cd"}) ||
		!slices.Equal(args[4:9], []string{"-e", "sh", "-lc", `exec "$@"`, "_"}) {
		return errors.New("unexpected WSL LSP invocation")
	}
	// Simulate environment provided by a guest login profile before executing
	// the real proxy wrapper using the local POSIX shell.
	guest := []string{"PATH=" + fakeWSLLoginPATH, "GORACE=atexit_sleep_ms=0"}
	for _, key := range fakeWSLProxyKeys {
		guest = append(guest, key+"=guest-login", strings.ToLower(key)+"=guest-login")
	}
	for entry := range strings.SplitSeq(os.Getenv("WSLENV"), ":") {
		key, flags, _ := strings.Cut(entry, "/")
		if !strings.Contains(flags, "u") {
			continue
		}
		if value, ok := os.LookupEnv(key); ok {
			guest = append(guest, key+"="+value)
		}
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c"}, args[7:]...)...)
	cmd.Dir, cmd.Env = args[3], guest
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

type fakeWSLLSP struct {
	host                                 serverRuntime
	root, guestRoot, transcript, capture string
	executable                           string
	env                                  []string
	spec                                 ServerSpec
}

func newFakeWSLLSP(t *testing.T, mode string) fakeWSLLSP {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the simulated guest uses a local POSIX shell")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	guestRoot := filepath.Join(root, "guest workspace")
	if err := os.Mkdir(guestRoot, 0700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"argument with spaces", "$literal"}
	keys := []string{"PATH", "PWD", "JAVA_HOME", "KEEP"}
	for _, key := range fakeWSLProxyKeys {
		keys = append(keys, key, strings.ToLower(key), "HUNCROW_WSL_"+key)
	}
	value, transcript := fakeServerConfig(t, fakeConfig{
		ProbeMode: mode, ProxyDiagnostics: true, EnvironmentKeys: keys, ExpectedArguments: args,
	})
	wslExe := filepath.Join(root, "wsl.exe")
	copyTestExecutable(t, wslExe)
	capture := filepath.Join(root, "wsl-argv.jsonl")
	base := []string{"PATH=" + root, fakeWSLProxyEnv + "=" + capture, fakeWSLLookupPath + "=" + executable,
		"GORACE=atexit_sleep_ms=0", "http_proxy=http://base.invalid", "KEEP=forwarded",
		"WSLENV=KEEP/u:HTTP_PROXY/u:no_proxy/w:HUNCROW_WSL_HTTP_PROXY/p"}
	return fakeWSLLSP{
		host: serverRuntime{wslDistro: "Ubuntu", wslExe: wslExe},
		root: `\\wsl$\Ubuntu` + strings.ReplaceAll(guestRoot, "/", `\`), guestRoot: guestRoot,
		transcript: transcript, capture: capture, executable: executable, env: base,
		spec: ServerSpec{Name: "fake", Languages: []string{"go"}, Command: append([]string{"fixture-lsp"}, args...),
			Env: []string{fakeServerEnv + "=" + value, "JAVA_HOME=/guest/opt/JDK 21",
				"HTTP_PROXY=http://override.invalid", "HUNCROW_WSL_HTTP_PROXY=stale-bridge"}},
	}
}

func (f fakeWSLLSP) captured(t *testing.T) []fakeWSLCapture {
	t.Helper()
	file, err := os.Open(f.capture)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var captures []fakeWSLCapture
	decoder := json.NewDecoder(file)
	for {
		var entry fakeWSLCapture
		if err := decoder.Decode(&entry); err != nil {
			if err != io.EOF {
				t.Fatal(err)
			}
			return captures
		}
		captures = append(captures, entry)
	}
}

func (f fakeWSLLSP) assertHost(t *testing.T, capture []fakeWSLCapture, wantEndpoint, wantWSLEnv string) {
	t.Helper()
	if len(capture) != 2 {
		t.Fatalf("WSL calls in the start = %d, want lookup and launch", len(capture))
	}
	lookup, launch := capture[0], capture[1]
	if wslCaptureValue(lookup.Env, "HTTP_PROXY") != "http://override.invalid" ||
		wslCaptureValue(lookup.Env, "HUNCROW_WSL_HTTP_PROXY") != "stale-bridge" ||
		wslCaptureValue(lookup.Env, "WSLENV") != "KEEP/u:HTTP_PROXY/u:no_proxy/w:HUNCROW_WSL_HTTP_PROXY/p" {
		t.Fatal("lookup changed the original environment or used the selected proxy snapshot")
	}
	if wslCaptureValue(launch.Env, "WSLENV") != wantWSLEnv ||
		wslCaptureValue(launch.Env, "HUNCROW_WSL_HTTP_PROXY") != wantEndpoint ||
		wslCaptureValue(launch.Env, "HTTP_PROXY") != "" {
		t.Fatal("WSL launch did not use the expected isolated proxy forwarding")
	}
	args := launch.Args
	if len(args) < 14 || !slices.Equal(args[:9], []string{"-d", "Ubuntu", "--cd", f.guestRoot, "-e", "sh", "-lc", `exec "$@"`, "_"}) ||
		!slices.Equal(args[9:11], []string{"sh", "-c"}) || args[13] != "env" {
		t.Fatal("WSL proxy script did not follow the original login shell and working directory")
	}
	if !slices.Equal(args[14:], append([]string{f.spec.Env[0], f.spec.Env[1], f.executable}, f.spec.Command[1:]...)) {
		t.Fatal("WSL launch put credentials or bridge assignments into the executable arguments")
	}
	joined := strings.Join(args, "\x00")
	if strings.Contains(joined, "override.invalid") || strings.Contains(joined, "stale-bridge") ||
		wantEndpoint != "" && strings.Contains(joined, wantEndpoint) || strings.Contains(joined, proxyTestPassword) {
		t.Fatal("WSL launch passed proxy data through argv")
	}
	assertProxyDiagnostic(t, joined, `exec "$@"`)
}

func wslCaptureValue(env []string, want string) string {
	for _, entry := range slices.Backward(env) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(name, want) {
			return value
		}
	}
	return ""
}

func (f fakeWSLLSP) assertGuest(t *testing.T, boot fakeEvent, wantEndpoint string) {
	t.Helper()
	env := decodeParams[map[string]string](t, boot)
	if env["PWD"] != f.guestRoot || env["PATH"] != fakeWSLLoginPATH || env["JAVA_HOME"] != "/guest/opt/JDK 21" || env["KEEP"] != "forwarded" {
		t.Fatal("the guest lost its cwd, login PATH, or unrelated environment override")
	}
	for _, key := range fakeWSLProxyKeys {
		if _, ok := env["HUNCROW_WSL_"+key]; ok {
			t.Fatalf("the guest program retained bridge %s", key)
		}
		if wantEndpoint == "" {
			_, upper := env[key]
			_, lower := env[strings.ToLower(key)]
			if upper || lower {
				t.Fatalf("direct guest policy did not unset %s", key)
			}
		}
	}
	if env["HTTP_PROXY"] != wantEndpoint || env["http_proxy"] != wantEndpoint {
		t.Fatal("guest HTTP proxy did not match the selected policy")
	}
}

func TestWSLManagerProxyProcessEnvironment(t *testing.T) {
	f := newFakeWSLLSP(t, "")
	service, _ := newProxyTestService(t)
	m := NewManager(t.TempDir(), f.env, []ServerSpec{f.spec})
	m.root, m.runtime = f.root, f.host
	m.SetProxy(service)
	cleanupManager(t, m)
	m.Open("file.go", "go", 1, "package fixture")
	managerReady(t, m)
	systemCapture := f.captured(t)
	f.assertHost(t, systemCapture, "http://override.invalid", "KEEP/u:HUNCROW_WSL_HTTP_PROXY/u:HUNCROW_WSL_NO_PROXY/u")
	boots := matchingEvents(t, f.transcript, "start")
	if len(boots) != 1 {
		t.Fatalf("manager launches = %d, want 1", len(boots))
	}
	f.assertGuest(t, boots[0], "http://override.invalid")

	saveProxyTestConfig(t, service, settings.ProxyModeDirect, "")
	if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	managerReady(t, m)
	f.assertHost(t, f.captured(t)[len(systemCapture):], "", "KEEP/u")
	boots = matchingEvents(t, f.transcript, "start")
	if len(boots) != 2 {
		t.Fatalf("manager launches = %d, want 2", len(boots))
	}
	f.assertGuest(t, boots[1], "")
}

func TestWSLProbeProxyProcessEnvironment(t *testing.T) {
	f := newFakeWSLLSP(t, "reject")
	service, _ := newProxyTestService(t)
	endpoint := saveProxyTestConfig(t, service, settings.ProxyModeHTTP, proxyTestPassword)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	env := serverEnv(f.env, f.spec.Env)
	executable, err := f.host.lookCommand(ctx, env, f.spec.Command)
	if err != nil {
		t.Fatal(err)
	}
	cmd, redact, err := f.host.prepareCommand(ctx, serverLaunch{
		root: f.root, executable: executable, env: env, spec: f.spec, proxy: service,
	})
	if err != nil {
		t.Fatal(err)
	}
	params, err := initializeParamsFor(f.host.wslDistro, f.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(cmd, nil, redact)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.probe(ctx, params, nil)
	failed := assertProbeError(t, err, ProbeRejected)
	assertProxyDiagnostic(t, failed.Error(), "initialization rejected: [redacted]")
	assertProxyDiagnostic(t, failed.Stderr, "last proxy diagnostic")
	f.assertHost(t, f.captured(t), endpoint,
		"KEEP/u:HUNCROW_WSL_HTTP_PROXY/u:HUNCROW_WSL_HTTPS_PROXY/u:HUNCROW_WSL_ALL_PROXY/u:HUNCROW_WSL_NO_PROXY/u")
	assertFakeProbeExited(t, f.transcript)
	boot := matchingEvents(t, f.transcript, "start")[0]
	f.assertGuest(t, boot, endpoint)
	guest := decodeParams[map[string]string](t, boot)
	for _, key := range []string{"HTTPS_PROXY", "ALL_PROXY"} {
		if guest[key] != endpoint || guest[strings.ToLower(key)] != endpoint {
			t.Fatalf("guest authentication did not reach both spellings of %s", key)
		}
	}
}
