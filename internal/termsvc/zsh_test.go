package termsvc

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPrepareZshIntegration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		env    []string
		backup string
	}{
		{name: "absent"},
		{name: "present", env: []string{"ZDOTDIR=/old", "ZDOTDIR=/user config=1"}, backup: ":/user config=1"},
		{name: "explicit empty", env: []string{"ZDOTDIR="}, backup: ":"},
		{name: "stale backup", env: []string{"HUNCROW_ZDOTDIR=:/stale"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS != "windows" {
				t.Setenv("TMPDIR", t.TempDir())
			}
			base := append([]string{"TERM_PROGRAM=huncrow"}, tc.env...)
			original := slices.Clone(base)
			env, cleanup := prepareTestZsh(t, base)
			dir := envValue(runtime.GOOS, env, "ZDOTDIR")
			if dir == "" || !slices.Equal(env, []string{"TERM_PROGRAM=huncrow", "ZDOTDIR=" + dir, "HUNCROW_ZDOTDIR=" + tc.backup}) {
				t.Fatalf("integration environment = %q", env)
			}
			if !slices.Equal(base, original) {
				t.Fatalf("input environment changed to %q", base)
			}
			checkZshIntegrationModes(t, dir)
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("integration directory after cleanup: %v", err)
			}
		})
	}
}

func TestPrepareZshIntegrationCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	env, cleanup, err := PrepareZshIntegration(ctx, nil)
	if !errors.Is(err, context.Canceled) || env != nil || cleanup != nil {
		t.Fatalf("canceled preparation returned env %q, cleanup available %t, error %v", env, cleanup != nil, err)
	}
}

func prepareTestZsh(t *testing.T, base []string) ([]string, func() error) {
	t.Helper()
	env, cleanup, err := PrepareZshIntegration(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	return env, cleanup
}

func checkZshIntegrationModes(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("integration directory mode = %v", info.Mode())
	}
	info, err = os.Stat(filepath.Join(dir, ".zshenv"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("integration script mode = %v", info.Mode())
	}
}

func TestZshIntegrationReportsCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix Zsh")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("Zsh unavailable: %v", err)
	}
	for _, tc := range []struct {
		name        string
		custom      bool
		interactive bool
	}{
		{name: "custom ZDOTDIR", custom: true, interactive: true},
		{name: "default ZDOTDIR", interactive: true},
		{name: "noninteractive", custom: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testZshStartup(t, zsh, tc.custom, tc.interactive)
		})
	}
}

func testZshStartup(t *testing.T, zsh string, custom, interactive bool) {
	t.Helper()
	home := t.TempDir()
	base := []string{"HOME=" + home, "LANG=en_US.UTF-8", "TERM_PROGRAM=huncrow", "HUNCROW_ZDOTDIR=:/stale"}
	userDir, wantZDotDir := home, "unset"
	if custom {
		userDir = filepath.Join(home, "user config")
		if err := os.Mkdir(userDir, 0o700); err != nil {
			t.Fatal(err)
		}
		base = append(base, "ZDOTDIR="+userDir)
		wantZDotDir = userDir
	}
	writeZshTestFile(t, userDir, ".zshenv", `printf 'user-zshenv:%s:%d\n' "${ZDOTDIR-unset}" "${+HUNCROW_ZDOTDIR}"`)
	writeZshTestFile(t, userDir, ".zprofile", `print user-zprofile`)
	writeZshTestFile(t, userDir, ".zshrc", `print user-zshrc`)
	env, _ := prepareTestZsh(t, base)

	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(cwd, "subdir %文件 #?")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	flags := "-lc"
	if interactive {
		flags = "-lic"
	}
	cmd := exec.CommandContext(t.Context(), zsh, flags, `
cd -- "$1" || exit
for hook in ${precmd_functions[@]}; do "$hook"; done
`, "", nested)
	cmd.Dir = cwd
	cmd.Env = wrapZshTestEnv(t, env)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run Zsh: %v\n%s", err, output)
	}
	if strings.Count(string(output), "user-zshenv:"+wantZDotDir+":0\n") != 1 || strings.Count(string(output), "user-zprofile\n") != 1 {
		t.Fatalf("user startup files: %q", output)
	}
	checkZshCWDReports(t, output, cwd, nested, interactive)
}

func wrapZshTestEnv(t *testing.T, env []string) []string {
	t.Helper()
	wrapper := t.TempDir()
	// Model MyGo v0.10.0's ZDOTDIR handoff without importing its UI plugin.
	writeZshTestFile(t, wrapper, ".zshenv", `export ZDOTDIR=$MYGO_TERMINAL_ZDOTDIR
unset MYGO_TERMINAL_ZDOTDIR
source -- "$ZDOTDIR/.zshenv"
`)
	env = slices.Clone(env)
	for i, entry := range env {
		if dir, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok {
			env[i] = "ZDOTDIR=" + wrapper
			return append(env, "MYGO_TERMINAL_ZDOTDIR="+dir)
		}
	}
	t.Fatal("integration environment did not provide ZDOTDIR")
	return nil
}

func checkZshCWDReports(t *testing.T, output []byte, cwd, nested string, interactive bool) {
	t.Helper()
	reports := regexp.MustCompile(`\x1b\]7;(file://[^\x07]*)\x07`).FindAllSubmatch(output, -1)
	rcRuns := strings.Count(string(output), "user-zshrc\n")
	if !interactive {
		if rcRuns != 0 || len(reports) != 0 {
			t.Fatalf("noninteractive Zsh startup installed hooks or ran .zshrc: %q", output)
		}
		return
	}
	if rcRuns != 1 || len(reports) != 3 {
		t.Fatalf("want initial, chpwd and precmd OSC 7 reports and one .zshrc run: %q", output)
	}
	for i, want := range []string{cwd, nested, nested} {
		raw := string(reports[i][1])
		report, err := url.Parse(raw)
		if err != nil || report.Path != want || report.RawQuery != "" || report.Fragment != "" {
			t.Fatalf("OSC 7 URI %q does not encode %q: %v", raw, want, err)
		}
		if i > 0 && !strings.Contains(raw, "%20%25%E6%96%87%E4%BB%B6%20%23%3F") {
			t.Fatalf("OSC 7 URI did not escape the directory name: %q", raw)
		}
	}
}

func writeZshTestFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
