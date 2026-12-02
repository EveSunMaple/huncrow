package gitx

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// runWSLTestHelper emulates wsl.exe for TestGitWSLCommandAndRevParse: it
// answers the wrapped Git commands and checks the wrapper arguments.
func runWSLTestHelper() int {
	args := os.Args[1:]
	idx := slices.Index(args, "-e")
	if idx < 0 {
		return 2
	}
	wrapper, inner := args[:idx], args[idx+1:]
	if slices.Contains(inner, "--version") {
		fmt.Print("git version 2.43.0\n")
		return 0
	}
	if slices.Contains(inner, "--show-toplevel") {
		want := []string{"-d", "Ubuntu", "--cd", "/home/eazed/proj/sub"}
		if !slices.Equal(wrapper, want) {
			fmt.Fprintln(os.Stderr, "unexpected wsl wrapper:", strings.Join(wrapper, " "))
			return 3
		}
		if len(inner) == 0 || inner[0] != "env" || !slices.Contains(inner, "GIT_TERMINAL_PROMPT=0") {
			fmt.Fprintln(os.Stderr, "unexpected inner command:", strings.Join(inner, " "))
			return 4
		}
		fmt.Print("/home/eazed/proj\n")
		return 0
	}
	return 1
}

func TestGitWSLCommandAndRevParse(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "HUNCROW_GITX_TEST_HELPER=wsl")

	g, err := detectWSLWith(t.Context(), env, exe, "Ubuntu")
	if err != nil {
		t.Fatalf("detectWSLWith: %v", err)
	}
	if g.Version != "2.43.0" || g.WSLDistro != "Ubuntu" || g.Path != "git" {
		t.Fatalf("detected git = %+v", g)
	}

	got, err := g.revParsePath(`\\wsl.localhost\Ubuntu\home\eazed\proj\sub`, "--show-toplevel")
	if err != nil {
		t.Fatalf("revParsePath: %v", err)
	}
	if want := `\\wsl.localhost\Ubuntu\home\eazed\proj`; got != want {
		t.Fatalf("revParsePath = %q, want %q", got, want)
	}

	if got, want := g.execPath(`\\wsl.localhost\Ubuntu\home\eazed\proj`), "/home/eazed/proj"; got != want {
		t.Fatalf("execPath = %q, want %q", got, want)
	}
	if got, want := g.execPath(`C:\Users\eazed`), `C:\Users\eazed`; got != want {
		t.Fatalf("execPath(non-WSL) = %q, want %q", got, want)
	}
}
