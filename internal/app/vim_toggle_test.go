package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

func TestToggleVimModeActionMenuAndSettings(t *testing.T) {
	if !slices.Contains(keymap.Actions(), actionToggleVimMode) {
		t.Fatalf("keymap.Actions() missing %q", actionToggleVimMode)
	}
	if actionName(actionToggleVimMode) != locales.ActionEditorToggleVimMode() {
		t.Fatalf("actionName(%q) = %q, want %q", actionToggleVimMode, actionName(actionToggleVimMode), locales.ActionEditorToggleVimMode())
	}

	var s settings.Settings
	if ptr := boolSetting(&s, "editor.vimMode"); ptr != &s.EditorVimMode {
		t.Fatal("boolSetting(editor.vimMode) did not return &s.EditorVimMode")
	}

	var editorKeys []settings.KeyInfo
	for _, k := range settings.Keys() {
		if categoryOf(k.Key) == catEditor {
			editorKeys = append(editorKeys, k)
		}
	}
	sorted := sortEditorSettingKeys(editorKeys)
	gotKeys := make([]string, len(sorted))
	for i, k := range sorted {
		gotKeys[i] = k.Key
	}
	cursorIdx := slices.Index(gotKeys, "editor.cursorShape")
	vimIdx := slices.Index(gotKeys, "editor.vimMode")
	if cursorIdx < 0 || vimIdx != cursorIdx+1 {
		t.Fatalf("editor setting order = %v, want editor.vimMode right after editor.cursorShape", gotKeys)
	}

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	w.rebuildKeymap()

	if w.set.EditorVimMode {
		t.Fatal("EditorVimMode should default to false")
	}
	if s := w.shortcut(actionToggleVimMode); !s.IsZero() {
		t.Fatalf("default shortcut for %q = %q, want none", actionToggleVimMode, s.Text)
	}

	var foundCmd *omniCommand
	for _, cmd := range w.omniCommands() {
		if cmd.action == actionToggleVimMode {
			copyCmd := cmd
			foundCmd = &copyCmd
			break
		}
	}
	if foundCmd == nil || foundCmd.disabled || foundCmd.name != locales.ActionEditorToggleVimMode() {
		t.Fatalf("command palette entry for %q = %+v", actionToggleVimMode, foundCmd)
	}

	checkMenuChecked := func(want bool) {
		t.Helper()
		appEntries := w.appSelectionMenuEntries()
		appEntry, ok := findMenuEntry(appEntries, locales.MenuActionVimMode())
		if !ok || appEntry.Checked != want || appEntry.Do == nil {
			t.Fatalf("app Selection menu Vim Mode = (%+v, %v), want checked=%v", appEntry, ok, want)
		}
		nativeItems := w.nativeSelectionMenuItems()
		nativeItem := findNativeItem(nativeItems, locales.MenuActionVimMode())
		if nativeItem == nil || nativeItem.Checked != want || nativeItem.Click == nil {
			t.Fatalf("native Selection menu Vim Mode = %+v, want checked=%v", nativeItem, want)
		}
		if w.nativeMenuState().vimMode != want {
			t.Fatalf("nativeMenuState().vimMode = %v, want %v", w.nativeMenuState().vimMode, want)
		}
	}

	checkMenuChecked(false)

	// Toggle via command palette.
	foundCmd.run()
	if !w.set.EditorVimMode {
		t.Fatal("command palette did not enable EditorVimMode")
	}
	checkMenuChecked(true)

	// Toggle via app menu entry.
	appEntry, _ := findMenuEntry(w.appSelectionMenuEntries(), locales.MenuActionVimMode())
	appEntry.Do()
	if w.set.EditorVimMode {
		t.Fatal("app menu did not disable EditorVimMode")
	}
	checkMenuChecked(false)

	// Toggle via macOS native menu item.
	nativeItem := findNativeItem(w.nativeSelectionMenuItems(), locales.MenuActionVimMode())
	nativeItem.Click(nativeItem, nil)
	if !w.set.EditorVimMode {
		t.Fatal("native menu did not enable EditorVimMode")
	}
	checkMenuChecked(true)

	// Toggle via settings field + commitSettings (as the settings switch does).
	w.set.EditorVimMode = false
	w.commitSettings()
	checkMenuChecked(false)
}

func TestToggleVimModeHotSwitchAndCustomShortcut(t *testing.T) {
	dir := t.TempDir()
	kbPath := filepath.Join(dir, keybindingsFile)
	if err := os.WriteFile(kbPath, []byte(`[{"key":"mod+shift+v","command":"editor.toggleVimMode"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tab := makeEditorTab(1, "note.txt", "alpha\nbeta\ngamma")
	w := New(Options{UserData: dir, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	w.rebuildKeymap()
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id
	tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }

	custom, _ := w.toggleVimModeMenuEntry()
	native := w.toggleVimModeNativeItem()
	if custom.Shortcut == "" || custom.Shortcut != w.shortcut(actionToggleVimMode).Text ||
		native.Accelerator != "Shift+Cmd+V" {
		t.Fatalf("menu shortcut mismatch: custom=%+v native=%+v", custom, native)
	}

	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)

	// Initially disabled: 'j' inserts text.
	tt.Type("j")
	if got := tab.st.Buffer.String(); got != "jalpha\nbeta\ngamma" {
		t.Fatalf("expected 'j' to insert while Vim disabled, got %q", got)
	}

	// Press custom shortcut Mod+Shift+V to enable Vim mode.
	tt.Key(ui.Super|ui.Shift, ui.KeyV)
	if !w.set.EditorVimMode {
		t.Fatal("custom shortcut did not enable EditorVimMode")
	}
	if status := w.vimStatus(w.vimViewID(tab)); !status.Active || status.Mode != vim.Normal {
		t.Fatalf("expected active Normal mode after hot enable, got %+v", status)
	}

	// 'j' now moves down to line 2 without inserting text.
	tt.Type("j")
	if pos := tab.st.Buffer.Snapshot().Pos(tab.st.Cursor()); pos.Line != 1 {
		t.Fatalf("expected 'j' in Normal mode to move to line 1, got %+v", pos)
	}
	if got := tab.st.Buffer.String(); got != "jalpha\nbeta\ngamma" {
		t.Fatalf("Normal mode 'j' unexpectedly edited text: %q", got)
	}

	// Switching keymap preset preserves EditorVimMode.
	next := w.set
	next.WorkbenchKeymap = string(keymap.PresetJetBrains)
	w.applySettings(next)
	tt.Frame()
	if !w.set.EditorVimMode || w.vimStatus(w.vimViewID(tab)).Mode != vim.Normal {
		t.Fatalf("changing keymap preset altered Vim mode: enabled=%v status=%+v", w.set.EditorVimMode, w.vimStatus(w.vimViewID(tab)))
	}

	// Press custom shortcut again to disable Vim mode; 'j' inserts again.
	tt.Key(ui.Super|ui.Shift, ui.KeyV)
	if w.set.EditorVimMode || w.vimStatus(w.vimViewID(tab)).Enabled {
		t.Fatal("custom shortcut did not disable EditorVimMode")
	}
	before := tab.st.Buffer.String()
	tt.Type("j")
	if got := tab.st.Buffer.String(); got == before {
		t.Fatalf("expected 'j' to insert after disabling Vim mode, buffer stayed %q", got)
	}
}
