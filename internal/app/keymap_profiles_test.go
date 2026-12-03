package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/locales"
)

func TestKeymapSettingCategoryAndSearch(t *testing.T) {
	if got := categoryOf("workbench.keymap"); got != catKeys {
		t.Fatalf("categoryOf(workbench.keymap) = %v, want %v", got, catKeys)
	}
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.keymapProfiles.profiles = []keymap.Profile{
		{ID: "p1", Name: "Pair Programming", Base: keymap.PresetJetBrains},
	}

	matchFilter := func(filter string) func(...string) bool {
		q := strings.ToLower(strings.TrimSpace(filter))
		return func(texts ...string) bool {
			for _, text := range texts {
				if strings.Contains(strings.ToLower(text), q) {
					return true
				}
			}
			return false
		}
	}

	for _, query := range []string{
		"workbench.keymap",
		"keymap",
		settingName("workbench.keymap"),
		settingHint("workbench.keymap"),
		locales.KeymapProfileTitle(),
		categoryName(catKeys),
		"VS Code",
		"JetBrains",
		"Pair Programming",
	} {
		if !w.settingMatches("workbench.keymap", matchFilter(query)) {
			t.Errorf("settingMatches(workbench.keymap) did not match %q", query)
		}
	}
	if w.settingMatches("workbench.keymap", matchFilter("zz-no-such-setting-zz")) {
		t.Error("settingMatches(workbench.keymap) unexpectedly matched unrelated query")
	}
}

func TestKeymapProfileStatusAndTriggerText(t *testing.T) {
	profiles := []keymap.Profile{
		{ID: "p1", Name: "Work Layout", Base: keymap.PresetJetBrains},
	}
	if got := normalizedKeymapPreset(""); got != keymap.PresetVSCode {
		t.Fatalf("normalizedKeymapPreset(\"\") = %q, want vscode", got)
	}
	if got := normalizedKeymapPreset("unknown"); got != keymap.PresetVSCode {
		t.Fatalf("normalizedKeymapPreset(unknown) = %q, want vscode", got)
	}
	if got := normalizedKeymapPreset("jetbrains"); got != keymap.PresetJetBrains {
		t.Fatalf("normalizedKeymapPreset(jetbrains) = %q, want jetbrains", got)
	}

	builtin := keymap.Current{Base: keymap.PresetVSCode}
	if got := keymapProfileTriggerText(builtin, profiles); got != locales.KeymapVSCode() {
		t.Errorf("builtin trigger = %q, want %q", got, locales.KeymapVSCode())
	}
	if got := keymapProfileStatusText(builtin, profiles); got != locales.KeymapProfileStatusBuiltin(locales.KeymapVSCode()) {
		t.Errorf("builtin status = %q", got)
	}

	custom := keymap.Current{Base: keymap.PresetJetBrains, ProfileID: "p1", Count: 2}
	if got := keymapProfileTriggerText(custom, profiles); got != "Work Layout" {
		t.Errorf("custom trigger = %q, want Work Layout", got)
	}
	if got := keymapProfileStatusText(custom, profiles); got != locales.KeymapProfileStatusCustom("Work Layout", locales.KeymapJetBrains()) {
		t.Errorf("custom status = %q", got)
	}

	modified := keymap.Current{Base: keymap.PresetJetBrains, Modified: true, Count: 3}
	wantMod := locales.KeymapProfileModified(locales.KeymapJetBrains(), 3)
	if got := keymapProfileTriggerText(modified, profiles); got != wantMod {
		t.Errorf("modified trigger = %q, want %q", got, wantMod)
	}
	if got := keymapProfileStatusText(modified, profiles); got != locales.KeymapProfileStatusModified(locales.KeymapJetBrains(), 3) {
		t.Errorf("modified status = %q", got)
	}
}

func TestKeymapProfileUniqueDefaultName(t *testing.T) {
	if got := uniqueKeymapProfileName("My preset", nil); got != "My preset" {
		t.Fatalf("unique name with empty list = %q, want My preset", got)
	}
	existing := []keymap.Profile{
		{Name: "my preset"},
		{Name: "MY PRESET 2"},
		{Name: "  My preset 4 "},
	}
	if got := uniqueKeymapProfileName(" My preset ", existing); got != "My preset 3" {
		t.Fatalf("unique name with case-insensitive collisions = %q, want My preset 3", got)
	}

	longBase := strings.Repeat("键", keymapProfileMaxRunes)
	got := uniqueKeymapProfileName(longBase, []keymap.Profile{{Name: longBase}})
	if utf8.RuneCountInString(got) > keymapProfileMaxRunes || !strings.HasSuffix(got, " 2") {
		t.Fatalf("unique name for max-length base = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

func TestKeymapProfileBackupNameAndFormErrors(t *testing.T) {
	ts := time.Date(2026, 12, 3, 10, 35, 12, 0, time.UTC)
	wantBackup := locales.KeymapProfileAutoBackupName("2026-12-03 10:35:12")
	if got := formatKeymapBackupNameAt(ts); got != wantBackup {
		t.Fatalf("formatKeymapBackupNameAt = %q, want %q", got, wantBackup)
	}
	if got := keymapProfileApplyToast("Daily", nil); got != locales.KeymapProfileApplied("Daily") {
		t.Errorf("apply toast without backup = %q", got)
	}
	if got := keymapProfileApplyToast("Daily", &keymap.Profile{Name: wantBackup}); got != locales.KeymapProfileAppliedWithBackup("Daily", wantBackup) {
		t.Errorf("apply toast with backup = %q", got)
	}
	if got := keymapProfileFormError(fmt.Errorf("wrap: %w", keymap.ErrProfileName)); got != locales.KeymapProfileErrName() {
		t.Errorf("form error for ErrProfileName = %q", got)
	}
	if got := keymapProfileFormError(fmt.Errorf("wrap: %w", keymap.ErrProfileDuplicate)); got != locales.KeymapProfileErrDuplicate() {
		t.Errorf("form error for ErrProfileDuplicate = %q", got)
	}
	if got := keymapProfileFormError(errors.New("disk full")); got != "" {
		t.Errorf("form error for generic error = %q, want empty", got)
	}
}

func TestKeymapProfileCountJoinedErrors(t *testing.T) {
	if got := countJoinedProfileErrors(nil); got != 0 {
		t.Fatalf("countJoinedProfileErrors(nil) = %d, want 0", got)
	}
	if got := countJoinedProfileErrors(errors.New("dir permission denied")); got != 0 {
		t.Fatalf("countJoinedProfileErrors(single) = %d, want 0", got)
	}

	dir := t.TempDir()
	store := &keymap.Profiles{Dir: dir}
	if _, err := store.Save("Valid", keymap.PresetVSCode, nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		badPath := filepath.Join(dir, fmt.Sprintf("bad-%d.json", i))
		if err := os.WriteFile(badPath, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		profiles, listErr := store.List()
		if len(profiles) != 1 {
			t.Fatalf("List with %d bad files returned %d valid profiles, want 1", i, len(profiles))
		}
		if got := countJoinedProfileErrors(listErr); got != i {
			t.Fatalf("countJoinedProfileErrors with %d bad files = %d, want %d (err=%v)", i, got, i, listErr)
		}
	}
}

func TestKeymapProfileWorkbenchAsyncFlows(t *testing.T) {
	dir := t.TempDir()
	store := &keymap.Profiles{Dir: filepath.Join(dir, keymapProfilesDir)}
	if _, err := store.Save("SavedOne", keymap.PresetJetBrains, []keymap.Binding{
		{Action: "file.save", Keys: "mod+shift+s"},
	}); err != nil {
		t.Fatal(err)
	}
	// Add two corrupt preset files to verify single-toast warning without blocking valid profiles.
	for _, name := range []string{"corrupt-a.json", "corrupt-b.json"} {
		if err := os.WriteFile(filepath.Join(store.Dir, name), []byte("not-json"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Add one unsaved override in keybindings.json.
	kbPath := filepath.Join(dir, keybindingsFile)
	if err := os.WriteFile(kbPath, []byte(`[{"key":"mod+shift+9","command":"editor.toggleComment"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	updates := make(chan func(), 32)
	drain := func(wantAtLeast int) {
		t.Helper()
		for i := 0; i < wantAtLeast; i++ {
			select {
			case fn := <-updates:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for async update %d/%d", i+1, wantAtLeast)
			}
		}
		for {
			select {
			case fn := <-updates:
				fn()
			default:
				return
			}
		}
	}

	w := New(Options{UserData: dir, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.updateFn = func(fn func()) { updates <- fn }
	w.toasts = nil

	// 1. Load profiles: valid profile loads, 2 corrupt files toasted once.
	w.loadKeymapProfiles()
	drain(1)
	if !w.keymapProfiles.loaded || len(w.keymapProfiles.profiles) != 1 || w.keymapProfiles.profiles[0].Name != "SavedOne" {
		t.Fatalf("loaded profiles = %+v, loaded=%t", w.keymapProfiles.profiles, w.keymapProfiles.loaded)
	}
	if cur := w.currentKeymapProfileState(); !cur.Modified || cur.Count != 1 || cur.Base != keymap.PresetVSCode {
		t.Fatalf("current state = %+v, want modified VS Code with 1 custom binding", cur)
	}
	if len(w.toasts) != 1 || w.toasts[0].Title != locales.KeymapProfileCorruptFiles(2) {
		t.Fatalf("toasts after first load = %+v, want single corrupt-files toast", w.toasts)
	}
	w.toasts = nil

	// Second load must NOT repeat the corrupt-files toast.
	w.loadKeymapProfiles()
	drain(1)
	if len(w.toasts) != 0 {
		t.Fatalf("second load repeated toast: %+v", w.toasts)
	}

	// 2. Selecting built-in JetBrains with 1 custom override opens 3-button askRequest.
	w.selectBuiltinKeymapPreset(keymap.PresetJetBrains)
	if w.ask == nil || !w.ask.danger || w.ask.alt != locales.KeymapProfileKeepCustom() ||
		w.ask.confirm != locales.KeymapProfileRestoreDefaults() || w.ask.altDo == nil || w.ask.do == nil {
		t.Fatalf("builtin switch askRequest = %+v", w.ask)
	}
	// Choosing "Keep customizations" updates base without clearing keybindings.json.
	keepDo := w.ask.altDo
	w.ask = nil
	keepDo()
	for w.keymapProfiles.loading || w.settingsSaving {
		drain(1)
	}
	if w.set.WorkbenchKeymap != string(keymap.PresetJetBrains) {
		t.Fatalf("WorkbenchKeymap after keepCustom = %q, want jetbrains", w.set.WorkbenchKeymap)
	}
	if user, err := keymap.LoadUser(kbPath); err != nil || len(user) != 1 {
		t.Fatalf("keybindings after keepCustom = %v, %v, want 1 preserved entry", user, err)
	}

	// 3. Applying custom preset SavedOne backs up unsaved override and applies SavedOne.
	savedOne := w.keymapProfiles.profiles[0]
	w.toasts = nil
	w.applyKeymapProfile(savedOne)
	for w.keymapProfiles.busy || w.keymapProfiles.loading || w.settingsSaving {
		drain(1)
	}
	if cur := w.currentKeymapProfileState(); cur.ProfileID != savedOne.ID || cur.Modified {
		t.Fatalf("current state after ApplyProfile = %+v, want ProfileID=%q", cur, savedOne.ID)
	}
	if len(w.keymapProfiles.profiles) != 2 {
		t.Fatalf("profiles after ApplyProfile = %d, want 2 (SavedOne + auto-backup)", len(w.keymapProfiles.profiles))
	}
	if len(w.toasts) == 0 || !strings.Contains(w.toasts[0].Title, savedOne.Name) {
		t.Fatalf("toasts after ApplyProfile = %+v, want applied+backup toast", w.toasts)
	}
	// Selecting already-active custom preset does nothing.
	w.toasts = nil
	w.applyKeymapProfile(savedOne)
	if w.keymapProfiles.busy {
		t.Fatal("applying already active custom preset started work")
	}

	// 4. Selecting built-in VS Code -> Restore defaults clears keybindings.json and switches base.
	w.selectBuiltinKeymapPreset(keymap.PresetVSCode)
	if w.ask == nil || w.ask.do == nil {
		t.Fatal("expected confirmation dialog when switching from custom preset to built-in")
	}
	restoreDo := w.ask.do
	w.ask = nil
	restoreDo()
	for w.keymapProfiles.busy || w.keymapProfiles.loading || w.settingsSaving {
		drain(1)
	}
	if w.set.WorkbenchKeymap != string(keymap.PresetVSCode) {
		t.Fatalf("WorkbenchKeymap after restore = %q, want vscode", w.set.WorkbenchKeymap)
	}
	if cur := w.currentKeymapProfileState(); cur.Count != 0 || cur.Base != keymap.PresetVSCode || cur.Modified {
		t.Fatalf("current state after restore = %+v, want clean VS Code", cur)
	}
	// Selecting active unmodified VS Code does nothing.
	w.selectBuiltinKeymapPreset(keymap.PresetVSCode)
	if w.ask != nil {
		t.Fatal("selecting active unmodified built-in opened a dialog")
	}
	// Selecting JetBrains with Count == 0 switches directly without dialog.
	w.selectBuiltinKeymapPreset(keymap.PresetJetBrains)
	if w.ask != nil || w.set.WorkbenchKeymap != string(keymap.PresetJetBrains) {
		t.Fatalf("direct built-in switch failed: ask=%+v, keymap=%q", w.ask, w.set.WorkbenchKeymap)
	}
	for w.keymapProfiles.loading || w.settingsSaving {
		drain(1)
	}

	// 5. Save form inline error for duplicate name keeps dialog open, then valid save succeeds.
	w.openSaveKeymapProfileForm()
	if w.form == nil {
		t.Fatal("save form did not open")
	}
	d := w.form
	// Simulate concurrent creation of the default name so Save returns ErrProfileDuplicate.
	if _, err := store.Save(locales.KeymapProfileDefaultName(), keymap.PresetVSCode, nil); err != nil {
		t.Fatal(err)
	}
	d.submit()
	for w.keymapProfiles.busy {
		drain(1)
	}
	if w.form != d || d.err != locales.KeymapProfileErrDuplicate() {
		t.Fatalf("after duplicate save: formOpen=%t err=%q, want open with %q",
			w.form == d, d.err, locales.KeymapProfileErrDuplicate())
	}
	// Reload so next save form picks a deduplicated default name ("... 2") and succeeds.
	w.form = nil
	w.loadKeymapProfiles()
	for w.keymapProfiles.loading {
		drain(1)
	}
	w.toasts = nil
	w.openSaveKeymapProfileForm()
	d = w.form
	d.submit()
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	if w.form != nil {
		t.Fatalf("save form stayed open after valid save: err=%q", d.err)
	}
	wantSavedName := locales.KeymapProfileDefaultName() + " 2"
	if len(w.toasts) == 0 || w.toasts[0].Title != locales.KeymapProfileSaved(wantSavedName) {
		t.Fatalf("toasts after valid save = %+v, want saved toast for %q", w.toasts, wantSavedName)
	}

	// 6. Rename form succeeds and closes.
	target := w.keymapProfiles.profiles[0]
	w.openRenameKeymapProfileForm(target)
	if w.form == nil {
		t.Fatal("rename form did not open")
	}
	rd := w.form
	rd.submit()
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	if w.form != nil {
		t.Fatalf("rename form stayed open after valid rename: err=%q", rd.err)
	}

	// 7. Delete confirmation removes profile without touching active keymap.
	w.confirmDeleteKeymapProfile(target)
	if w.ask == nil || !w.ask.danger || w.ask.do == nil {
		t.Fatalf("delete confirmation = %+v, want danger askRequest", w.ask)
	}
	delDo := w.ask.do
	w.ask = nil
	delDo()
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	for _, p := range w.keymapProfiles.profiles {
		if p.ID == target.ID {
			t.Fatalf("deleted profile %q still present after reload", target.ID)
		}
	}
}
