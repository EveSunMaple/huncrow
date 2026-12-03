package keymap_test

import (
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestCurrentState(t *testing.T) {
	const modKey = "Mod+S"
	const rawKey = "  unknown-modifier+x  "
	bindings := []keymap.Binding{
		{Action: "file.save", Keys: modKey, When: "editorFocus"},
		{Action: "file.saveAll", Keys: rawKey},
	}
	macBindings := []keymap.Binding{
		{Action: "file.save", Keys: "⌘s", When: " editorFocus "},
		bindings[1],
	}
	changedRaw := slices.Clone(macBindings)
	changedRaw[1].Keys = "unknown-modifier+x"
	changedWhen := slices.Clone(macBindings)
	changedWhen[0].When = "terminalFocus"
	profiles := []keymap.Profile{
		{ID: "saved", Base: keymap.PresetVSCode, Bindings: bindings},
		{ID: "empty", Base: keymap.PresetVSCode},
	}
	for _, tc := range []struct {
		name, goos string
		base       keymap.Preset
		user       []keymap.Binding
		profileID  string
		modified   bool
	}{
		{name: "builtin despite empty profile", goos: "darwin", base: keymap.PresetVSCode},
		{name: "match with normalized shortcut and when", goos: "darwin", base: keymap.PresetVSCode, user: macBindings, profileID: "saved"},
		{name: "different base", goos: "darwin", base: keymap.PresetJetBrains, user: macBindings, modified: true},
		{name: "different modifiers on Linux", goos: "linux", base: keymap.PresetVSCode, user: macBindings, modified: true},
		{name: "different order", goos: "darwin", base: keymap.PresetVSCode, user: []keymap.Binding{macBindings[1], macBindings[0]}, modified: true},
		{name: "different raw unparseable key", goos: "darwin", base: keymap.PresetVSCode, user: changedRaw, modified: true},
		{name: "different condition", goos: "darwin", base: keymap.PresetVSCode, user: changedWhen, modified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.user)
			want := keymap.Current{Base: tc.base, ProfileID: tc.profileID, Modified: tc.modified, Count: len(tc.user)}
			if got := keymap.CurrentState(tc.base, tc.user, profiles, tc.goos); got != want {
				t.Errorf("CurrentState = %+v, want %+v", got, want)
			}
			if !slices.Equal(tc.user, before) {
				t.Errorf("CurrentState changed input bindings to %v, want %v", tc.user, before)
			}
		})
	}
}
