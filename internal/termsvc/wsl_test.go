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

	// Explicit non-WSL shell setting is preserved even in a WSL directory.
	shell, dir = p.shellForDir("windows", "cmd", env, `\\wsl.localhost\Ubuntu\home\eazed\proj`)
	if shell.ID != "cmd" || dir != `\\wsl.localhost\Ubuntu\home\eazed\proj` {
		t.Fatalf("explicit cmd = (%+v, %q), want cmd with original dir", shell, dir)
	}
}

type testNotFoundError struct{}

func (testNotFoundError) Error() string { return "not found" }

var errTestNotFound = testNotFoundError{}
