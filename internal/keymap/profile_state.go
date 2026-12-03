package keymap

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"strings"
)

// Current describes which preset and overrides are active.
type Current struct {
	Base      Preset
	ProfileID string // The first matching custom preset, if any.
	Modified  bool   // Overrides are present and no custom preset matches.
	Count     int    // Number of user binding entries.
}

// CurrentState matches the built-in base and ordered overrides against profiles.
func CurrentState(base Preset, user []Binding, profiles []Profile, goos string) Current {
	state := Current{Base: base, Count: len(user)}
	if len(user) == 0 {
		return state
	}
	for _, profile := range profiles {
		if profile.Base == base && equalProfileBindings(profile.Bindings, user, goos) {
			state.ProfileID = profile.ID
			return state
		}
	}
	state.Modified = true
	return state
}

// ApplyProfile backs up unmatched overrides and writes p.Bindings as JSON.
// Rewriting JSONC discards comments. The caller sets p.Base in settings after a
// successful write. A saved backup is returned even if replacing the file fails.
func (s *Profiles) ApplyProfile(keybindingsPath string, p Profile, currentBase Preset, backupName string) (backup *Profile, err error) {
	if err := validateProfileBase(p.Base); err != nil {
		return nil, err
	}
	return s.replaceUserBindings(keybindingsPath, p.Bindings, Profile{Name: backupName, Base: currentBase})
}

// ResetToBuiltin backs up unmatched overrides and writes "[]\n".
// A saved backup is returned even if replacing the file fails.
func (s *Profiles) ResetToBuiltin(keybindingsPath string, currentBase Preset, backupName string) (backup *Profile, err error) {
	return s.replaceUserBindings(keybindingsPath, nil, Profile{Name: backupName, Base: currentBase})
}

func (s *Profiles) replaceUserBindings(path string, bindings []Binding, snapshot Profile) (*Profile, error) {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()

	if err := checkKeymapFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	original, existing, err := readUserBindings(path)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(storedBindings(bindings), "", "  ")
	if err != nil {
		return nil, err
	}
	snapshot.Bindings = existing
	backup, err := s.backupBindings(snapshot)
	if err != nil {
		return nil, err
	}
	if err := writeUserBindings(path, original, append(data, '\n')); err != nil {
		return backup, fmt.Errorf("write keybindings %q: %w", path, err)
	}
	return backup, nil
}

func (s *Profiles) backupBindings(snapshot Profile) (*Profile, error) {
	if len(snapshot.Bindings) == 0 {
		return nil, nil
	}
	profiles, _, err := s.list()
	if err != nil {
		return nil, err
	}
	for _, profile := range profiles {
		if equalProfileBindings(profile.Bindings, snapshot.Bindings, runtime.GOOS) {
			return nil, nil
		}
	}
	backup, err := s.save(snapshot, profiles)
	if err != nil {
		return nil, fmt.Errorf("back up keybindings: %w", err)
	}
	return &backup, nil
}

func equalProfileBindings(a, b []Binding, goos string) bool {
	return slices.EqualFunc(a, b, func(a, b Binding) bool {
		return normalizedProfileBinding(a, goos) == normalizedProfileBinding(b, goos)
	})
}

func normalizedProfileBinding(binding Binding, goos string) Binding {
	if chord, err := Parse(binding.Keys, goos); err == nil {
		binding.Keys = Format(chord, goos)
	}
	binding.When = strings.TrimSpace(binding.When)
	return binding
}

func storedBindings(bindings []Binding) []storedBinding {
	entries := make([]storedBinding, len(bindings))
	for i, binding := range bindings {
		entries[i] = storeBinding(binding)
	}
	return entries
}
