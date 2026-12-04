package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestVimHostChangeCancelsPrefix(t *testing.T) {
	for _, change := range []string{"Home", "peer edit"} {
		t.Run(change, func(t *testing.T) {
			tab := makeEditorTab(1, "prefix.txt", "one two\n")
			w, _ := vimTestWorkbench(tab)
			tt := vimRoutingTester(w)
			tt.ClickAt(110, 10)
			tab.st.Select(4, 4)
			tt.TypeKey(0, ui.KeyD, "d")
			if w.vimStatus(w.vimViewID(tab)).PendingKeys != "d" {
				t.Fatal("d did not start a Vim operator")
			}
			want := "one two\n"
			head := 4
			if change == "Home" {
				tt.Key(0, ui.KeyHome)
				if tab.st.Cursor() != 0 {
					t.Fatal("Home did not move to the native line start")
				}
			} else {
				tab.st.Buffer.Edit(editor.Edit{Start: len(want), End: len(want), Text: "three"})
				want += "three"
				head = 8
			}
			tt.TypeKey(0, ui.KeyW, "w")
			if got := tab.st.Buffer.String(); got != want || tab.st.Cursor() != head {
				t.Fatalf("w after %s: text %q, caret %d, want %q at %d", change, got, tab.st.Cursor(), want, head)
			}
		})
	}
}

func TestVimSplitInputBeforeFocusFrame(t *testing.T) {
	left := makeEditorTab(1, "split.txt", "one\ntwo\nthree")
	w, _ := vimTestWorkbench(left)
	w.splitTab(left.id)
	right := w.activeTab()
	var tt *ui.Tester
	var send, staleFocus bool
	tt = vimRoutingTesterWithInput(w, func(tab *docTab, ev ui.InputEvent) bool {
		if tab == right && ev.Kind == ui.InputText {
			staleFocus = !right.st.Focused()
		}
		if tab == right && ev.Kind == ui.InputPointerDown && send {
			// MyGo has moved its event focus, but has not rebuilt the editor.
			send = false
			tt.Type("j")
			return true
		}
		return false
	})
	tt.ClickAt(110, 10)
	right.st.Select(0, 0)
	send = true
	tt.ClickAt(470, 10)
	if !staleFocus || w.activeTab() != right || right.st.Cursor() != 4 || right.st.Buffer.String() != "one\ntwo\nthree" {
		t.Fatalf("early split input: stale focus %v, active %d, caret %d, text %q",
			staleFocus, w.activeTab().id, right.st.Cursor(), right.st.Buffer.String())
	}
}

func TestVimColumnChordKeepsTextOwnership(t *testing.T) {
	tab := makeEditorTab(1, "column.txt", "one two")
	w, _ := vimTestWorkbench(tab)
	w.applySettings(w.set)
	w.keys = keymap.New(w.goos, nil, []keymap.Binding{
		{Keys: "alt+k i", Action: actionToggleColumnSelection},
	})
	w.keyIdx = indexKeys(w.keys, w.goos)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	tt.Key(ui.Alt, ui.KeyK)
	tt.TypeKey(0, ui.KeyI, "i")
	if !w.vimColumnMode() || tab.st.Buffer.String() != "one two" {
		t.Fatalf("column chord: column %v, text %q", w.vimColumnMode(), tab.st.Buffer.String())
	}
	tt.Type("j")
	if got := tab.st.Buffer.String(); got != "jone two" {
		t.Fatalf("new text after release = %q", got)
	}
}

func TestVimShortcutTailsKeepTextOwnership(t *testing.T) {
	t.Run("VS Code Windows Save All in Insert", func(t *testing.T) {
		tab := makeEditorTab(1, "windows.txt", "one two")
		w, _ := vimTestWorkbench(tab)
		w.goos = "windows"
		w.rebuildKeymap()
		calls := 0
		w.cmds["file.saveAll"] = func() { calls++ }
		tt := vimRoutingTester(w)
		tt.ClickAt(110, 10)
		tab.st.Select(0, 0)
		tt.TypeKey(0, ui.KeyI, "i")
		tt.Key(ui.Ctrl, ui.KeyK)
		tt.TypeKey(0, ui.KeyS, "s")
		if calls != 1 || tab.st.Buffer.String() != "one two" {
			t.Fatalf("Save All ran %d times, text %q", calls, tab.st.Buffer.String())
		}
		tt.TypeKey(0, ui.KeyS, "s")
		if got := tab.st.Buffer.String(); got != "sone two" {
			t.Fatalf("fresh s in Insert = %q", got)
		}
	})

	t.Run("macOS Alt tap then Alt+J", func(t *testing.T) {
		tab := makeEditorTab(1, "mac.txt", "one two")
		w, _ := vimTestWorkbench(tab)
		w.goos = "darwin"
		w.keys = keymap.New(w.goos, nil, []keymap.Binding{{Keys: "alt alt+j", Action: "file.save"}})
		w.keyIdx = indexKeys(w.keys, w.goos)
		calls := 0
		w.cmds["file.save"] = func() { calls++ }
		tt := vimRoutingTester(w)
		tt.ClickAt(110, 10)
		tab.st.Select(0, 0)
		tt.TypeKey(0, ui.KeyR, "r")
		tt.CodeDown(ui.Alt, ui.CodeAltLeft)
		tt.Advance(30 * time.Millisecond)
		tt.CodeUp(0, ui.CodeAltLeft)
		tt.CodeDown(ui.Alt, ui.CodeAltLeft)
		tt.TypeKey(ui.Alt, ui.KeyJ, "∆")
		tt.CodeUp(0, ui.CodeAltLeft)
		if calls != 1 || tab.st.Buffer.String() != "one two" {
			t.Fatalf("Save ran %d times, text %q", calls, tab.st.Buffer.String())
		}
	})
}

func TestVimCommandModeBlocksExplicitCompletion(t *testing.T) {
	for _, mode := range []string{"", "v", "V", "i"} {
		t.Run(mode, func(t *testing.T) {
			tab := makeEditorTab(1, "complete.go", "ret")
			w, q := vimTestWorkbench(tab)
			w.set.EditorBuiltinSnippets = false
			tab.st.OnCompletion = func(req editor.CompletionRequest) { w.requestCompletion(tab, req) }
			tt := vimRoutingTester(w)
			tt.ClickAt(110, 10)
			tab.st.Select(3, 3)
			if mode != "" {
				tt.Type(mode)
			}
			if mode == "i" {
				tab.st.Select(3, 3)
			}
			gen := tab.comp.gen
			tt.Key(ui.Ctrl, ui.KeySpace)
			if mode == "i" {
				if tab.comp.gen != gen+1 {
					t.Fatal("Insert did not start an explicit completion")
				}
				q.runOne(t)
				tt.Key(0, ui.KeyDown)
				tt.Key(0, ui.KeyEnter)
				if got := tab.st.Buffer.String(); got != "return" {
					t.Fatalf("Insert did not accept the Go completion: %q", got)
				}
				return
			}
			if mode != "" {
				// MyGo normally declines requests while text is selected.
				// Exercise the workbench gate too, for requests already delivered.
				w.requestCompletion(tab, editor.CompletionRequest{Version: tab.st.Buffer.Version(), Offset: 3, Prefix: "ret", Explicit: true})
			}
			if tab.comp.gen != gen {
				t.Fatal("Vim command mode started an explicit completion")
			}
		})
	}
}
