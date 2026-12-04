package app

import (
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

func vimRoutingTester(w *Workbench) *ui.Tester {
	return vimRoutingTesterWithInput(w, nil)
}

func vimRoutingTesterWithInput(w *Workbench, input func(*docTab, ui.InputEvent) bool) *ui.Tester {
	return ui.NewTester(vimRoutingView(w, input), 720, 300)
}

func vimRoutingView(w *Workbench, input func(*docTab, ui.InputEvent) bool) func(*ui.Context) {
	return func(c *ui.Context) {
		w.services = c.Services()
		w.declareKeys(c)
		ui.Column(c).Fill().AlignItems(ui.Stretch).ObserveInput(func(ev ui.InputEvent) { w.observeWindowInput(c, ev) }).Children(func() {
			ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				for group := range w.editorHandles {
					tab := w.activeTabIn(group)
					if tab == nil || tab.st == nil {
						continue
					}
					if tab.editorHandle.Focused(c) && w.activeGroup != group {
						w.setActiveGroup(group)
					}
					tab.st.OnInput = func(ev ui.InputEvent) bool {
						return input != nil && input(tab, ev) || w.editorInputFor(tab, ev)
					}
					w.configureVimInput(tab)
					e := editor.View(c.Key(tab.id), tab.st).Bind(&tab.editorHandle).Grow(1).MinWidth(0).Label("Document")
					w.vimReadOnlyInput(tab, e)
				}
			})
			ui.PrimaryButton(c.Key("other"), "Other control")
		})
		w.syncVimFocus(c)
	}
}

func TestVimInputRouting(t *testing.T) {
	tab := makeEditorTab(1, "plain.txt", "a0\nb1\nc2\nd3\n")
	w, _ := vimTestWorkbench(tab)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	for i, input := range []func(){
		func() {
			tt.KeyDown(ui.KeyJ)
			if tab.st.Cursor() != 0 {
				t.Fatal("KeyDown moved before its layout text")
			}
			tt.Type("j")
			tt.KeyUp(ui.KeyJ)
		},
		func() { tt.Type("j") },
		func() { tt.TypeKey(ui.Alt|ui.Ctrl, ui.KeyJ, "j") },
	} {
		input()
		if head := tab.st.Cursor(); head != (i+1)*3 {
			t.Fatalf("j sequence %d at byte %d", i, head)
		}
	}
	tt.Type("??")
	tt.TypeKey(ui.Shift, ui.KeyG, "G")
	for _, key := range []ui.Key{ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter, ui.KeyTab} {
		tt.Key(0, key)
	}
	if text := tab.st.Buffer.String(); text != "a0\nb1\nc2\nd3\n" {
		t.Fatalf("Normal edited via undefined input: %q", text)
	}
	tab.st.Select(0, 0)
	tt.TypeKey(0, ui.KeyI, "i")
	if v := w.vimStatus(w.vimViewID(tab)); v.Mode != vim.Insert || tab.st.Buffer.String()[0] != 'a' {
		t.Fatalf("i did not enter Insert cleanly: %+v, %q", v, tab.st.Buffer.String())
	}
	tt.Type("X")
	tt.Key(0, ui.KeyEscape)
	tt.Type("d")
	tt.Type("d")
	if text := tab.st.Buffer.String(); text != "b1\nc2\nd3\n" {
		t.Fatalf("dd after leaving Insert = %q", text)
	}
	tt.Type("u")
	if text := tab.st.Buffer.String(); !strings.HasPrefix(text, "Xa0\n") {
		t.Fatalf("u = %q", text)
	}
	tt.Key(ui.Ctrl, ui.KeyR)
	if text := tab.st.Buffer.String(); text != "b1\nc2\nd3\n" {
		t.Fatalf("Ctrl+R = %q", text)
	}
}

func TestVimCtrlPrecedence(t *testing.T) {
	for _, preset := range []keymap.Preset{keymap.PresetVSCode, keymap.PresetJetBrains} {
		for _, visual := range []string{"", "v", "V"} {
			t.Run(string(preset)+"/"+visual, func(t *testing.T) {
				tab := makeEditorTab(1, "a", strings.Repeat("one two\n", 60))
				w, _ := vimTestWorkbench(tab)
				w.goos = "linux"
				w.keys = keymap.New(w.goos, keymap.PresetDefaults(preset, w.goos), []keymap.Binding{
					{Keys: "alt+k ctrl+r", Action: "file.new"},
				})
				w.keyIdx = indexKeys(w.keys, w.goos)
				calls := 0
				for _, action := range []string{actionProjectOpenRecent, "editor.replace", "file.new"} {
					w.cmds[action] = func() { calls++ }
				}
				tt := vimRoutingTester(w)
				tt.ClickAt(110, 10)
				tab.st.Select(0, 0)
				if visual != "" {
					tt.Type(visual)
				}
				tt.Type("2")
				tt.Key(ui.Ctrl, ui.KeyD)
				status := w.vimStatus(w.vimViewID(tab))
				if status.ScrollLines != 2 || tab.st.Buffer.Snapshot().Pos(status.Cursor.Head).Line != 2 {
					t.Fatalf("counted Ctrl+D = %+v", status)
				}
				tt.Key(ui.Ctrl, ui.KeyU)
				if status = w.vimStatus(w.vimViewID(tab)); status.Cursor.Head != 0 || status.ScrollLines != 2 {
					t.Fatalf("Ctrl+U = %+v", status)
				}
				if visual != "" {
					tt.Key(0, ui.KeyEscape)
				}
				tab.st.Buffer.Edit(editor.Edit{Text: "a"})
				tab.st.Buffer.Edit(editor.Edit{Text: "b"})
				tab.st.Run(editor.Undo)
				tab.st.Run(editor.Undo)
				if visual != "" {
					tt.Type(visual)
				}
				tt.Key(ui.Alt, ui.KeyK)
				if len(w.pending) != 1 {
					t.Fatal("app chord prefix did not start")
				}
				tt.Key(ui.Ctrl, ui.KeyR)
				if text := tab.st.Buffer.String(); !strings.HasPrefix(text, "aone") || len(w.pending) != 0 || calls != 0 {
					t.Fatalf("Ctrl+R got %.12q, prefix %v, app calls %d", text, w.pending, calls)
				}
			})
		}
	}
}

func TestVimPlatformEditingShortcuts(t *testing.T) {
	for _, preset := range []keymap.Preset{keymap.PresetVSCode, keymap.PresetJetBrains} {
		t.Run(string(preset), func(t *testing.T) {
			tab := makeEditorTab(1, "file.txt", "one\ntwo")
			w, _ := vimTestWorkbench(tab)
			w.goos = runtime.GOOS
			w.keys = keymap.New(w.goos, keymap.PresetDefaults(preset, w.goos), []keymap.Binding{
				{Keys: "alt+k i", Action: "file.new"},
			})
			w.keyIdx = indexKeys(w.keys, w.goos)
			calls := map[string]int{}
			for _, action := range []string{"file.save", "editor.find", "file.new"} {
				w.cmds[action] = func() { calls[action]++ }
			}
			tt := vimRoutingTester(w)
			tt.ClickAt(110, 10)
			tt.Key(ui.Cmd, ui.KeyS)
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Key(ui.Alt, ui.KeyK)
			tt.TypeKey(0, ui.KeyI, "i")
			if calls["file.save"] != 1 || calls["editor.find"] != 1 || calls["file.new"] != 1 {
				t.Fatalf("app actions = %v", calls)
			}
			if status := w.vimStatus(w.vimViewID(tab)); status.Mode != vim.Normal {
				t.Fatal("text from app chord entered Insert")
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(ui.Cmd, ui.KeyC)
			if got := tt.Clipboard(); got != "one\ntwo" {
				t.Fatalf("Mod+A/C clipboard = %q", got)
			}
			tt.Key(ui.Cmd, ui.KeyX)
			if got := tab.st.Buffer.String(); got != "" {
				t.Fatalf("Mod+X text = %q", got)
			}
			tt.Key(ui.Cmd, ui.KeyV)
			tt.Key(ui.Cmd, ui.KeyZ)
			if got := tab.st.Buffer.String(); got != "" {
				t.Fatalf("Mod+V/Z text = %q", got)
			}
			redo := ui.KeyZ
			mods := ui.Cmd | ui.Shift
			if runtime.GOOS == "windows" {
				mods, redo = ui.Ctrl, ui.KeyY
			}
			tt.Key(mods, redo)
			if got := tab.st.Buffer.String(); got != "one\ntwo" {
				t.Fatalf("platform redo text = %q", got)
			}
			tab.st.Run(editor.SelectAll)
			tt.Command("cut")
			tt.Command("undo")
			if got := tab.st.Buffer.String(); got != "one\ntwo" {
				t.Fatalf("menu cut/undo did not run exactly once: %q", got)
			}
		})
	}
	t.Run("application and native chord prefixes", func(t *testing.T) {
		tab := makeEditorTab(1, "file.txt", "abc")
		w, _ := vimTestWorkbench(tab)
		w.goos = "linux"
		w.keys = keymap.New(w.goos, keymap.PresetDefaults(keymap.PresetVSCode, w.goos), nil)
		w.keyIdx = indexKeys(w.keys, w.goos)
		calls := 0
		w.cmds["file.saveAll"] = func() { calls++ }
		tab.st.Bindings = []editor.Binding{
			{Mods: ui.Alt, Key: ui.KeyL, ThenKey: ui.KeyI, Command: editor.SelectAll},
			{Mods: ui.Alt, Key: ui.KeyL, ThenMods: ui.Ctrl, ThenKey: ui.KeyR, Command: editor.Delete},
		}
		tt := vimRoutingTester(w)
		tt.ClickAt(110, 10)
		tt.Key(ui.Ctrl, ui.KeyK)
		tt.TypeKey(0, ui.KeyS, "s")
		if calls != 1 {
			t.Fatalf("Save All calls = %d", calls)
		}
		tt.Key(ui.Alt, ui.KeyL)
		tt.TypeKey(0, ui.KeyI, "i")
		if tab.st.Selection().Empty() || w.vimViewFor(tab).session.Status().Mode != vim.Normal {
			t.Fatal("native chord did not select all or its text entered Vim")
		}
		tab.st.Buffer.Edit(editor.Edit{Text: "x"})
		tab.st.Run(editor.Undo)
		tt.Key(ui.Alt, ui.KeyL)
		tt.Key(ui.Ctrl, ui.KeyR)
		if got := tab.st.Buffer.String(); got != "xabc" {
			t.Fatalf("native chord took Ctrl+R: %q", got)
		}
		tt.Key(ui.Alt, ui.KeyL)
		tt.Key(0, ui.KeyEscape)
		tt.TypeKey(0, ui.KeyI, "i")
		if status := w.vimStatus(w.vimViewID(tab)); status.Mode != vim.Insert {
			t.Fatal("native prefix survived Escape")
		}
	})
}
