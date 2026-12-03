package wsl

import (
	"bytes"
	"encoding/binary"
	"os"
	"slices"
	"testing"
	"unicode/utf16"
)

func TestParseAndBuildPath(t *testing.T) {
	tests := []struct {
		raw       string
		wantOK    bool
		distro    string
		linuxPath string
		rebuilt   string
	}{
		{
			raw:       `\\wsl.localhost\Ubuntu\home\eazed\proj`,
			wantOK:    true,
			distro:    "Ubuntu",
			linuxPath: "/home/eazed/proj",
			rebuilt:   `\\wsl.localhost\Ubuntu\home\eazed\proj`,
		},
		{
			raw:       `\\wsl$\Debian\var\log\`,
			wantOK:    true,
			distro:    "Debian",
			linuxPath: "/var/log",
			rebuilt:   `\\wsl.localhost\Debian\var\log`,
		},
		{
			raw:       `//WSL.LOCALHOST/Ubuntu-24.04/`,
			wantOK:    true,
			distro:    "Ubuntu-24.04",
			linuxPath: "/",
			rebuilt:   `\\wsl.localhost\Ubuntu-24.04\`,
		},
		{
			raw:       `\\wsl.localhost\Arch`,
			wantOK:    true,
			distro:    "Arch",
			linuxPath: "/",
			rebuilt:   `\\wsl.localhost\Arch\`,
		},
		{raw: `C:\Users\eazed\proj`, wantOK: false},
		{raw: `\\server\share\dir`, wantOK: false},
		{raw: `/home/eazed/proj`, wantOK: false},
		{raw: `\\wsl.localhost\`, wantOK: false},
	}

	for _, tc := range tests {
		got, ok := ParsePath(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("ParsePath(%q) ok = %v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.Distro != tc.distro || got.LinuxPath != tc.linuxPath {
			t.Errorf("ParsePath(%q) = %+v, want distro=%q linuxPath=%q", tc.raw, got, tc.distro, tc.linuxPath)
		}
		if rebuilt := WindowsPath(got.Distro, got.LinuxPath); rebuilt != tc.rebuilt {
			t.Errorf("WindowsPath(%q, %q) = %q, want %q", got.Distro, got.LinuxPath, rebuilt, tc.rebuilt)
		}
	}
}

func TestParseDistroList(t *testing.T) {
	utf8Output := "  NAME            STATE           VERSION\r\n" +
		"* Ubuntu          Running         2\r\n" +
		"  Ubuntu 22.04    Stopped         2\r\n" +
		"  Debian          Stopped         1\r\n"

	want := []Distro{
		{Name: "Ubuntu", State: "Running", Version: 2, Default: true},
		{Name: "Ubuntu 22.04", State: "Stopped", Version: 2, Default: false},
		{Name: "Debian", State: "Stopped", Version: 1, Default: false},
	}

	if got := ParseDistroList([]byte(utf8Output)); !slices.Equal(got, want) {
		t.Fatalf("ParseDistroList(UTF-8) = %#v, want %#v", got, want)
	}

	// Encode the same output as UTF-16LE with BOM (default wsl.exe encoding).
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xFE})
	for _, r := range utf16.Encode([]rune(utf8Output)) {
		_ = binary.Write(&buf, binary.LittleEndian, r)
	}
	if got := ParseDistroList(buf.Bytes()); !slices.Equal(got, want) {
		t.Fatalf("ParseDistroList(UTF-16LE) = %#v, want %#v", got, want)
	}
}

func TestCommandArgs(t *testing.T) {
	if got, want := CommandArgs("Ubuntu", "/home/eazed", "git", "status"), []string{"-d", "Ubuntu", "--cd", "/home/eazed", "-e", "git", "status"}; !slices.Equal(got, want) {
		t.Fatalf("CommandArgs = %q, want %q", got, want)
	}
	// Arguments wsl.exe would reinterpret through its default shell must
	// reach the program unchanged.
	if got, want := CommandArgs("Ubuntu", "", "git", "--format=%(objectname)", "-m", "a b"), []string{"-d", "Ubuntu", "-e", "git", "--format=%(objectname)", "-m", "a b"}; !slices.Equal(got, want) {
		t.Fatalf("CommandArgs(literal args) = %q, want %q", got, want)
	}
	if got, want := ShellCommandArgs("Ubuntu", "/work", []string{"gopls", "serve"}), []string{"-d", "Ubuntu", "--cd", "/work", "-e", "sh", "-lc", `exec "$@"`, "_", "gopls", "serve"}; !slices.Equal(got, want) {
		t.Fatalf("ShellCommandArgs = %q, want %q", got, want)
	}
}

func TestMain(m *testing.M) {
	switch os.Getenv("HUNCROW_TEST_WSL_HELPER") {
	case "1":
		os.Exit(runHelper())
	case "proxy-guest":
		os.Exit(runProxyGuestHelper())
	}
	os.Exit(m.Run())
}

// runHelper emulates wsl.exe for the distribution-list and home-directory
// queries of the tests.
func runHelper() int {
	args := os.Args[1:]
	if slices.Contains(args, "--list") {
		_, _ = os.Stdout.WriteString("  NAME      STATE           VERSION\r\n* Ubuntu    Running         2\r\n")
		return 0
	}
	if i := slices.Index(args, "-e"); i > 0 && slices.Contains(args[:i], "-d") {
		_, _ = os.Stdout.WriteString("/home/eazed\n")
		return 0
	}
	return 1
}

func TestListDistrosAndDefaultHomeHelperProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "HUNCROW_TEST_WSL_HELPER=1")
	distros, err := listDistrosWith(t.Context(), exe, env)
	if err != nil {
		t.Fatalf("listDistrosWith: %v", err)
	}
	want := []Distro{{Name: "Ubuntu", State: "Running", Version: 2, Default: true}}
	if !slices.Equal(distros, want) {
		t.Fatalf("distros = %#v, want %#v", distros, want)
	}

	home, err := defaultHomeWith(t.Context(), exe, env, "Ubuntu")
	if err != nil {
		t.Fatalf("defaultHomeWith: %v", err)
	}
	if home != "/home/eazed" {
		t.Fatalf("home = %q, want /home/eazed", home)
	}
}
