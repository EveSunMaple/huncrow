package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestServerRuntimeFor(t *testing.T) {
	dir := t.TempDir()
	wslExe := filepath.Join(dir, "wsl.exe")
	if err := os.WriteFile(wslExe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + dir}
	for _, tc := range []struct {
		name, goos, root string
		env              []string
		want             serverRuntime
	}{
		{"localhost", "windows", `\\wsl.localhost\Ubuntu\home\dev`, env, serverRuntime{"Ubuntu", wslExe}},
		{"alias", "windows", `\\wsl$\Ubuntu\home\dev`, env, serverRuntime{"Ubuntu", wslExe}},
		{"local workspace", "windows", `C:\workspace`, env, serverRuntime{}},
		{"non-Windows", "linux", `\\wsl.localhost\Ubuntu\home\dev`, env, serverRuntime{}},
		{"no launcher", "windows", `\\wsl.localhost\Ubuntu\home\dev`, []string{}, serverRuntime{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := serverRuntimeFor(tc.goos, tc.root, tc.env); got != tc.want {
				t.Errorf("serverRuntimeFor(%q, %q) = %+v, want %+v", tc.goos, tc.root, got, tc.want)
			}
		})
	}
}

func TestWSLServerLookupAndCommand(t *testing.T) {
	dir := t.TempDir()
	wslExe := filepath.Join(dir, "wsl.exe")
	copyTestExecutable(t, wslExe)
	baseEnv := []string{"PATH=" + dir}
	host := serverRuntimeFor("windows", `\\wsl.localhost\Ubuntu\home\dev`, baseEnv)
	spec := ServerSpec{
		Command: []string{"jdtls", "argument with spaces", "$literal"},
		Env:     []string{"PATH=" + t.TempDir(), "JAVA_HOME=/opt/JDK 21"},
	}
	env := serverEnv(baseEnv, append(slices.Clone(spec.Env),
		fakeServerEnv+`={"ProbeMode":"wsl-lookup"}`, "GORACE=atexit_sleep_ms=0"))
	executable, err := host.lookCommand(t.Context(), env, spec.Command)
	if err != nil {
		t.Fatal(err)
	}
	if executable != "/opt/bin/jdtls" {
		t.Fatalf("WSL executable = %q, want /opt/bin/jdtls", executable)
	}
	if _, err := host.lookCommand(t.Context(), env, []string{wslExe}); err == nil || !strings.Contains(err.Error(), "not found in WSL Ubuntu") {
		t.Errorf("WSL lookup of host executable = %v, want WSL not-found error", err)
	}
	cmd, redact, err := host.prepareCommand(t.Context(), serverLaunch{
		root: `\\wsl$\ubuntu\home\dev\My Project`, executable: executable, env: env, spec: spec,
	})
	if err != nil || redact != nil {
		t.Fatalf("preparing the original WSL command: %v", err)
	}
	want := []string{wslExe, "-d", "Ubuntu", "--cd", "/home/dev/My Project", "-e", "sh", "-lc", `exec "$@"`, "_",
		"env", spec.Env[0], spec.Env[1], "/opt/bin/jdtls", "argument with spaces", "$literal"}
	if cmd.Path != wslExe || cmd.Dir != "" || !slices.Equal(cmd.Args, want) || !slices.Equal(cmd.Env, env) {
		t.Errorf("WSL command = path %q, dir %q, args %q, env %q, want args %q and env %q", cmd.Path, cmd.Dir, cmd.Args, cmd.Env, want, env)
	}
}

func runFakeWSLLookup() error {
	want := []string{"-d", "Ubuntu", "-e", "sh", "-lc", `command -v "$1"`, "_", "jdtls"}
	if !slices.Equal(os.Args[1:], want) {
		return fmt.Errorf("unexpected WSL lookup arguments %q, want %q", os.Args[1:], want)
	}
	_, err := fmt.Fprintln(os.Stdout, " /opt/bin/jdtls ")
	return err
}

func TestWSLURITranslation(t *testing.T) {
	winPath := `\\wsl.localhost\Ubuntu\home\eazed\proj\main.go`
	uri := fileURIForWSL("Ubuntu", winPath)
	if want := "file:///home/eazed/proj/main.go"; uri != want {
		t.Fatalf("fileURIForWSL = %q, want %q", uri, want)
	}

	gotPath, err := uriPathForWSL("Ubuntu", uri)
	if err != nil {
		t.Fatalf("uriPathForWSL: %v", err)
	}
	if gotPath != winPath {
		t.Fatalf("uriPathForWSL = %q, want %q", gotPath, winPath)
	}

	// Non-WSL paths inside initializeParamsFor keep processId; WSL paths set nil.
	wslParams, err := initializeParamsFor("Ubuntu", `\\wsl.localhost\Ubuntu\home\eazed\proj`,
		json.RawMessage(`{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}`))
	if err != nil {
		t.Fatalf("initializeParamsFor: %v", err)
	}
	if got, want := string(wslParams["initializationOptions"].(json.RawMessage)),
		`{"tsdk":"/home/eazed/proj/node_modules/typescript/lib"}`; got != want {
		t.Fatalf("WSL initializationOptions = %s, want %s", got, want)
	}
	if wslParams["processId"] != nil {
		t.Fatalf("WSL processId = %v, want nil", wslParams["processId"])
	}
	if got, want := wslParams["rootUri"], "file:///home/eazed/proj"; got != want {
		t.Fatalf("WSL rootUri = %v, want %q", got, want)
	}
	if folders := wslParams["workspaceFolders"].([]map[string]string); len(folders) != 1 || folders[0]["uri"] != wslParams["rootUri"] {
		t.Fatalf("WSL workspaceFolders = %v, want one folder at %v", folders, wslParams["rootUri"])
	}
}
