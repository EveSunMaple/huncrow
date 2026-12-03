//go:build unix

package format

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/wsl"
)

const wslFormatterTestFlags = "-test.run=^TestRunWSLProxyEnvironment$"
const wslFormatterTestHostEnv = "HUNCROW_FORMAT_WSL_HOST"
const wslFormatterTestFlagsEnv = "HUNCROW_FORMAT_WSL_FLAGS"
const wslFormatterTestToolEnv = "HUNCROW_WSL_TOOL"
const wslFormatterTestPhaseEnv = "HUNCROW_FORMAT_WSL_PHASE"
const wslFormatterTestInput = "first line\nnext line\n"
const wslFormatterTestOverride = "http://fixture:overlay%3Asecret@overlay.invalid"

type wslFormatterTestLaunch struct {
	Args   []string
	WSLEnv string
}

type wslFormatterTestOutput struct {
	Args, Proxy                []string
	Cwd, Input, Override, Keep string
	HasBridge                  bool
}

func TestRunWSLProxyEnvironment(t *testing.T) {
	if separator := slices.Index(os.Args, "--"); separator >= 0 && len(os.Args) >= separator+2 {
		switch os.Args[separator+1] {
		case "launcher":
			runWSLFormatterTestLauncher(t, os.Args[separator+2:])
			os.Exit(0)
		case "formatter":
			runWSLFormatterTestTool(t, os.Args[separator+2:])
			os.Exit(0)
		}
	}
	job, root, linuxCwd := setupWSLFormatterTest(t)
	var secrets formatProxySecrets
	service, err := netproxy.New(netproxy.Options{
		Path: filepath.Join(root, "settings.json"), Secrets: &secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	job.Proxy = service
	executable := job.Formatter.Command[0]
	job.Formatter.Env["PATH"] = filepath.Dir(executable) + ":/bin:/usr/bin"
	job.Formatter.Command[0] = filepath.Base(executable)
	if got, err := Look(job.Env, job.Workspace, job.Formatter); err != nil || got != executable {
		t.Fatalf("Look failed to locate guest executable: %v", err)
	}
	checkWSLFormatterLookup(t, root)

	for _, mode := range []string{settings.ProxyModeDirect, settings.ProxyModeSystem, settings.ProxyModeHTTP} {
		t.Run(mode, func(t *testing.T) {
			saveFormatterProxy(t, service, mode)
			got, err := Run(t.Context(), job)
			if err != nil {
				t.Fatal(err)
			}
			var state wslFormatterTestOutput
			if err := json.Unmarshal([]byte(got), &state); err != nil {
				t.Fatal("guest did not return environment assertions")
			}
			if state.Cwd != linuxCwd || state.Input != wslFormatterTestInput ||
				state.Override != "original formatter override" || state.Keep != "unrelated forwarding" ||
				state.HasBridge || !slices.Equal(state.Args, []string{`a b & "家"`, "another argument"}) {
				t.Fatal("guest lost its working directory, input, business arguments or environment")
			}
			capture := readWSLFormatterTestLaunch(t, root, "run")
			checkWSLFormatterLookup(t, root)
			checkWSLFormatterProxy(t, mode, state, capture)
			checkWSLFormatterTestCleanup(t)
		})
	}
	t.Run("authenticated diagnostic", func(t *testing.T) {
		saveFormatterProxy(t, service, settings.ProxyModeHTTP)
		job.Formatter.Env[wslFormatterTestPhaseEnv] = "diagnostic"
		defer delete(job.Formatter.Env, wslFormatterTestPhaseEnv)
		_, err := Run(t.Context(), job)
		var failure *RunError
		var exit *exec.ExitError
		if !errors.As(err, &failure) || !errors.As(err, &exit) || failure.ExitCode != 17 ||
			!strings.Contains(failure.Stderr, "formatter failed") {
			t.Fatal("guest lost its complete, typed failure")
		}
		checkWSLFormatterSecret(t, err.Error())
		if strings.Contains(err.Error(), "guest-secret") {
			t.Fatal("guest diagnostics leaked URL userinfo")
		}
		checkWSLFormatterTestCleanup(t)
	})
	t.Run("file input", func(t *testing.T) {
		saveFormatterProxy(t, service, settings.ProxyModeDirect)
		fileJob := job
		fileJob.Formatter = job.Formatter.Clone()
		fileJob.Formatter.Input = "file"
		fileJob.Formatter.Env[wslFormatterTestPhaseEnv] = "file"
		fileJob.Formatter.Command = append(fileJob.Formatter.Command[:4:4], "${file}")
		if got, err := Run(t.Context(), fileJob); err != nil || got != "formatted\n"+job.Text {
			t.Fatalf("guest formatter file output failed: %v", err)
		}
		checkWSLFormatterTestCleanup(t)
	})
	t.Run("leased cancellation", func(t *testing.T) {
		saveFormatterProxy(t, service, settings.ProxyModeHTTP)
		checkWSLFormatterCancel(t, job, filepath.Join(root, "tool-ready"))
	})
	t.Run("missing credential after lookup", func(t *testing.T) {
		saveFormatterProxy(t, service, settings.ProxyModeHTTP)
		secrets.Clear()
		if err := os.Remove(filepath.Join(root, "lookup.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "run.json")); err != nil {
			t.Fatal(err)
		}
		_, err := Run(t.Context(), job)
		var failure *RunError
		var diagnostic *netproxy.Error
		if !errors.As(err, &failure) || !errors.As(err, &diagnostic) || diagnostic.Kind != netproxy.KindCredentialMissing {
			t.Fatal("guest formatter did not preserve the credential preparation failure")
		}
		checkWSLFormatterLookup(t, root)
		if _, err := os.Stat(filepath.Join(root, "run.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("guest actually launched after credential failure: %v", err)
		}
		checkWSLFormatterTestCleanup(t)
	})
}

func checkWSLFormatterCancel(t *testing.T, job Job, ready string) {
	t.Helper()
	job.Formatter = job.Formatter.Clone()
	job.Formatter.Env[wslFormatterTestPhaseEnv] = "wait"
	job.Formatter.Command = append(job.Formatter.Command[:4:4], ready)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, job)
		done <- err
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("guest formatter returned before cancellation: %v", err)
		case <-ctx.Done():
			<-done
			t.Fatal("guest formatter never started")
		case <-ticker.C:
		}
	}
	cancel()
	err := <-done
	var failure *RunError
	if !errors.As(err, &failure) || !errors.Is(err, context.Canceled) || failure.Err.Error() != context.Canceled.Error() {
		t.Fatalf("guest formatter lease did not confirm cancellation cleanly: %v", err)
	}
	checkFormatterChildStopped(t, ready)
	checkWSLFormatterTestCleanup(t)
}

func setupWSLFormatterTest(t *testing.T) (Job, string, string) {
	t.Helper()
	job := formatterTestJob(t, "unused")
	linuxCwd, err := filepath.EvalSymlinks(job.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	// Simulate a Windows temporary path. The launcher maps it back for the shell.
	t.Setenv("TMPDIR", "C:/temp")
	if err := os.MkdirAll("C:/temp", 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := `#!/bin/sh
exec "$HUNCROW_FORMAT_WSL_HELPER" "$HUNCROW_FORMAT_WSL_FLAGS" -- launcher "$@"
`
	if err := os.WriteFile(filepath.Join(root, "wsl.exe"), []byte(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	job.Env = []string{
		"PATH=" + root, wslFormatterTestHostEnv + "=" + root,
		wslFormatterTestFlagsEnv + "=" + wslFormatterTestFlags, "HUNCROW_FORMAT_WSL_HELPER=" + job.Formatter.Command[0],
		"WSLENV=HUNCROW_FORMAT_WSL_KEEP/u:HTTP_PROXY/l:NO_PROXY/w",
		"HUNCROW_FORMAT_WSL_KEEP=unrelated forwarding", "HTTP_PROXY=http://host.invalid", "no_proxy=host.invalid",
		"GORACE=atexit_sleep_ms=0",
	}
	job.Workspace, job.Path = wsl.WindowsPath("Ubuntu", linuxCwd), wsl.WindowsPath("Ubuntu", linuxCwd+"/file name.txt")
	job.Text = wslFormatterTestInput
	job.Formatter.Env = map[string]string{
		"HtTp_PrOxY": wslFormatterTestOverride, "NO_PROXY": "overlay.invalid",
		"HuNcRoW_WsL_HtTp_PrOxY": "stale-bridge-marker", wslFormatterTestToolEnv: "original formatter override",
	}
	job.Formatter.Command = []string{job.Formatter.Command[0], wslFormatterTestFlags, "--", "formatter", `a b & "家"`, "another argument"}
	return job, root, linuxCwd
}

func readWSLFormatterTestLaunch(t *testing.T, root, phase string) wslFormatterTestLaunch {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, phase+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var capture wslFormatterTestLaunch
	if err := json.Unmarshal(raw, &capture); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(capture.Args, "\x00")
	checkWSLFormatterSecret(t, joined)
	if strings.Contains(joined, "overlay%3Asecret") || strings.Contains(joined, "stale-bridge-marker") {
		t.Fatal("WSL command included a formatter proxy override in argv")
	}
	return capture
}

func checkWSLFormatterLookup(t *testing.T, root string) {
	t.Helper()
	capture := readWSLFormatterTestLaunch(t, root, "lookup")
	if capture.WSLEnv != "HUNCROW_FORMAT_WSL_KEEP/u:HTTP_PROXY/l:NO_PROXY/w" ||
		!slices.Contains(capture.Args, wslLookup) {
		t.Fatal("lookup used the tool proxy bridge")
	}
}

func checkWSLFormatterProxy(t *testing.T, mode string, state wslFormatterTestOutput, capture wslFormatterTestLaunch) {
	t.Helper()
	const keep = "HUNCROW_FORMAT_WSL_KEEP/u"
	wantForward := keep
	switch mode {
	case settings.ProxyModeDirect:
		if len(state.Proxy) != 0 {
			t.Fatal("direct did not unset the guest proxies")
		}
	case settings.ProxyModeSystem:
		wantForward += ":HUNCROW_WSL_HTTP_PROXY/u:HUNCROW_WSL_NO_PROXY/u"
		if !slices.Contains(state.Proxy, "http_proxy="+wslFormatterTestOverride) ||
			!slices.Contains(state.Proxy, "https_proxy=http://guest.invalid") ||
			!slices.Contains(state.Proxy, "no_proxy=guest.invalid,overlay.invalid,skip.invalid,localhost,127.0.0.1,::1,127.0.0.0/8") {
			t.Fatal("system ignored tool overrides or replaced an unrelated guest proxy")
		}
	case settings.ProxyModeHTTP:
		wantForward += ":HUNCROW_WSL_HTTP_PROXY/u:HUNCROW_WSL_HTTPS_PROXY/u:HUNCROW_WSL_ALL_PROXY/u:HUNCROW_WSL_NO_PROXY/u"
		endpoint := "http://test%40user:test%3Apass%40word%2F%25@manual.invalid:7894"
		for _, key := range []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
			if !slices.Contains(state.Proxy, key+"="+endpoint) {
				t.Fatal("guest did not receive an authenticated proxy alias")
			}
		}
	}
	if capture.WSLEnv != wantForward || !slices.Contains(capture.Args, wslSupervise) {
		t.Fatal("WSL proxy forwarding or supervision changed")
	}
}

func checkWSLFormatterSecret(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, formatProxyPassword) || strings.Contains(text, "test%3Apass%40word%2F%25") {
		t.Fatal("WSL formatter data exposed an authentication value")
	}
}

func checkWSLFormatterTestCleanup(t *testing.T) {
	t.Helper()
	if entries, err := os.ReadDir("C:/temp"); err != nil || len(entries) != 0 {
		t.Fatalf("WSL lease or temporary formatter file was left behind: %v", err)
	}
}
