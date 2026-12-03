package vscodeimport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceDetect(t *testing.T) {
	for _, tt := range []struct {
		name, goos, config, env string
	}{
		{"macOS", "darwin", filepath.Join("Library", "Application Support"), ""},
		{"Linux default", "linux", ".config", ""},
		{"Linux XDG", "linux", "xdg", "XDG_CONFIG_HOME"},
		{"Windows", "windows", "Roaming", "APPDATA"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			config := filepath.Join(home, tt.config)
			for _, name := range []string{"VSCodium", "Code - Insiders", "Code"} {
				makeSourceDir(t, filepath.Join(config, name, "User"))
			}
			if tt.env != "" {
				makeSourceDir(t, filepath.Join(home, ".config", "Code", "User"))
			}
			getenv := func(key string) string {
				if key == tt.env {
					return config
				}
				return ""
			}
			want := []Install{
				{"Visual Studio Code", filepath.Join(config, "Code", "User"), filepath.Join(home, ".vscode", "extensions")},
				{"Visual Studio Code - Insiders", filepath.Join(config, "Code - Insiders", "User"), filepath.Join(home, ".vscode-insiders", "extensions")},
				{"VSCodium", filepath.Join(config, "VSCodium", "User"), filepath.Join(home, ".vscode-oss", "extensions")},
			}
			if got := Detect(home, tt.goos, getenv); !reflect.DeepEqual(got, want) {
				t.Errorf("Detect = %#v, want %#v", got, want)
			}
		})
	}
}

func TestSourceDetectLinuxFlatpakAndOSS(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".config")
	codeApp := filepath.Join(home, ".var", "app", "com.visualstudio.code")
	codiumApp := filepath.Join(home, ".var", "app", "com.vscodium.codium")
	makeSourceDir(t, filepath.Join(config, "Code", "User"))
	makeSourceDir(t, filepath.Join(config, "Code - OSS", "User"))
	makeSourceDir(t, filepath.Join(codeApp, "config", "Code", "User"))
	makeSourceDir(t, filepath.Join(codeApp, "data", "vscode", "extensions"))
	makeSourceDir(t, filepath.Join(codiumApp, "config", "VSCodium", "User"))
	// No data directory: VSCodium's extensions fall back to the shared dot directory.
	makeSourceDir(t, filepath.Join(home, ".vscode-oss", "extensions"))

	want := []Install{
		{"Visual Studio Code", filepath.Join(config, "Code", "User"), filepath.Join(home, ".vscode", "extensions")},
		{"Visual Studio Code (Flatpak)", filepath.Join(codeApp, "config", "Code", "User"), filepath.Join(codeApp, "data", "vscode", "extensions")},
		{"Code - OSS", filepath.Join(config, "Code - OSS", "User"), filepath.Join(home, ".vscode-oss", "extensions")},
		{"VSCodium (Flatpak)", filepath.Join(codiumApp, "config", "VSCodium", "User"), filepath.Join(home, ".vscode-oss", "extensions")},
	}
	if got := Detect(home, "linux", func(string) string { return "" }); !reflect.DeepEqual(got, want) {
		t.Errorf("Detect = %#v, want %#v", got, want)
	}

	// Flatpak and Code - OSS are Linux only.
	for _, goos := range []string{"darwin", "windows"} {
		for _, got := range Detect(home, goos, func(string) string { return config }) {
			if strings.Contains(got.Name, "Flatpak") || got.Name == "Code - OSS" {
				t.Errorf("Detect(%s) found %q", goos, got.Name)
			}
		}
	}
}

func TestSourceDetectFlatpakOnlyWithoutConfig(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, ".var", "app", "com.visualstudio.code")
	makeSourceDir(t, filepath.Join(app, "config", "Code", "User"))
	got := Detect(home, "linux", func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return filepath.Join(home, "missing")
		}
		return ""
	})
	want := []Install{{"Visual Studio Code (Flatpak)", filepath.Join(app, "config", "Code", "User"), filepath.Join(app, "data", "vscode", "extensions")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Detect = %#v, want %#v", got, want)
	}
}

func TestSourceDetectMissingDirectories(t *testing.T) {
	home := t.TempDir()
	writeSourceFixture(t, filepath.Join(home, ".config", "Code", "User"), "file")
	makeSourceDir(t, filepath.Join(home, ".config", "Code - Insiders"))
	if got := Detect(home, "linux", func(string) string { return "" }); len(got) != 0 {
		t.Errorf("Detect = %#v, want no installs", got)
	}
}

func TestSourceReadJSONC(t *testing.T) {
	dir := t.TempDir()
	writeSourceFixture(t, filepath.Join(dir, "settings.json"), "\xef\xbb\xbf"+`{
		// Preserve strings that resemble comments and contain escapes.
		"editor.fontFamily": "a//b/*c*/\"d",
		"nested": { "inner": [1, 2,], }, /* inline */
	}`)
	writeSourceFixture(t, filepath.Join(dir, "keybindings.json"), `[
		{"key": "ctrl+p", "command": "workbench.action.quickOpen",},
		null, // unsupported records remain available to the mapping stage
	]`)
	s, err := Read(t.Context(), Install{UserDir: dir}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	var family string
	if err := json.Unmarshal(s.settings["editor.fontFamily"], &family); err != nil || family != `a//b/*c*/"d` {
		t.Errorf("font family = %q, %v", family, err)
	}
	if len(s.settings) != 2 || len(s.rawBindings) != 2 || len(s.Preview().Problems) != 0 {
		t.Errorf("Read = %+v", s)
	}
}

func TestSourceReadBadFiles(t *testing.T) {
	for _, damaged := range []string{"null", "{\"valid\": 1, \"bad\": }", `{ "bad": [1: ,] }`, "/* unfinished", "{,}", "[]"} {
		t.Run(damaged, func(t *testing.T) {
			dir := t.TempDir()
			writeSourceFixture(t, filepath.Join(dir, "settings.json"), damaged)
			writeSourceFixture(t, filepath.Join(dir, "keybindings.json"), `[{"key":"ctrl+k"}]`)
			s, err := Read(t.Context(), Install{UserDir: dir}, "linux")
			if err != nil {
				t.Fatal(err)
			}
			p := s.Preview()
			if len(s.settings) != 0 || len(s.rawBindings) != 1 || len(p.Problems) != 1 || !strings.HasPrefix(p.Problems[0], "settings.json: ") {
				t.Fatalf("Read = %+v", s)
			}
			p.Problems[0] = "modified"
			if s.Preview().Problems[0] == "modified" {
				t.Error("Preview exposes its Problems backing array")
			}
		})
	}
	dir := t.TempDir()
	writeSourceFixture(t, filepath.Join(dir, "settings.json"), `{"editor.fontSize": 13}`)
	writeSourceFixture(t, filepath.Join(dir, "keybindings.json"), `{"key": "ctrl+p"}`)
	s, err := Read(t.Context(), Install{UserDir: dir}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.settings) != 1 || len(s.rawBindings) != 0 || len(s.Preview().Problems) != 1 || !strings.HasPrefix(s.Preview().Problems[0], "keybindings.json: ") {
		t.Errorf("Read = %+v", s)
	}
}

func TestSourceReadEmptyAndCanceled(t *testing.T) {
	dir := t.TempDir()
	writeSourceFixture(t, filepath.Join(dir, "profiles", "other", "settings.json"), `{"workbench.colorTheme":"Nord"}`)
	writeSourceFixture(t, filepath.Join(dir, "profiles", "other", "keybindings.json"), `[{"key":"ctrl+p"}]`)
	s, err := Read(t.Context(), Install{UserDir: dir}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Preview(); !reflect.DeepEqual(p, Preview{}) || len(s.settings) != 0 || len(s.rawBindings) != 0 {
		t.Errorf("Read = %+v, want empty snapshot", s)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s, err := Read(ctx, Install{UserDir: dir}, "linux"); s != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Read canceled = %+v, %v", s, err)
	}
}

func writeSourceFixture(t *testing.T, path, data string) {
	t.Helper()
	makeSourceDir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeSourceDir(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(name, 0o700); err != nil {
		t.Fatal(err)
	}
}
