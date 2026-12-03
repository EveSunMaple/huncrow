package cli

import (
	"errors"
	"path/filepath"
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
}

func TestParseWindowsWSL(t *testing.T) {
	wd := t.TempDir()
	writeCLIFile(t, wd, "main.go")
	req, err := parse("windows", []string{"--wsl", "Ubuntu", "--goto", "main.go:12:3"}, wd)
	want := Target{Path: filepath.Join(wd, "main.go"), Line: 12, Column: 3}
	if err != nil || len(req.Files) != 1 || req.Files[0] != want {
		t.Fatalf("parse(windows, --wsl Ubuntu --goto main.go:12:3) = %+v, %v, want file %+v", req, err, want)
	}

	_, err = parse("windows", []string{"--wsl"}, wd)
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Arg != "--wsl" || usage.Error() != "--wsl requires a distribution name" {
		t.Fatalf("parse(windows, --wsl) error = %v, want UsageError(--wsl requires a distribution name)", err)
	}
}

func TestParseWSLOnlyOnWindows(t *testing.T) {
	wd := t.TempDir()
	for _, goos := range []string{"darwin", "linux"} {
		for _, args := range [][]string{{"--wsl", "Ubuntu", "/home/user/project"}, {"--wsl"}} {
			_, err := parse(goos, args, wd)
			var usage *UsageError
			if !errors.As(err, &usage) || usage.Arg != "--wsl" || usage.Error() != "--wsl is only available on Windows" {
				t.Errorf("parse(%s, %q) error = %v, want UsageError(--wsl is only available on Windows)", goos, args, err)
			}
		}
	}
}
