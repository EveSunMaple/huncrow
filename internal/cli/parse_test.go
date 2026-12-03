package cli

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParsePaths(t *testing.T) {
	wd := t.TempDir()
	for _, folder := range []string{"folder-a", "folder-b"} {
		if err := os.Mkdir(filepath.Join(wd, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeCLIFile(t, wd, "file-a")
	writeCLIFile(t, wd, "file-b")
	missing := filepath.FromSlash("./missing")
	tilde := filepath.FromSlash("~/file-a")
	args := []string{
		"-r", "--new-window", "folder-b", "--goto", "file-b:8:3", "folder-a", "file-a",
		filepath.FromSlash("folder-a/../folder-b"), "-g", "file-b:5", "-g", "file-a:2", missing, "missing", tilde,
	}
	req, err := Parse(args, wd)
	if err != nil {
		t.Fatal(err)
	}
	want := Request{
		Folders: []string{filepath.Join(wd, "folder-b"), filepath.Join(wd, "folder-a")},
		Files: []Target{
			{Path: filepath.Join(wd, "file-b"), Line: 8, Column: 3},
			{Path: filepath.Join(wd, "file-a")},
		},
		ReuseWindow: true,
		NewWindow:   true,
		Missing:     []string{wd + string(filepath.Separator) + missing, wd + string(filepath.Separator) + tilde},
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v, want %#v", req, want)
	}
}

func TestParseEndOfOptions(t *testing.T) {
	wd := t.TempDir()
	writeCLIFile(t, wd, "-h")
	writeCLIFile(t, wd, "-AppleExample")
	writeCLIFile(t, wd, "-psn_2_3")
	args := []string{
		"--reuse-window", "-n", "-psn_0_1", "-NSDocumentRevisionsDebugMode", "YES",
		"-AppleExample", "--", "-h", "-AppleExample", "-psn_2_3",
	}
	req, err := Parse(args, wd)
	want := Request{
		ReuseWindow: true,
		NewWindow:   true,
		Files: []Target{
			{Path: filepath.Join(wd, "-h")},
			{Path: filepath.Join(wd, "-AppleExample")},
			{Path: filepath.Join(wd, "-psn_2_3")},
		},
	}
	if err != nil || !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v, %v, want %#v", req, err, want)
	}
}

func TestParseFileURI(t *testing.T) {
	wd := t.TempDir()
	name := "中文 #100%.go"
	writeCLIFile(t, wd, name)
	file := filepath.Join(wd, name)
	uri := localFileURL(file)
	uri.Host = "localhost"
	args := []string{"--goto", uri.String() + ":8:3", "--", file}
	want := Request{Files: []Target{{Path: file, Line: 8, Column: 3}}}
	if got, err := Parse(args, wd); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse(%q) = %#v, %v, want %#v", args, got, err, want)
	}
	for _, arg := range []string{"file://", "file:///bad%xx.go", "file://remote.invalid/report.go"} {
		if _, err := Parse([]string{arg}, wd); err == nil {
			t.Errorf("Parse(%q) accepted an invalid local file URI", arg)
		}
	}
}

func localFileURL(path string) url.URL {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return url.URL{Scheme: "file", Path: path}
}

func TestParseErrors(t *testing.T) {
	wd := t.TempDir()
	for _, tc := range []struct {
		args []string
		err  error
	}{
		{[]string{"-h"}, ErrHelp},
		{[]string{"--help"}, ErrHelp},
		{[]string{"-v"}, ErrVersion},
		{[]string{"--version"}, ErrVersion},
		{[]string{"--unknown"}, &UsageError{Arg: "--unknown"}},
		{[]string{"-g"}, &UsageError{Arg: "-g"}},
		{[]string{"--goto", "-r"}, &UsageError{Arg: "--goto"}},
		{[]string{"-g", ""}, &UsageError{Arg: "-g"}},
		{[]string{""}, &UsageError{}},
	} {
		_, err := Parse(tc.args, wd)
		if want, ok := tc.err.(*UsageError); ok {
			var got *UsageError
			if !errors.As(err, &got) || got.Arg != want.Arg || !strings.Contains(err.Error(), want.Arg) {
				t.Errorf("Parse(%q) error = %v, want UsageError with Arg %q", tc.args, err, want.Arg)
			}
		} else if !errors.Is(err, tc.err) {
			t.Errorf("Parse(%q) error = %v, want %v", tc.args, err, tc.err)
		}
	}
	_, err := Parse([]string{"invalid\x00path"}, wd)
	if err == nil {
		t.Fatal("Parse swallowed an invalid filesystem path")
	}
}

func TestParseLocation(t *testing.T) {
	for _, tc := range []struct {
		path string
		want Target
	}{
		{"note.txt:8", Target{Path: "note.txt", Line: 8}},
		{"note.txt:8:5", Target{Path: "note.txt", Line: 8, Column: 5}},
		{"note:name.txt:8:5", Target{Path: "note:name.txt", Line: 8, Column: 5}},
		{"note.txt:0", Target{Path: "note.txt:0"}},
		{"note.txt:8:0", Target{Path: "note.txt:8:0"}},
		{"note.txt:+8", Target{Path: "note.txt:+8"}},
		{"note.txt:9999999999999999999999", Target{Path: "note.txt:9999999999999999999999"}},
		{":8", Target{Path: ":8"}},
	} {
		if got := parseLocation(tc.path); got != tc.want {
			t.Errorf("parseLocation(%q) = %#v, want %#v", tc.path, got, tc.want)
		}
	}
}

func TestParseEmpty(t *testing.T) {
	wd := t.TempDir()
	req, err := Parse([]string{"-r", "--"}, wd)
	if err != nil || !req.Empty() || !req.ReuseWindow {
		t.Errorf("Parse(flags only) = %#v, %v, want empty request with reuse set", req, err)
	}
	req, err = Parse([]string{"-g", "missing:3:8"}, wd)
	if err != nil || req.Empty() || !reflect.DeepEqual(req.Missing, []string{filepath.Join(wd, "missing")}) {
		t.Errorf("Parse(missing path) = %#v, %v, want non-empty request with the missing path", req, err)
	}
}

func TestUsage(t *testing.T) {
	usage := Usage("huncrow-test")
	for _, option := range []string{"Usage: huncrow-test", "active window by default", "--goto", "--wsl DISTRO", "(Windows only)", "--reuse-window", "--new-window", "--help", "--version"} {
		if !strings.Contains(usage, option) {
			t.Errorf("Usage() omits %q", option)
		}
	}
}

func writeCLIFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
