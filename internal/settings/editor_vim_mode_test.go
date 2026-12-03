package settings

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestEditorVimModeJSONC(t *testing.T) {
	assertLoadedSettings(t, filepath.Join(t.TempDir(), "settings.json"), Defaults(), nil)

	for _, tc := range []struct {
		name, value string
		enabled     bool
		invalid     bool
	}{
		{name: "legacy"},
		{name: "disabled", value: `false`},
		{name: "enabled", value: `true`, enabled: true},
		{name: "string", value: `"true"`, invalid: true},
		{name: "number", value: `1`, invalid: true},
		{name: "null", value: `null`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := ""
			if tc.value != "" {
				entry = `  "editor.vimMode": ` + tc.value + ",\n"
			}
			path := writeSettings(t, "{\n  // Editor settings\n"+entry+"  \"editor.tabSize\": 8,\n}\n")
			got, warnings, err := Load(path)
			if err != nil || got.EditorVimMode != tc.enabled || got.EditorTabSize != 8 {
				t.Fatalf("Load: Vim = %t, tab size = %d, error = %v; want %t, 8, nil", got.EditorVimMode, got.EditorTabSize, err, tc.enabled)
			}
			if tc.invalid {
				if len(warnings) != 1 || warnings[0].Key != "editor.vimMode" || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %+v, want an editor.vimMode warning on line 3", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("Load warnings = %+v, want none", warnings)
			}
		})
	}
}

func TestEditorVimModeRoundTrip(t *testing.T) {
	const prefix = `// Editor settings
{
  "editor.tabSize" : 8, // keep the existing preference
  "future.option" : [ 1, 2, ], // keep the unknown field
`
	const disabled = prefix + "}\n"
	const enabled = prefix + "  \"editor.vimMode\": true,\n}\n"
	path := writeSettings(t, disabled)
	state := Defaults()
	state.EditorTabSize = 8
	state.EditorVimMode = true
	saveAndCheck(t, path, state, enabled)
	assertLoadedSettings(t, path, state, []string{"future.option"})

	state.EditorVimMode = false
	saveAndCheck(t, path, state, disabled)
	assertLoadedSettings(t, path, state, []string{"future.option"})
}

func TestEditorVimModeIndependentOfPreset(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "settings.json")
			state := Defaults()
			state.EditorVimMode = enabled
			for _, preset := range []keymap.Preset{keymap.PresetVSCode, keymap.PresetJetBrains} {
				state.WorkbenchKeymap = string(preset)
				if err := Save(path, state); err != nil {
					t.Fatal(err)
				}
				assertLoadedSettings(t, path, state, nil)
			}

			store := keymap.Profiles{Dir: filepath.Join(root, "keymaps")}
			bindings := []keymap.Binding{{Action: "file.save", Keys: "Ctrl+Shift+S"}}
			profile, err := store.Save("Custom", keymap.PresetVSCode, bindings)
			if err != nil {
				t.Fatal(err)
			}
			bindingsPath := filepath.Join(root, "keybindings.json")
			if _, err := store.ApplyProfile(bindingsPath, profile, keymap.Preset(state.WorkbenchKeymap), "Backup"); err != nil {
				t.Fatal(err)
			}
			if got, err := keymap.LoadUser(bindingsPath); err != nil || !slices.Equal(got, bindings) {
				t.Fatalf("LoadUser = %v, %v; want %v, nil", got, err, bindings)
			}
			assertLoadedSettings(t, path, state, nil)
			state.WorkbenchKeymap = string(profile.Base)
			if err := Save(path, state); err != nil {
				t.Fatal(err)
			}
			assertLoadedSettings(t, path, state, nil)
		})
	}
}

func TestEditorVimModePersistsOnlySwitch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	state := Defaults()
	state.EditorVimMode = true
	saveAndCheck(t, path, state, "{\n  \"editor.vimMode\": true\n}\n")

	state.Locale = "zh-Hant"
	const localized = "{\n  \"editor.vimMode\": true,\n  \"workbench.locale\": \"zh-Hant\"\n}\n"
	saveAndCheck(t, path, state, localized)
	assertLoadedSettings(t, path, state, nil)

	state.EditorVimMode = false
	saveAndCheck(t, path, state, "{\n  \"workbench.locale\": \"zh-Hant\"\n}\n")
	state.EditorVimMode = true
	saveAndCheck(t, path, state, "{\n  \"workbench.locale\": \"zh-Hant\",\n  \"editor.vimMode\": true\n}\n")
	assertLoadedSettings(t, path, state, nil)
}
