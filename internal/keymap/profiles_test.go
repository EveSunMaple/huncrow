package keymap_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestProfilesLifecycle(t *testing.T) {
	store := &keymap.Profiles{Dir: filepath.Join(t.TempDir(), "keymaps")}
	if list, err := store.List(); err != nil || len(list) != 0 {
		t.Fatalf("List before saving = %v, %v, want empty list", list, err)
	}
	bindings := []keymap.Binding{
		{Action: "file.save", Keys: "Mod+S", When: " editorFocus "},
		{Action: "-folder.open"},
	}
	profile := saveProfile(t, store, "  zeta  ", keymap.PresetJetBrains, bindings)
	other := saveProfile(t, store, "alpha", keymap.PresetVSCode, nil)
	list, err := store.List()
	if err != nil || len(list) != 2 || list[0].ID != other.ID || list[1].ID != profile.ID {
		t.Fatalf("List = %v, %v, want alpha then zeta", list, err)
	}
	if got := list[1]; got.Name != "zeta" || got.Base != keymap.PresetJetBrains ||
		got.Saved.IsZero() || !got.Saved.Equal(profile.Saved) || !slices.Equal(got.Bindings, bindings) {
		t.Fatalf("saved profile = %+v, want trimmed name, JetBrains, timestamp and %v", got, bindings)
	}
	assertProfileJSON(t, filepath.Join(store.Dir, profile.ID+".json"))

	renamed, err := store.Rename(profile.ID, "  Beta ")
	if err != nil || renamed.ID != profile.ID || renamed.Name != "Beta" ||
		renamed.Base != keymap.PresetJetBrains || !slices.Equal(renamed.Bindings, bindings) {
		t.Fatalf("Rename = %+v, %v, want Beta retaining its ID, base and bindings", renamed, err)
	}
	list, err = store.List()
	if err != nil || len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "Beta" {
		t.Fatalf("List after rename = %v, %v, want alpha then Beta (case-insensitive)", list, err)
	}
	if err := store.Delete(profile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, profile.ID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat after Delete = %v, want os.ErrNotExist", err)
	}
	if err := store.Delete(profile.ID); !errors.Is(err, keymap.ErrProfileNotFound) {
		t.Errorf("Delete again = %v, want ErrProfileNotFound", err)
	}
	if _, err := store.Rename(profile.ID, "Other"); !errors.Is(err, keymap.ErrProfileNotFound) {
		t.Errorf("Rename after Delete = %v, want ErrProfileNotFound", err)
	}
}

func TestProfilesNames(t *testing.T) {
	store := &keymap.Profiles{Dir: t.TempDir()}
	first := saveProfile(t, store, "Daily", keymap.PresetVSCode, nil)
	other := saveProfile(t, store, strings.Repeat("键", 64), keymap.PresetVSCode, nil)
	for _, tc := range []struct {
		label, name string
		want        error
	}{
		{"blank", " \t\n ", keymap.ErrProfileName},
		{"long", strings.Repeat("键", 65), keymap.ErrProfileName},
		{"duplicate", " dAiLy ", keymap.ErrProfileDuplicate},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if _, err := store.Save(tc.name, keymap.PresetVSCode, nil); !errors.Is(err, tc.want) {
				t.Errorf("Save(%q) = %v, want %v", tc.name, err, tc.want)
			}
			if _, err := store.Rename(other.ID, tc.name); !errors.Is(err, tc.want) {
				t.Errorf("Rename(%q) = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
	if got, err := store.Rename(first.ID, " DAILY "); err != nil || got.ID != first.ID || got.Name != "DAILY" {
		t.Errorf("Rename to own name = %+v, %v, want DAILY with original ID", got, err)
	}
}

func TestProfilesListWithCorruptFileAndOpaqueID(t *testing.T) {
	root := t.TempDir()
	store := &keymap.Profiles{Dir: filepath.Join(root, "keymaps")}
	const name = "../traversalmarker"
	profile := saveProfile(t, store, name, keymap.PresetVSCode, nil)
	if !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(profile.ID) || strings.Contains(profile.ID, "traversalmarker") {
		t.Fatalf("Save(%q) produced unsafe ID %q", name, profile.ID)
	}
	if _, err := os.Stat(filepath.Join(root, "traversalmarker.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Save(%q) wrote outside the profiles directory: %v", name, err)
	}
	writeProfileTestFile(t, filepath.Join(store.Dir, "corrupt.json"), "{")
	list, err := store.List()
	if err == nil || !strings.Contains(err.Error(), "corrupt.json") ||
		len(list) != 1 || list[0].ID != profile.ID || list[0].Name != name {
		t.Fatalf("List = %v, %v, want preserved profile and error naming corrupt.json", list, err)
	}
}

func TestProfilesConcurrentDuplicateSaves(t *testing.T) {
	store := &keymap.Profiles{Dir: t.TempDir()}
	const workers = 8
	results := make(chan error, workers)
	start := make(chan struct{})
	var calls sync.WaitGroup
	for range workers {
		calls.Go(func() {
			<-start
			_, err := store.Save("Concurrent", keymap.PresetVSCode, nil)
			results <- err
		})
	}
	close(start)
	calls.Wait()
	close(results)
	saved := 0
	for err := range results {
		switch {
		case err == nil:
			saved++
		case !errors.Is(err, keymap.ErrProfileDuplicate):
			t.Errorf("concurrent Save error = %v, want ErrProfileDuplicate", err)
		}
	}
	if list, err := store.List(); saved != 1 || err != nil || len(list) != 1 {
		t.Fatalf("%d saves succeeded, List = %v, %v, want one saved profile", saved, list, err)
	}
}

func assertProfileJSON(t *testing.T, path string) {
	t.Helper()
	var doc struct {
		Name     string              `json:"name"`
		Base     string              `json:"base"`
		Saved    string              `json:"saved"`
		Bindings []map[string]string `json:"bindings"`
	}
	if err := json.Unmarshal(readProfileTestFile(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339, doc.Saved); err != nil {
		t.Fatalf("saved = %q, want RFC3339 time: %v", doc.Saved, err)
	}
	if doc.Name != "zeta" || doc.Base != "jetbrains" || len(doc.Bindings) != 2 ||
		doc.Bindings[0]["key"] != "Mod+S" || doc.Bindings[0]["command"] != "file.save" ||
		doc.Bindings[0]["when"] != " editorFocus " || doc.Bindings[1]["command"] != "-folder.open" {
		t.Fatalf("profile JSON fields = %+v", doc)
	}
	if _, ok := doc.Bindings[1]["when"]; ok {
		t.Errorf("profile JSON included an empty when field: %v", doc.Bindings[1])
	}
}

func saveProfile(t *testing.T, store *keymap.Profiles, name string, base keymap.Preset, bindings []keymap.Binding) keymap.Profile {
	t.Helper()
	profile, err := store.Save(name, base, bindings)
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

func writeProfileTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readProfileTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
