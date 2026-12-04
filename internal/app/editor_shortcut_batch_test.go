package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestEditorShortcutTextBeforeFrame(t *testing.T) {
	for _, tc := range []struct {
		name, goos, binding, action string
		vim, column, insert         bool
		press                       func(*ui.Tester, func(func()))
	}{
		{
			name: "leave column mode", goos: "darwin", binding: "alt+k i",
			action: actionToggleColumnSelection, vim: true, column: true,
			press: func(tt *ui.Tester, batch func(func())) {
				batch(func() { tt.TypeKey(ui.Alt, ui.KeyK, "˚") })
				batch(func() { tt.TypeKey(0, ui.KeyI, "i") })
			},
		},
		{
			name: "VS Code Save All with Vim off", goos: "windows", action: "file.saveAll",
			press: func(tt *ui.Tester, batch func(func())) {
				tt.Key(ui.Ctrl, ui.KeyK)
				batch(func() { tt.TypeKey(0, ui.KeyS, "s") })
			},
		},
		{
			name: "Option chord in Insert", goos: "darwin", binding: "alt+k i",
			action: actionToggleColumnSelection, vim: true, insert: true,
			press: func(tt *ui.Tester, batch func(func())) {
				batch(func() { tt.TypeKey(ui.Alt, ui.KeyK, "˚") })
				batch(func() { tt.TypeKey(0, ui.KeyI, "i") })
			},
		},
		{
			name: "Option Save in Insert", goos: "darwin", binding: "alt+j",
			action: "file.save", vim: true, insert: true,
			press: func(tt *ui.Tester, batch func(func())) {
				batch(func() { tt.TypeKey(ui.Alt, ui.KeyJ, "∆") })
			},
		},
		{
			name: "AltGr app binding", goos: "windows", binding: "ctrl+alt+x",
			action: "file.save", vim: true, insert: true,
			press: func(tt *ui.Tester, batch func(func())) {
				batch(func() { tt.TypeKey(ui.Ctrl|ui.Alt, ui.KeyX, "ł") })
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const text = "one two"
			tab := makeEditorTab(1, "shortcut.txt", text)
			w := setupSplitWorkbench(tab)
			w.goos = tc.goos
			w.set.EditorVimMode = tc.vim
			if tc.column {
				w.set.EditorSelectionMode = "column"
			}
			w.applySettings(w.set)
			w.rebuildKeymap()
			if tc.binding != "" {
				w.keys = keymap.New(w.goos, nil, []keymap.Binding{{Keys: tc.binding, Action: tc.action}})
				w.keyIdx = indexKeys(w.keys, w.goos)
			}
			calls := 0
			w.cmds[tc.action] = func() {
				calls++
				if tc.action == actionToggleColumnSelection {
					w.toggleColumnSelectionMode()
				}
			}
			tt, batch := shortcutBatchTester(t, w)
			tt.ClickAt(110, 10)
			tab.st.Select(0, 0)
			if tc.insert {
				tt.TypeKey(0, ui.KeyI, "i")
			}
			tc.press(tt, batch)
			if got := tab.st.Buffer.String(); calls != 1 || got != text {
				t.Fatalf("shortcut ran %d times, text = %q", calls, got)
			}
			if tc.action == actionToggleColumnSelection && w.vimColumnMode() == tc.column {
				t.Fatal("column selection mode did not toggle")
			}
			if !tc.vim || w.vimColumnMode() || tc.insert {
				batch(func() { tt.TypeKey(ui.Ctrl|ui.Alt, ui.KeyF, "ą") })
				if got := tab.st.Buffer.String(); got != "ą"+text {
					t.Fatalf("unbound layout text = %q", got)
				}
			}
		})
	}
}

func TestEditorShortcutTextUsesEventTab(t *testing.T) {
	const text = "one two"
	left := makeEditorTab(1, "split.txt", text)
	w := setupSplitWorkbench(left)
	w.splitTab(left.id)
	right := w.activeTab()
	w.keys = keymap.New(w.goos, nil, []keymap.Binding{{Keys: "alt+j", Action: "file.save", When: "editorFocus"}})
	w.keyIdx = indexKeys(w.keys, w.goos)
	calls := 0
	w.cmds["file.save"] = func() { calls++ }
	tt, batch := shortcutBatchTester(t, w)
	tt.ClickAt(110, 10)
	batch(func() {
		tt.ClickAt(470, 10)
		if w.activeTab() != left {
			t.Fatal("fixture activated the split before the new editor received input")
		}
		tt.TypeKey(ui.Alt, ui.KeyJ, "∆")
	})
	if got := right.st.Buffer.String(); got != text || calls != 1 {
		t.Fatalf("new split got text %q, save ran %d times", got, calls)
	}
}

// MyGo v0.10.0 ignores nested runFrame calls. Dispatch TypeKey while a
// frame is already building to deliver its real KeyPressed, TextInput and
// KeyReleased events without settling between them.
func shortcutBatchTester(t *testing.T, w *Workbench) (*ui.Tester, func(func())) {
	t.Helper()
	view := vimRoutingView(w, nil)
	var events func()
	builds := 0
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		if events != nil {
			send := events
			events = nil
			before := builds
			send()
			if builds != before {
				t.Fatal("MyGo ran a frame between the batched input events")
			}
		}
		view(c)
	}, 720, 300)
	return tt, func(send func()) {
		events = send
		tt.Frame()
		tt.Frame()
	}
}
