package cli

import (
	"errors"
	"testing"
)

func TestParseWSLDistro(t *testing.T) {
	targets := applyWSLDistro([]Target{
		{Path: "/home/eazed/proj"},
		{Path: "/home/eazed/proj/main.go", Line: 12, Column: 3},
		{Path: `C:\Users\eazed\local.txt`},
	}, "Ubuntu")

	if got, want := targets[0].Path, `\\wsl.localhost\Ubuntu\home\eazed\proj`; got != want {
		t.Fatalf("targets[0].Path = %q, want %q", got, want)
	}
	if got, want := targets[1].Path, `\\wsl.localhost\Ubuntu\home\eazed\proj\main.go`; got != want || targets[1].Line != 12 || targets[1].Column != 3 {
		t.Fatalf("targets[1] = %+v, want %q:12:3", targets[1], want)
	}
	if got, want := targets[2].Path, `C:\Users\eazed\local.txt`; got != want {
		t.Fatalf("targets[2].Path = %q, want %q", got, want)
	}

	_, err := Parse([]string{"--wsl"}, t.TempDir())
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Arg != "--wsl" {
		t.Fatalf("Parse(--wsl) error = %v, want UsageError(--wsl)", err)
	}
}
