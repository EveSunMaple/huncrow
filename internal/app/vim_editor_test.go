package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/vim"
)

func vimTestWorkbench(tabs ...*docTab) (*Workbench, *uiQueue) {
	w := setupSplitWorkbench(tabs...)
	w.set.EditorVimMode = true
	q := newUIQueue()
	w.updateFn = q.enqueue
	return w, q
}

func vimKeys(t *testing.T, w *Workbench, tab *docTab, keys string) {
	t.Helper()
	v := w.vimViewFor(tab)
	for _, char := range keys {
		req, used := v.session.Feed(vim.Key{Text: string(char)})
		if !used {
			t.Fatalf("Vim did not consume %q", char)
		}
		if err := w.executeVim(tab, req); err != nil {
			t.Fatal(err)
		}
	}
}

func vimEx(w *Workbench, tab *docTab, text string) error {
	return w.executeVim(tab, vim.Request{Kind: vim.RequestAction, PromptText: text})
}

func vimFile(t *testing.T, text string) *docTab {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.go")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := document.Load(path, document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tab := makeEditorTab(1, path, doc.Text)
	tab.stamp = doc.Stamp
	tab.eol, tab.savedEOL = doc.EOL, doc.EOL
	tab.enc, tab.savedEnc = doc.Encoding, doc.Encoding
	return tab
}

func TestVimEditorApply(t *testing.T) {
	t.Run("edit history uses shared buffer and saves CRLF", func(t *testing.T) {
		tab := vimFile(t, "abcé\r\ndef\r\n")
		w, q := vimTestWorkbench(tab)
		w.splitTab(tab.id)
		peer := w.activeTab()
		w.activate(tab.id, false)
		v, pv := w.vimViewFor(tab), w.vimViewFor(peer)
		if v == pv || v.Read().BufferID == 0 || v.Read().BufferID != pv.Read().BufferID {
			t.Fatal("split needs distinct view identity and shared buffer identity")
		}
		vimKeys(t, w, tab, "3x")
		if got := peer.st.Buffer.String(); got != "é\ndef\n" || !tab.dirty() || !peer.dirty() || tab.st.Cursor() != 0 {
			t.Fatalf("edit got %q, dirty %v/%v, head %d", got, tab.dirty(), peer.dirty(), tab.st.Cursor())
		}
		w.activate(peer.id, false)
		peer.st.Select(1, 2)
		vimKeys(t, w, peer, "u")
		if got := tab.st.Buffer.String(); got != "abcé\ndef\n" || tab.dirty() ||
			tab.st.Buffer.CanUndo() || peer.st.Selection().Anchor != peer.st.Selection().Head {
			t.Fatalf("undo got %q, dirty %v, selection %+v", got, tab.dirty(), peer.st.Selection())
		}
		if err := vimEx(w, peer, "redo"); err != nil {
			t.Fatal(err)
		}
		if got := tab.st.Buffer.String(); got != "é\ndef\n" || tab.st.Buffer.CanRedo() || peer.st.Cursor() != 0 {
			t.Fatalf("redo got %q, head %d", got, peer.st.Cursor())
		}
		if err := vimEx(w, peer, "w"); err != nil {
			t.Fatal(err)
		}
		pumpUpdatesUntil(t, q.ch, func() bool { return !peer.saving })
		disk, err := os.ReadFile(tab.path)
		if err != nil || string(disk) != "é\r\ndef\r\n" || tab.dirty() || peer.dirty() {
			t.Fatalf("persisted %q, %v, dirty %v/%v", disk, err, tab.dirty(), peer.dirty())
		}
	})
	t.Run("rejects stale and read-only writes before changing anything", func(t *testing.T) {
		tab := makeEditorTab(1, "a", "α\nbeta")
		w, _ := vimTestWorkbench(tab)
		v := w.vimViewFor(tab)
		frame := v.Read()
		change := vim.Change{BufferID: frame.BufferID, Version: frame.Text.Version(), Start: 1, End: 2}
		if err := v.Apply(change); err == nil {
			t.Fatal("apply accepted a range splitting UTF-8")
		}
		tab.st.SetSelections(editor.Selection{Anchor: 0, Head: 2}, editor.Selection{Anchor: 6, Head: 4})
		want := tab.st.Selections()
		if _, err := v.OpenLine(true, frame); err == nil || !slices.Equal(want, tab.st.Selections()) {
			t.Fatalf("stale OpenLine changed selections: %v, %v", err, tab.st.Selections())
		}
		frame = v.Read()
		tab.st.ReadOnly = true
		change.Start = 0
		if err := v.Apply(change); err == nil {
			t.Fatal("apply bypassed read-only")
		}
		if _, err := v.OpenLine(false, frame); err == nil {
			t.Fatal("OpenLine bypassed read-only")
		}
		if _, ok := v.History(false); ok || tab.st.Buffer.CanUndo() || !slices.Equal(want, tab.st.Selections()) {
			t.Fatal("rejected operations changed text history or selections")
		}
		tab.st.Buffer = editor.NewBuffer("new")
		if v.Read().BufferID != 0 || w.vimViewFor(tab).Read().BufferID == frame.BufferID {
			t.Fatal("buffer replacement reused the old binding")
		}
	})
	t.Run("native open line uses only reversed primary head", func(t *testing.T) {
		for _, above := range []bool{false, true} {
			tab := makeEditorTab(1, "a.go", "func f() {\n\tprintln(1)\n}\n")
			w, _ := vimTestWorkbench(tab)
			v := w.vimViewFor(tab)
			snapshot := tab.st.Buffer.Snapshot()
			end := snapshot.Len()
			primary := editor.Selection{Anchor: snapshot.LineStart(2), Head: 1}
			tab.st.SetSelections(editor.Selection{Anchor: end, Head: end}, primary)
			frame := v.Read()
			if frame.SelectionCount != 2 || frame.Primary != vim.Selection(primary) {
				t.Fatalf("test needs a reversed primary selection across lines: %+v", frame)
			}
			head, err := v.OpenLine(above, frame)
			want, at := "func f() {\n\t\n\tprintln(1)\n}\n", 12
			if above {
				want, at = "\nfunc f() {\n\tprintln(1)\n}\n", 0
			}
			if err != nil || head != at || tab.st.Buffer.String() != want || len(tab.st.Selections()) != 1 {
				t.Fatalf("open above=%v = %q, head %d, selections %v, %v", above, tab.st.Buffer.String(), head, tab.st.Selections(), err)
			}
			if _, ok := v.History(false); !ok || tab.st.Buffer.CanUndo() {
				t.Fatal("one open line should create exactly one undo step")
			}
		}
	})
	t.Run("change and native insertion are separate steps", func(t *testing.T) {
		tab := makeEditorTab(1, "a", "one two")
		w, _ := vimTestWorkbench(tab)
		vimKeys(t, w, tab, "cw")
		tab.st.Insert("new")
		session := &w.vimViewFor(tab).session
		exit, _ := session.Feed(vim.Key{Kind: vim.KeyEscape})
		if err := w.executeVim(tab, exit); err != nil {
			t.Fatal(err)
		}
		vimKeys(t, w, tab, "u")
		if got := tab.st.Buffer.String(); got != " two" {
			t.Fatalf("first undo = %q", got)
		}
		vimKeys(t, w, tab, "u")
		if got := tab.st.Buffer.String(); got != "one two" {
			t.Fatalf("second undo = %q", got)
		}
	})
}

func TestVimSearchGeneration(t *testing.T) {
	t.Run("command input loses focus to Git history", testVimSearchPromptFocus)
	for _, what := range []string{"move", "edit", "native input", "switch away and back", "disable", "replace", "close"} {
		t.Run(what, func(t *testing.T) {
			tab := makeEditorTab(1, "a", "one two")
			other := makeEditorTab(2, "b", "other")
			w, q := vimTestWorkbench(tab, other)
			v := w.vimViewFor(tab)
			req := vim.Request{Kind: vim.RequestSearch, Direction: vim.Forward, PromptText: "two"}
			if err := w.executeVim(tab, req); err != nil {
				t.Fatal(err)
			}
			switch what {
			case "move":
				tab.st.Select(1, 1)
			case "edit":
				tab.st.Buffer.Set("new two")
			case "native input":
				w.cancelVimInput(tab, ui.InputEvent{Kind: ui.InputKeyDown})
			case "switch away and back":
				w.activate(other.id, false)
				w.activate(tab.id, false)
			case "disable":
				old := w.set
				w.set.EditorVimMode = false
				w.settingsChanged(old, w.set)
			case "replace":
				tab.st.Buffer = editor.NewBuffer("different two")
			case "close":
				w.closeTabs([]int{tab.id})
			}
			want := tab.st.Selection()
			q.runOne(t)
			if status := v.session.Status(); status.Searching || status.Match != nil || status.Message.Code != "" || tab.st.Selection() != want {
				t.Fatalf("stale search moved or reported: %+v, %v", status, tab.st.Selection())
			}
		})
	}
	tab := makeEditorTab(1, "a", "( one two two )\n")
	w, q := vimTestWorkbench(tab)
	vimKeys(t, w, tab, "%")
	q.runOne(t)
	if tab.st.Cursor() != len("( one two two ") {
		t.Fatalf("pair motion head = %d", tab.st.Cursor())
	}
	vimKeys(t, w, tab, "/")
	session := &w.vimViewFor(tab).session
	session.SetPromptText("two")
	req, _ := session.SubmitPrompt()
	if err := w.executeVim(tab, req); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		key  string
		head int
	}{{"", 6}, {"n", 10}, {"N", 6}} {
		vimKeys(t, w, tab, step.key)
		q.runOne(t)
		if status := session.Status(); status.Match == nil || status.Searching || tab.st.Cursor() != step.head {
			t.Fatalf("search %q at %d, status %+v", step.key, tab.st.Cursor(), status)
		}
	}
}

func testVimSearchPromptFocus(t *testing.T) {
	for _, query := range []string{"two", "missing"} {
		t.Run(query, func(t *testing.T) {
			tab := makeEditorTab(1, "a", "one two")
			w, q := vimTestWorkbench(tab)
			w.bottomOpen, w.section = true, sectionGitLog
			view := w.vimViewFor(tab)
			var draft string
			var gitFocused bool
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					editor.View(c.Key("editor"), tab.st).Bind(&tab.editorHandle).Grow(1).Label("Document")
					ui.TextInput(c.Key("vim-command"), &draft).Bind(&view.prompt).Label("Vim command")
					ui.PrimaryButton(c.Key("git-history"), "Git history").Bind(&w.git.log.pane)
				})
				gitFocused = w.gitLogFocused(c)
				w.syncVimFocus(c)
			}, 400, 250)
			if err := tt.Click("Vim command"); err != nil || view.focusLost || tab.st.Focused() {
				t.Fatalf("command input must own focus before submission: %v", err)
			}
			view.session.Feed(vim.Key{Text: "/"})
			view.session.SetPromptText(query)
			req, _ := view.session.SubmitPrompt()
			if err := w.executeVim(tab, req); err != nil {
				t.Fatal(err)
			}
			generation := view.generation
			if err := tt.Click("Git history"); err != nil || !gitFocused || w.activeTab() != tab {
				t.Fatalf("Git history must take focus with the same active tab: %v", err)
			}
			if view.generation == generation || view.job != nil {
				t.Fatal("Git history focus did not cancel the search")
			}
			q.runOne(t)
			if status := view.session.Status(); tab.st.Cursor() != 0 || status.Searching ||
				status.Match != nil || status.Message.Code != "" {
				t.Fatalf("stale search published after leaving its command input: %+v", status)
			}
		})
	}
}

func TestVimReadOnlyEditorInput(t *testing.T) {
	for _, revision := range []bool{false, true} {
		tab := makeEditorTab(1, "readonly", "one\ntwo\n")
		tab.st.ReadOnly = true
		tab.info = infoLarge
		if revision {
			tab.kind = kindRevision
		}
		w, _ := vimTestWorkbench(tab)
		var seen []string
		tab.st.OnInput = func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputText {
				seen = append(seen, ev.Text)
				return true
			}
			return false
		}
		tt := ui.NewTester(func(c *ui.Context) {
			e := editor.View(c, tab.st).Fill().Label("readonly")
			w.vimReadOnlyInput(tab, e)
		}, 400, 160)
		tt.ClickAt(120, 10)
		if active, noIME := tt.TextInputActive(); !active || !noIME {
			t.Fatalf("readonly text input = %v, no IME = %v", active, noIME)
		}
		tt.Type("y")
		if !slices.Equal(seen, []string{"y"}) {
			t.Fatalf("layout text did not reach State.OnInput: %v", seen)
		}
		tab.st.Select(1, 1)
		vimKeys(t, w, tab, "vhy")
		if w.vim.register.Text != "on" {
			t.Fatalf("readonly yank = %+v", w.vim.register)
		}
		session := &w.vimViewFor(tab).session
		sel, reg := tab.st.Selection(), w.vim.register
		for _, keys := range []string{"i", "o", "dw", "ra", "J", "~"} {
			var req vim.Request
			for _, key := range keys {
				req, _ = session.Feed(vim.Key{Text: string(key)})
			}
			if err := w.executeVim(tab, req); err == nil || session.Status().Message.Code != vim.ReadOnly {
				t.Fatalf("readonly %q = %v, %+v", keys, err, session.Status())
			}
		}
		redo, _ := session.Feed(vim.Key{Kind: vim.KeyRedo})
		if err := w.executeVim(tab, redo); err == nil || session.Status().Message.Code != vim.ReadOnly {
			t.Fatalf("readonly redo = %v, %+v", err, session.Status())
		}
		if err := vimEx(w, tab, "wq"); err == nil || !w.hasTab(tab) || tab.st.Buffer.CanUndo() {
			t.Fatal("readonly vim request changed native document")
		}
		if tab.st.Selection() != sel || w.vim.register != reg || session.Status().Mode != vim.Normal {
			t.Fatal("rejected readonly request changed selection, register or mode")
		}
		w.set.EditorVimMode = false
		tt.Frame()
		if active, _ := tt.TextInputActive(); active {
			t.Fatal("disabling Vim did not restore native readonly input")
		}
	}
}

func TestVimViewportAdapter(t *testing.T) {
	t.Run("measured wrap geometry", testVimWrappedViewport)
	t.Run("wrap enabled, no wrapped or empty lines", testVimUnwrappedViewport)
	text := "func f() {\n\tx := 1\n\ty := 2\n}\n" + strings.Repeat("normal line\n", 50)
	tab := makeEditorTab(1, "a.go", text)
	w, _ := vimTestWorkbench(tab)
	tab.st.NoScrollPastEnd = true
	tt := ui.NewTester(func(c *ui.Context) { editor.View(c, tab.st).Fill() }, 450, 160)
	tab.st.Fold(0)
	tt.Frame()
	v := w.vimViewFor(tab)
	req := vim.Request{Kind: vim.RequestMove, Motion: vim.MotionHalfDown}
	if err := w.executeVim(tab, req); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if pos := tab.st.CursorPos(); pos.Line < 4 || tab.st.ScrollY() <= 0 || v.visibleRows <= 1 {
		t.Fatalf("half page left the folded viewport unmoved: %v, %v, %d", pos, tab.st.ScrollY(), v.visibleRows)
	}
	oldRows := v.visibleRows
	req.HasCount, req.Count = true, 3
	if err := w.executeVim(tab, req); err != nil || v.session.Status().ScrollLines != 3 {
		t.Fatalf("explicit step = %+v, %v", v.session.Status(), err)
	}
	tt = ui.NewTester(func(c *ui.Context) { editor.View(c, tab.st).Fill() }, 450, 260)
	tt.Frame()
	req.HasCount = false
	if err := w.executeVim(tab, req); err != nil || v.visibleRows <= oldRows || v.session.Status().ScrollLines != 0 {
		t.Fatalf("resized viewport kept old step: rows %d/%d, %+v, %v", v.visibleRows, oldRows, v.session.Status(), err)
	}
}

func testVimUnwrappedViewport(t *testing.T) {
	tab := makeEditorTab(1, "wrap", strings.Repeat("abc\n", 40)+"abc")
	w, _ := vimTestWorkbench(tab)
	tab.st.SoftWrap = true
	tt := ui.NewTester(func(c *ui.Context) { editor.View(c, tab.st).Fill() }, 320, 185)
	tt.SetScale(2)
	tt.Frame()
	rowHeight := tab.st.LineTop(1)
	want := max(1, int(tab.st.ViewportHeight()/rowHeight)/2)
	req := vim.Request{Kind: vim.RequestMove, Motion: vim.MotionHalfDown}
	if err := w.executeVim(tab, req); err != nil || tab.st.CursorPos().Line != want {
		t.Fatalf("half page with every line fully visible = %v, cursor %+v, want line %d",
			err, tab.st.CursorPos(), want)
	}
}

func testVimWrappedViewport(t *testing.T) {
	tab := makeEditorTab(1, "wrap", "a\n"+strings.Repeat("word ", 13)+"\nz\n"+strings.Repeat("long enough\n", 30))
	w, _ := vimTestWorkbench(tab)
	tab.st.SoftWrap = true
	tt := ui.NewTester(func(c *ui.Context) { editor.View(c, tab.st).Fill() }, 180, 260)
	tt.Frame()
	req := vim.Request{Kind: vim.RequestMove, Motion: vim.MotionHalfDown, HasCount: true, Count: 1}
	if err := w.executeVim(tab, req); err == nil || tab.st.Cursor() != 0 {
		t.Fatalf("half page picked an unexposed wrapped byte offset: %v at %d", err, tab.st.Cursor())
	}
	rows := int(tab.st.LineTop(2) / tab.st.LineTop(1))
	if rows < 3 {
		t.Fatalf("test needs a wrapped line, third logical line begins at row %d", rows)
	}
	req.Count = rows
	if err := w.executeVim(tab, req); err != nil || tab.st.CursorPos().Line != 2 {
		t.Fatalf("half page did not count the wrapped rows it crossed: %v at %+v", err, tab.st.CursorPos())
	}
}
