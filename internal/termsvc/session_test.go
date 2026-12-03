package termsvc

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultDetectedShell(t *testing.T) {
	const bash = "/opt/Local Shells/bin/bash"
	const cmd = `C:\Windows\System32\cmd.exe`
	p := detectFixture{
		shellsFile: "/bin/zsh\n/bin/bash\n",
		files:      []string{bash, "/bin/zsh", "/bin/bash", cmd},
	}.probe()
	unixEnv := []string{"SHELL=" + bash}
	windowsEnv := []string{"ComSpec=" + cmd}
	wantBash := Shell{ID: "bash", Name: "bash", Path: bash, Args: []string{"-l"}}
	wantCmd := Shell{ID: "cmd", Name: "Command Prompt", Path: cmd}
	for _, tc := range []struct {
		name, goos, setting string
		env                 []string
		want                Shell
	}{
		{"ID", "darwin", "zsh", unixEnv, Shell{ID: "zsh", Name: "zsh", Path: "/bin/zsh", Args: []string{"-l"}}},
		{"path with spaces", "darwin", bash, unixEnv, wantBash},
		{"empty", "darwin", "", unixEnv, wantBash},
		{"Windows ID", "windows", "CMD", windowsEnv, wantCmd},
		{"Windows path", "windows", `c:\windows\SYSTEM32\CMD.EXE`, windowsEnv, wantCmd},
		{"case sensitive on Unix", "darwin", "BASH", unixEnv, Shell{ID: "custom", Name: "BASH", Path: "BASH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkDefaultShell(t, p.defaultShell(tc.goos, tc.setting, tc.env), tc.want)
		})
	}
}

func TestDefaultCustomShell(t *testing.T) {
	const unixPath = "/opt/Local Shells/shell.bin"
	const windowsPath = `C:\Program Files\Alt Shell\alt.exe`
	const unmatched = `/opt/bin/alt --title "unfinished`
	p := detectFixture{onPath: map[string]string{
		"shell":   unixPath,
		"alt.exe": windowsPath,
		"local":   "./bin/local",
		"./local": "/opt/bin/local",
	}}.probe()
	for _, tc := range []struct {
		name, goos, setting string
		wantName, wantPath  string
		wantArgs            []string
	}{
		{"Unix quoting", "linux", `"/opt/Local Shells/shell.bin" --label "My Shell" "" "one"" two"three $HOME`,
			"shell", unixPath, []string{"--label", "My Shell", "", "one twothree", "$HOME"}},
		{"Windows quoting", "windows", `"C:\Program Files\Alt Shell\alt.exe" /D "C:\User Files\" ""`,
			"alt", windowsPath, []string{"/D", `C:\User Files\`, ""}},
		{"Unix PATH", "linux", "shell --login", "shell", unixPath, []string{"--login"}},
		{"Windows PATH", "windows", "alt.exe /D", "alt", windowsPath, []string{"/D"}},
		{"unknown executable", "linux", "unknown", "unknown", "unknown", nil},
		{"relative PATH result", "linux", "local", "local", "local", nil},
		{"explicit relative path", "linux", "./local", "local", "/opt/bin/local", nil},
		{"missing relative path", "linux", "./missing", "missing", "./missing", nil},
		{"unmatched quote", "linux", unmatched, `alt --title "unfinished`, unmatched, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := Shell{ID: "custom", Name: tc.wantName, Path: tc.wantPath, Args: tc.wantArgs}
			checkDefaultShell(t, p.defaultShell(tc.goos, tc.setting, nil), want)
		})
	}
}

func TestDefaultNativeRelativeShell(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	const name = "local-shell.exe"
	if err := os.WriteFile(name, nil, 0700); err != nil {
		t.Fatal(err)
	}
	want := Shell{ID: "custom", Name: "local-shell", Path: filepath.Join(dir, name)}
	checkDefaultShell(t, Default("./"+name, nil), want)
}

func TestDefaultFallback(t *testing.T) {
	p := detectFixture{}.probe()
	checkDefaultShell(t, p.defaultShell("linux", "", nil), Shell{ID: "sh", Name: "sh", Path: "/bin/sh"})
	checkDefaultShell(t, p.defaultShell("windows", "", nil), Shell{ID: "cmd", Name: "Command Prompt", Path: "cmd.exe"})
}

func checkDefaultShell(t *testing.T, got, want Shell) {
	t.Helper()
	if got.ID != want.ID || got.Name != want.Name || got.Path != want.Path || !slices.Equal(got.Args, want.Args) {
		t.Fatalf("default shell = %#v, want %#v", got, want)
	}
}

func TestSessionEnvUnix(t *testing.T) {
	base := []string{
		"TERM=dumb", "TERM=vt100", "COLORTERM=8bit", "TERM_PROGRAM=Terminal",
		"TERM_PROGRAM_VERSION=old", "PWD=/old", "TERM_SESSION_ID=session",
		"ITERM_SESSION_ID=iterm", "VSCODE_PID=42", "VSCODE_IPC_HOOK_CLI=/tmp/socket",
		"ELECTRON_RUN_AS_NODE=1", "term_session_id=lower", "vscode_pid=lower", "term=lower",
		"HOME=/home/user", "HOME=/home/active", "LANG=C", "LC_ALL=POSIX",
	}
	original := slices.Clone(base)
	got := sessionEnv("darwin", base, "/new dir/a=b", "1.2.3")
	checkSessionEnv(t, got, []string{
		"TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=huncrow",
		"TERM_PROGRAM_VERSION=1.2.3", "PWD=/new dir/a=b", "LANG=en_US.UTF-8",
		"term_session_id=lower", "vscode_pid=lower", "term=lower",
		"HOME=/home/user", "HOME=/home/active", "LC_ALL=POSIX",
	})
	got[0] = "changed"
	if !slices.Equal(base, original) {
		t.Fatalf("base was modified: %q, want %q", base, original)
	}
}

func TestSessionEnvLocales(t *testing.T) {
	for _, tc := range []struct {
		name string
		base []string
		want string
	}{
		{"missing", nil, "LANG=en_US.UTF-8"},
		{"empty values", []string{"LANG=", "LC_ALL="}, "LANG=en_US.UTF-8"},
		{"POSIX LANG", []string{"LANG=POSIX", "LC_ALL=C"}, "LANG=en_US.UTF-8"},
		{"UTF-8 LANG", []string{"LANG=C.UTF-8", "LC_ALL=C"}, "LANG=C.UTF-8"},
		{"LC_ALL prevents setting LANG", []string{"LC_ALL=zh_CN.UTF-8"}, ""},
		{"LC_ALL prevents replacing LANG", []string{"LANG=C", "LC_ALL=zh_CN.UTF-8"}, "LANG=C"},
		{"last LANG takes precedence", []string{"LANG=zh_CN.UTF-8", "LANG=C"}, "LANG=en_US.UTF-8"},
		{"last LC_ALL takes precedence", []string{"LANG=C", "LC_ALL=C", "LC_ALL=zh_CN.UTF-8"}, "LANG=C"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := sessionEnv("linux", tc.base, "/cwd", "")
			index := slices.IndexFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "LANG=") })
			got := ""
			if index >= 0 {
				got = env[index]
			}
			if got != tc.want {
				t.Fatalf("LANG entry = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionEnvWindows(t *testing.T) {
	base := []string{
		"Term=old", "COLORTERM=old", "term_program=old", "Term_Program_Version=old", "pwd=old",
		"term_session_id=session", "iTerm_Session_ID=iterm", "VSCode_PID=42", "vscode_ipc_hook_cli=pipe",
		"Electron_Run_As_Node=1", "Path=first", "PATH=last", "UserName=user",
		"LANG=C", "LC_ALL=POSIX", `=C:=C:\first`, `=c:=C:\last`, `=D:=D:\other`,
	}
	got := sessionEnv("windows", base, `D:\New Path`, "1.2.3")
	checkSessionEnv(t, got, []string{
		"TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=huncrow",
		"TERM_PROGRAM_VERSION=1.2.3", `PWD=D:\New Path`,
		"PATH=last", "UserName=user", "LANG=C", "LC_ALL=POSIX", `=c:=C:\last`, `=D:=D:\other`,
	})
}

func TestSessionEnvLayers(t *testing.T) {
	for _, tc := range []struct {
		goos, cwd  string
		base, want []string
		layers     []map[string]string
	}{
		{
			goos: "linux", cwd: "/cwd",
			base: []string{
				"TERM=dumb", "PATH=/usr/bin", "PATH=/opt/bin", "KEEP=first", "KEEP=last", "NAME=${env:PATH}",
				"VSCODE_FROM_BASE=hidden", "ITERM_SESSION_ID=hidden", "LANG=C", "pwd=/case-sensitive",
			},
			layers: []map[string]string{
				{
					"PATH": "/intermediate", "TERM": "vt100", "PWD": "/ignored", "LANG": "fr_FR.UTF-8",
					"VSCODE_PYENV_ENV": "venv", "TERM_SESSION_ID": "allowed", "B_NEW": "second", "A-NEW": "first",
				},
				{
					"PATH": "${env:PATH}:/project", "TERM": "xterm", "A": "from later layer",
					"REFS": "${env:NAME}/${env:VSCODE_FROM_BASE}/${env:TERM}/${env:A-NEW}/${env:path}/${foo}/$HOME/${env:}",
				},
			},
			want: []string{
				"COLORTERM=truecolor", "TERM_PROGRAM=huncrow", "TERM_PROGRAM_VERSION=1.2.3", "PWD=/cwd",
				"KEEP=last", "NAME=${env:PATH}", "pwd=/case-sensitive",
				"A=from later layer", "A-NEW=first", "B_NEW=second", "LANG=fr_FR.UTF-8", "PATH=/opt/bin:/project",
				"REFS=${env:PATH}/hidden/dumb///${foo}/$HOME/${env:}", "TERM=xterm", "TERM_SESSION_ID=allowed", "VSCODE_PYENV_ENV=venv",
			},
		},
		{
			goos: "windows", cwd: `D:\cwd`,
			base: []string{"PATH=first", "Path=last", "Prøve=base", "PrØVE=last", "VSCode_PID=99", `=c:=C:\work`},
			layers: []map[string]string{
				{"pWd": "ignored", "TERM": "vt100", "term": "xterm", "path": "${env:PaTh};project"},
				{"prøve": "${env:PRØVE}", "vscode_pid": "layer", "ORIGINAL": `${env:VSCODE_PID}:${env:=C:}`},
			},
			want: []string{
				"COLORTERM=truecolor", "TERM_PROGRAM=huncrow", "TERM_PROGRAM_VERSION=1.2.3", `PWD=D:\cwd`, `=c:=C:\work`,
				`ORIGINAL=99:C:\work`, "path=last;project", "prøve=last", "term=xterm", "vscode_pid=layer",
			},
		},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			baseBefore := slices.Clone(tc.base)
			layersBefore := make([]map[string]string, len(tc.layers))
			for i, layer := range tc.layers {
				layersBefore[i] = maps.Clone(layer)
			}
			if got := sessionEnv(tc.goos, tc.base, tc.cwd, "1.2.3", tc.layers...); !slices.Equal(got, tc.want) {
				t.Fatalf("environment = %q, want %q", got, tc.want)
			}
			if !slices.Equal(tc.base, baseBefore) || !slices.EqualFunc(tc.layers, layersBefore, maps.Equal) {
				t.Fatal("SessionEnv mutated base or layers")
			}
		})
	}
}

func TestSessionEnvInvalidLayerEntries(t *testing.T) {
	base := []string{"LANG=C.UTF-8", "VALUE=valid"}
	layer := map[string]string{"": "ignored", "PWD=other": "ignored", "VALUE\x00": "ignored", "VALUE": "invalid\x00value"}
	if got, want := SessionEnv(base, "/cwd", "", layer), SessionEnv(base, "/cwd", ""); !slices.Equal(got, want) {
		t.Fatalf("environment = %q, want %q", got, want)
	}
}

func checkSessionEnv(t *testing.T, got, want []string) {
	t.Helper()
	sortedGot := slices.Sorted(slices.Values(got))
	sortedWant := slices.Sorted(slices.Values(want))
	if !slices.Equal(sortedGot, sortedWant) {
		t.Fatalf("environment = %q, want %q", sortedGot, sortedWant)
	}
}

func TestTitle(t *testing.T) {
	for _, tc := range []struct {
		shell Shell
		want  string
	}{
		{Shell{ID: "pwsh", Name: "PowerShell 7", Path: `C:\PowerShell\7\pwsh.exe`}, "PowerShell 7"},
		{Shell{ID: "custom", Path: "/opt/bin/my.shell.bin"}, "my.shell"},
		{Shell{ID: "custom", Path: `C:\Program Files\Shell\My Shell.EXE`}, "My Shell"},
		{Shell{ID: "custom", Path: "/opt/bin/.myshell"}, ".myshell"},
	} {
		if got := Title(tc.shell); got != tc.want {
			t.Errorf("Title(%#v) = %q, want %q", tc.shell, got, tc.want)
		}
	}
}

func TestSettingValueRoundTrip(t *testing.T) {
	const (
		customUnix  = "/opt/bin/elvish"
		preferredSh = "/opt/bin/bash"
		systemBash  = "/bin/bash"
		systemZsh   = "/bin/zsh"
		pwsh        = `C:\Program Files\PowerShell\7\pwsh.exe`
		powershell  = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
		cmd         = `C:\Windows\System32\cmd.exe`
		gitBash     = `C:\Program Files\Git\bin\bash.exe`
		wsl         = `C:\Windows\System32\wsl.exe`
	)

	t.Run("unix", func(t *testing.T) {
		p := detectFixture{
			shellsFile: systemZsh + "\n" + systemBash + "\n",
			files:      []string{customUnix, preferredSh, systemBash, systemZsh},
		}.probe()
		for _, env := range [][]string{
			{"SHELL=" + preferredSh},
			{"SHELL=" + customUnix},
		} {
			for _, shell := range p.detect("darwin", env) {
				val := SettingValue(shell)
				if val != shell.Path {
					t.Fatalf("SettingValue(%#v) = %q, want %q", shell, val, shell.Path)
				}
				checkDefaultShell(t, p.defaultShell("darwin", val, env), shell)
			}
		}
	})

	t.Run("windows", func(t *testing.T) {
		p := detectFixture{
			files: []string{pwsh, cmd, gitBash, wsl},
			onPath: map[string]string{
				"powershell": powershell,
			},
		}.probe()
		env := []string{
			`ProgramFiles=C:\Program Files`,
			`SystemRoot=C:\Windows`,
			`ComSpec=` + cmd,
		}
		shells := p.detect("windows", env)
		if len(shells) != 5 {
			t.Fatalf("detected %d windows shells, want 5: %#v", len(shells), shells)
		}
		for _, shell := range shells {
			val := SettingValue(shell)
			wantVal := shell.Path
			if shell.ID == "wsl" {
				wantVal = "wsl"
			}
			if val != wantVal {
				t.Fatalf("SettingValue(%#v) = %q, want %q", shell, val, wantVal)
			}
			checkDefaultShell(t, p.defaultShell("windows", val, env), shell)
		}
	})
}
