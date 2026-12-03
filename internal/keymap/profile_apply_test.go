package keymap_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/keymap"
)

const previousProfileJSONC = `// Keep this comment if replacement fails.
[
  {"key":"Ctrl+s", "command":"file.save", "when":" editorFocus ",},
  {"command":"-folder.open"},
]
`

func TestProfilesApplyBackup(t *testing.T) {
	checkProfileBackup(t, false)
}

func TestProfilesResetBackup(t *testing.T) {
	checkProfileBackup(t, true)
}

func checkProfileBackup(t *testing.T, reset bool) {
	t.Helper()
	previous := []keymap.Binding{
		{Action: "file.save", Keys: "Ctrl+s", When: " editorFocus "},
		{Action: "-folder.open"},
	}
	matching := []keymap.Binding{
		{Action: "file.save", Keys: "Control+S", When: "editorFocus"},
		{Action: "-folder.open"},
	}
	reordered := []keymap.Binding{matching[1], matching[0]}
	for _, tc := range []struct {
		name, source string
		existing     []keymap.Binding
		wantBackup   bool
	}{
		{name: "unsaved overrides", source: previousProfileJSONC, wantBackup: true},
		{name: "saved overrides with a different base", source: previousProfileJSONC, existing: matching},
		{name: "saved overrides in reverse order", source: previousProfileJSONC, existing: reordered, wantBackup: true},
		{name: "empty array", source: "[ /* empty */ ]\n"},
		{name: "missing file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "keybindings.json")
			if tc.source == "" {
				path = filepath.Join(root, "new", "keybindings.json")
			} else {
				writeProfileTestFile(t, path, tc.source)
			}
			store := &keymap.Profiles{Dir: filepath.Join(root, "keymaps")}
			if tc.existing != nil {
				saveProfile(t, store, "Existing", keymap.PresetJetBrains, tc.existing)
			}
			target := saveReplacementProfile(t, store)
			backup, err := replaceUsingProfile(store, path, target, reset)
			if err != nil || (backup != nil) != tc.wantBackup {
				t.Fatalf("replacement returned backup %+v, %v, want backup = %t", backup, err, tc.wantBackup)
			}
			if backup != nil {
				checkSavedBackup(t, store, backup, previous)
			} else if list, err := store.List(); err != nil || slices.ContainsFunc(list, func(p keymap.Profile) bool {
				return p.Name == "Backup"
			}) {
				t.Errorf("List = %v, %v, want no persisted backup", list, err)
			}
			checkReplacedBindings(t, path, target.Bindings, reset)
		})
	}
}

func TestProfilesReplacementFailurePreservesFiles(t *testing.T) {
	for _, operation := range []struct {
		name  string
		reset bool
	}{{name: "apply"}, {name: "reset", reset: true}} {
		t.Run(operation.name, func(t *testing.T) {
			root := t.TempDir()
			store := &keymap.Profiles{Dir: filepath.Join(root, "keymaps")}
			target := saveReplacementProfile(t, store)
			path := filepath.Join(root, "keybindings.json")

			t.Run("backup name in use", func(t *testing.T) {
				saveProfile(t, store, "Backup", keymap.PresetJetBrains, nil)
				writeProfileTestFile(t, path, previousProfileJSONC)
				if _, err := replaceUsingProfile(store, path, target, operation.reset); !errors.Is(err, keymap.ErrProfileDuplicate) {
					t.Errorf("replacement error = %v, want ErrProfileDuplicate", err)
				}
				if got := string(readProfileTestFile(t, path)); got != previousProfileJSONC {
					t.Errorf("file after failed backup = %q, want original JSONC", got)
				}
			})
			t.Run("invalid JSONC", func(t *testing.T) {
				const malformed = "// Invalid keybindings\n["
				writeProfileTestFile(t, path, malformed)
				if _, err := replaceUsingProfile(store, path, target, operation.reset); err == nil {
					t.Error("replacement accepted invalid JSONC")
				}
				if got := string(readProfileTestFile(t, path)); got != malformed {
					t.Errorf("file after parse error = %q, want %q", got, malformed)
				}
			})
			t.Run("directory destination", func(t *testing.T) {
				path := filepath.Join(root, "directory", "keybindings.json")
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
				marker := filepath.Join(path, "original.txt")
				writeProfileTestFile(t, marker, "original")
				if _, err := replaceUsingProfile(store, path, target, operation.reset); err == nil {
					t.Error("replacement accepted a directory destination")
				}
				if got := string(readProfileTestFile(t, marker)); got != "original" {
					t.Errorf("directory contents after replacement = %q, want original", got)
				}
			})
		})
	}
}

func TestProfilesApplyReturnsBackupAfterWriteFailure(t *testing.T) {
	if (runtime.GOOS != "darwin" && runtime.GOOS != "linux") || os.Geteuid() == 0 {
		t.Skip("requires a non-root POSIX filesystem user")
	}
	store := &keymap.Profiles{Dir: t.TempDir()}
	target := saveReplacementProfile(t, store)
	overridesDir := t.TempDir()
	path := filepath.Join(overridesDir, "keybindings.json")
	writeProfileTestFile(t, path, previousProfileJSONC)
	original, err := keymap.LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(overridesDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(overridesDir, 0o700); err != nil {
			t.Error(err)
		}
	})
	backup, err := store.ApplyProfile(path, target, keymap.PresetVSCode, "Backup")
	if backup == nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("ApplyProfile = %+v, %v, want saved backup and permission error", backup, err)
	}
	checkSavedBackup(t, store, backup, original)
	if got := string(readProfileTestFile(t, path)); got != previousProfileJSONC {
		t.Errorf("file after write error = %q, want original JSONC", got)
	}
}

func saveReplacementProfile(t *testing.T, store *keymap.Profiles) keymap.Profile {
	t.Helper()
	return saveProfile(t, store, "Replacement", keymap.PresetJetBrains, []keymap.Binding{
		{Action: "editor.find", Keys: "Alt+j", When: "editorFocus"},
		{Action: "-view.files"},
	})
}

func replaceUsingProfile(store *keymap.Profiles, path string, target keymap.Profile, reset bool) (*keymap.Profile, error) {
	if reset {
		return store.ResetToBuiltin(path, keymap.PresetVSCode, "Backup")
	}
	return store.ApplyProfile(path, target, keymap.PresetVSCode, "Backup")
}

func checkSavedBackup(t *testing.T, store *keymap.Profiles, backup *keymap.Profile, want []keymap.Binding) {
	t.Helper()
	if backup.Name != "Backup" || backup.Base != keymap.PresetVSCode || !slices.Equal(backup.Bindings, want) {
		t.Errorf("backup = %+v, want Backup with VS Code base and original bindings %v", backup, want)
	}
	list, err := store.List()
	if err != nil || !slices.ContainsFunc(list, func(p keymap.Profile) bool {
		return p.ID == backup.ID && p.Name == backup.Name && p.Base == backup.Base && slices.Equal(p.Bindings, want)
	}) {
		t.Fatalf("List = %v, %v, want persisted backup %+v", list, err, backup)
	}
}

func checkReplacedBindings(t *testing.T, path string, want []keymap.Binding, reset bool) {
	t.Helper()
	data := readProfileTestFile(t, path)
	if reset {
		if string(data) != "[]\n" {
			t.Errorf("ResetToBuiltin wrote %q, want %q", data, "[]\n")
		}
		return
	}
	if !json.Valid(data) || !strings.HasPrefix(string(data), "[\n  {\n    ") || !strings.HasSuffix(string(data), "\n]\n") {
		t.Errorf("ApplyProfile wrote %q, want JSON array with two-space indentation and final newline", data)
	}
	if got, err := keymap.LoadUser(path); err != nil || !slices.Equal(got, want) {
		t.Errorf("LoadUser after ApplyProfile = %v, %v, want %v", got, err, want)
	}
}
