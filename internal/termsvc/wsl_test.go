package termsvc

import (
	"slices"
	"testing"
)

func TestShellForDirWSL(t *testing.T) {
	const wslExe = `C:\Windows\System32\wsl.exe`
	p := probe{
		lookPath: func([]string, string) (string, error) { return "", errTestNotFound },
		isFile:   func(name string) bool { return name == wslExe || name == `C:\Windows\System32\cmd.exe` },
	}
	env := []string{
		`SystemRoot=C:\Windows`,
		`ComSpec=C:\Windows\System32\cmd.exe`,
	}

	// Empty setting in a WSL workspace automatically opens that distribution.
	shell, dir := p.shellForDir("windows", "", env, `\\wsl.localhost\Ubuntu\home\eazed\proj`)
	if shell.ID != "wsl:Ubuntu" || shell.Path != wslExe || dir != "" {
		t.Fatalf("auto WSL = (%+v, %q), want id=wsl:Ubuntu path=%q dir=\"\"", shell, dir, wslExe)
	}
	if want := []string{"-d", "Ubuntu", "--cd", "/home/eazed/proj"}; !slices.Equal(shell.Args, want) {
		t.Fatalf("auto WSL args = %q, want %q", shell.Args, want)
	}

	// Explicit wsl:<distro> outside that distro starts in ~.
	shell, dir = p.shellForDir("windows", "wsl:Debian", env, `C:\Users\eazed\work`)
	if shell.ID != "wsl:Debian" || shell.Name != "WSL (Debian)" || dir != "" {
		t.Fatalf("explicit WSL = (%+v, %q)", shell, dir)
	}
	if want := []string{"-d", "Debian", "--cd", "~"}; !slices.Equal(shell.Args, want) {
		t.Fatalf("explicit WSL args = %q, want %q", shell.Args, want)
	}
	// A plain wsl selection in a Windows folder keeps the native default distro and cwd.
	shell, dir = p.shellForDir("windows", "wsl", env, `C:\Users\eazed\work`)
	if shell.ID != "wsl" || shell.Path != wslExe || len(shell.Args) != 0 || dir != `C:\Users\eazed\work` {
		t.Fatalf("default WSL = (%+v, %q)", shell, dir)
	}
	// Adding arbitrary command arguments makes an explicit wrapper a custom shell.
	shell, dir = p.shellForDir("windows", wslExe+" --exec fish", env, `C:\Users\eazed\work`)
	if shell.ID != "custom" || shell.Path != wslExe || !slices.Equal(shell.Args, []string{"--exec", "fish"}) || dir != `C:\Users\eazed\work` {
		t.Fatalf("custom WSL wrapper = (%+v, %q)", shell, dir)
	}

	// Explicit non-WSL shell setting is preserved even in a WSL directory.
	shell, dir = p.shellForDir("windows", "cmd", env, `\\wsl.localhost\Ubuntu\home\eazed\proj`)
	if shell.ID != "cmd" || dir != `\\wsl.localhost\Ubuntu\home\eazed\proj` {
		t.Fatalf("explicit cmd = (%+v, %q), want cmd with original dir", shell, dir)
	}
}

func TestForwardToWSL(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  []string
		keys []string
		want []string
	}{
		{
			name: "create",
			env:  []string{`Project=C:\work:a=b`, "COLORTERM=truecolor"},
			keys: []string{"COLORTERM", "Project", "project"},
			want: []string{`Project=C:\work:a=b`, "COLORTERM=truecolor", "WSLENV=COLORTERM:Project"},
		},
		{
			name: "preserve existing entries and flags",
			env:  []string{"OTHER=unchanged", "wslenv=SomePath/p:CUSTOM/u:PATH/l", "TERM_PROGRAM=huncrow"},
			keys: []string{"somepath", "custom", "TERM_PROGRAM"},
			want: []string{"OTHER=unchanged", "wslenv=SomePath/p:CUSTOM/u:PATH/l:TERM_PROGRAM", "TERM_PROGRAM=huncrow"},
		},
		{
			name: "fill empty list and skip prohibited keys",
			env:  []string{"WSLENV=", "OK=value"},
			keys: []string{"path", "Home", "PwD", "wslenv", "", "bad:key", "bad/key", "bad=key", "bad\x00key", "OK"},
			want: []string{"WSLENV=OK", "OK=value"},
		},
		{
			name: "nothing to add",
			env:  []string{"OTHER=unchanged"},
			keys: []string{"PATH", ""},
			want: []string{"OTHER=unchanged"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backing := append(slices.Clone(tt.env), "SENTINEL=tail")
			env := backing[:len(tt.env)]
			keysBefore := slices.Clone(tt.keys)
			if got := ForwardToWSL(env, tt.keys); !slices.Equal(got, tt.want) {
				t.Fatalf("ForwardToWSL() = %q, want %q", got, tt.want)
			}
			if !slices.Equal(env, tt.env) || backing[len(env)] != "SENTINEL=tail" || !slices.Equal(tt.keys, keysBefore) {
				t.Fatalf("ForwardToWSL() changed inputs: env backing=%q keys=%q", backing, tt.keys)
			}
		})
	}
}

type testNotFoundError struct{}

func (testNotFoundError) Error() string { return "not found" }

var errTestNotFound = testNotFoundError{}
