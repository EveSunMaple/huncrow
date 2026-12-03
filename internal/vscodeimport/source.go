// Package vscodeimport reads supported data from local VS Code installations.
// It reads recent folders from default-profile workspace storage and merges
// them by last-open time.
package vscodeimport

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/session"
)

// Install locates the user data and extensions of a VS Code distribution.
type Install struct {
	Name          string
	UserDir       string
	ExtensionsDir string
}

// Detect returns installed distributions in Code, Code - Insiders, VSCodium
// order. On Linux it also finds Code - OSS and the Flatpak builds of Code and
// VSCodium, whose data is under ~/.var/app/<app id>.
func Detect(home, goos string, getenv func(string) string) []Install {
	var config string
	switch goos {
	case "darwin":
		if home != "" {
			config = filepath.Join(home, "Library", "Application Support")
		}
	case "linux":
		config = getenv("XDG_CONFIG_HOME")
		if config == "" && home != "" {
			config = filepath.Join(home, ".config")
		}
	case "windows":
		config = getenv("APPDATA")
	}

	// extensions lists candidate directories; the first existing one wins,
	// else the first.
	type dist struct {
		name, userDir string
		extensions    []string
	}
	var candidates []dist
	native := func(name, configDir, dotdir string) {
		if config == "" {
			return
		}
		d := dist{name: name, userDir: filepath.Join(config, configDir, "User")}
		if home != "" {
			d.extensions = []string{filepath.Join(home, dotdir, "extensions")}
		}
		candidates = append(candidates, d)
	}
	// Flatpak keeps an app's XDG directories under ~/.var/app/<id>; its
	// extensions are in the app's data directory, or in the dot directory of
	// the home the sandbox shares.
	flatpak := func(name, id, configDir, dataDir, dotdir string) {
		if goos != "linux" || home == "" {
			return
		}
		app := filepath.Join(home, ".var", "app", id)
		candidates = append(candidates, dist{name, filepath.Join(app, "config", configDir, "User"), []string{
			filepath.Join(app, "data", dataDir, "extensions"), filepath.Join(home, dotdir, "extensions"),
		}})
	}
	native("Visual Studio Code", "Code", ".vscode")
	flatpak("Visual Studio Code (Flatpak)", "com.visualstudio.code", "Code", "vscode", ".vscode")
	native("Visual Studio Code - Insiders", "Code - Insiders", ".vscode-insiders")
	if goos == "linux" {
		native("Code - OSS", "Code - OSS", ".vscode-oss")
	}
	native("VSCodium", "VSCodium", ".vscode-oss")
	flatpak("VSCodium (Flatpak)", "com.vscodium.codium", "VSCodium", "codium", ".vscode-oss")

	var installs []Install
	for _, d := range candidates {
		if !isDir(d.userDir) {
			continue
		}
		install := Install{Name: d.name, UserDir: d.userDir}
		if len(d.extensions) > 0 {
			install.ExtensionsDir = d.extensions[0]
			for _, dir := range d.extensions {
				if isDir(dir) {
					install.ExtensionsDir = dir
					break
				}
			}
		}
		installs = append(installs, install)
	}
	return installs
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Source is an immutable snapshot safe for concurrent use.
type Source struct {
	settings       map[string]json.RawMessage
	rawBindings    []json.RawMessage
	recent         []session.RecentEntry
	recentSkipped  int
	settingsCount  int
	bindingsCount  int
	themeLabel     string
	themePath      string
	builtinThemeID string
	snippetsDir    string
	snippets       []string
	problems       []string
}

// Preview describes the supported data in a snapshot. The caller owns Problems.
type Preview struct {
	Recent         int // Importable recent folders, up to [session.RecentLimit].
	Settings       int
	Keybindings    int
	Snippets       int // Importable snippet files.
	ThemeLabel     string
	ThemeAvailable bool
	Problems       []string
}

// Preview returns a copy of the summary, including an independent Problems slice.
func (s *Source) Preview() Preview {
	return Preview{
		Recent:         min(len(s.recent), session.RecentLimit),
		Settings:       s.settingsCount,
		Keybindings:    s.bindingsCount,
		Snippets:       len(s.snippets),
		ThemeLabel:     s.themeLabel,
		ThemeAvailable: s.themePath != "" || s.builtinThemeID != "",
		Problems:       slices.Clone(s.problems),
	}
}

// Read inspects default-profile data. Missing optional files are empty and
// failures are reported per file in Preview. Cancellation discards the snapshot.
func Read(ctx context.Context, in Install, goos string) (*Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := &Source{}
	if in.UserDir == "" {
		return s, nil
	}
	readSourceFile(s, in.UserDir, "settings.json", '{', &s.settings)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	readSourceFile(s, in.UserDir, "keybindings.json", '[', &s.rawBindings)
	s.settingsCount = len(mapSettings(s.settings, goos))
	bindings, _ := mapKeybindings(s.rawBindings, goos)
	s.bindingsCount = len(bindings)
	readRecent(ctx, s, in.UserDir, goos)
	readTheme(ctx, s, in.ExtensionsDir)
	readSnippets(ctx, s, in.UserDir)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func readSourceFile[T any](s *Source, dir, name string, opener byte, target *T) {
	var decoded T
	err := readJSONC(filepath.Join(dir, name), opener, &decoded)
	if err == nil {
		*target = decoded
	} else if !errors.Is(err, fs.ErrNotExist) {
		s.addProblem(name, err)
	}
}

func (s *Source) addProblem(name string, err error) {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	s.problems = append(s.problems, filepath.ToSlash(name)+": "+err.Error())
}
