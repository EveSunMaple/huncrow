//go:build unix

package format

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func runWSLFormatterTestLauncher(t *testing.T, args []string) {
	t.Helper()
	root := os.Getenv(wslFormatterTestHostEnv)
	if len(args) < 14 || !slices.Equal(args[:3], []string{"-d", "Ubuntu", "--cd"}) ||
		!slices.Equal(args[4:9], []string{"-e", "/bin/sh", "-c", wslLogin, "_"}) || args[11] != wslSupervise {
		t.Fatal("unexpected WSL formatter startup arguments")
	}
	phase := "run"
	if slices.Contains(args, wslLookup) {
		phase = "lookup"
	}
	record, err := json.Marshal(wslFormatterTestLaunch{Args: args, WSLEnv: os.Getenv("WSLENV")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, phase+".json"), record, 0o600); err != nil {
		t.Fatal(err)
	}
	guest := slices.Clone(args[5:])
	for i, arg := range guest {
		if tail, ok := strings.CutPrefix(arg, "/mnt/c/"); ok {
			guest[i] = filepath.Join(root, "C:", tail)
		}
	}
	cmd := exec.Command(guest[0], guest[1:]...)
	cmd.Dir, cmd.Env = args[3], wslFormatterTestGuestEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		t.Fatal(err)
	}
}

func wslFormatterTestGuestEnv() []string {
	env := []string{"PATH=/bin:/usr/bin", "GORACE=atexit_sleep_ms=0",
		"HOME=" + os.Getenv(wslFormatterTestHostEnv), "https_proxy=http://guest.invalid", "no_proxy=guest.invalid"}
	for entry := range strings.SplitSeq(os.Getenv("WSLENV"), ":") {
		key, flag, _ := strings.Cut(entry, "/")
		if !strings.Contains(flag, "w") {
			if value, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+value)
			}
		}
	}
	return env
}

func runWSLFormatterTestTool(t *testing.T, args []string) {
	t.Helper()
	switch os.Getenv(wslFormatterTestPhaseEnv) {
	case "diagnostic":
		endpoint := os.Getenv("http_proxy")
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.User == nil {
			t.Fatal("guest did not receive an authenticated endpoint")
		}
		password, _ := parsed.User.Password()
		fmt.Fprintf(os.Stderr, "%s\n%s\nhttp://guest:guest-secret@guest.invalid\nformatter failed\n", endpoint, password)
		os.Exit(17)
	case "file":
		if len(args) != 1 {
			t.Fatal("invalid file-mode invocation")
		}
		input, err := os.ReadFile(args[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(args[0], append([]byte("formatted\n"), input...), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	case "wait":
		if len(args) != 1 {
			t.Fatal("invalid wait invocation")
		}
		formatterWaitChild(t, args[0])
		return
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	output := wslFormatterTestOutput{Args: args, Cwd: dir, Input: string(input),
		Override: os.Getenv(wslFormatterTestToolEnv), Keep: os.Getenv("HUNCROW_FORMAT_WSL_KEEP")}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if proxyEndpointKey(key) || strings.EqualFold(key, "NO_PROXY") {
			output.Proxy = append(output.Proxy, entry)
		}
		if strings.HasPrefix(strings.ToUpper(key), "HUNCROW_WSL_") && key != wslFormatterTestToolEnv {
			output.HasBridge = true
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(output); err != nil {
		t.Fatal(err)
	}
}
