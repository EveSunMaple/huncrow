package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimIMEOwnership(t *testing.T) {
	tab := makeEditorTab(1, "ime", "one\ntwo")
	w, _ := vimTestWorkbench(tab)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	if active, noIME := tt.TextInputActive(); !active || !noIME {
		t.Fatalf("Normal text ownership = %v, %v", active, noIME)
	}
	tt.Compose("ni", 2)
	if got := tab.st.Buffer.String(); got != "one\ntwo" {
		t.Fatalf("Normal accepted composition: %q", got)
	}
	tt.Type("i")
	if active, noIME := tt.TextInputActive(); !active || noIME {
		t.Fatalf("Insert text ownership = %v, %v", active, noIME)
	}
	tt.Compose("ni", 2)
	tt.Type("你")
	tt.Key(0, ui.KeyEscape)
	tt.Type("j")
	if got := tab.st.Buffer.String(); got != "你one\ntwo" || tab.st.Cursor() != len("你one\n") {
		t.Fatalf("native composition or subsequent j failed: %q, %d", got, tab.st.Cursor())
	}
	tt.Type("f")
	tt.Type("tw")
	if status := w.vimStatus(w.vimViewID(tab)); status.Message.Code != vim.UnsupportedArgument || status.PendingKeys != "" {
		t.Fatalf("multi-grapheme find argument = %+v", status)
	}
}

func TestVimEscapePriority(t *testing.T) {
	tab := makeEditorTab(1, "escape.txt", "")
	w, q := vimTestWorkbench(tab)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tt.Type("i")
	snippet, err := editor.ParseSnippet("${1:one} ${2:two}")
	if err != nil || !tab.st.InsertSnippet(snippet) {
		t.Fatalf("insert snippet: %v", err)
	}
	tt.Key(0, ui.KeyTab)
	if tab.st.Selection() != (editor.Selection{Anchor: 4, Head: 7}) {
		t.Fatalf("Tab snippet selection = %v", tab.st.Selection())
	}
	tt.Key(ui.Shift, ui.KeyTab)
	if tab.st.Selection() != (editor.Selection{Head: 3}) {
		t.Fatalf("Shift+Tab snippet selection = %v", tab.st.Selection())
	}
	tt.Key(0, ui.KeyEscape)
	if !tab.st.Selection().Empty() || w.vimViewFor(tab).commandMode() {
		t.Fatal("first Escape must close only the snippet")
	}
	tab.st.Select(0, 0)
	tab.st.ShowCompletions(0, []editor.Completion{{Label: "first"}, {Label: "second"}})
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if got := tab.st.Buffer.String(); got != "secondone two" {
		t.Fatalf("completion down/enter = %q", got)
	}
	tab.st.ShowCompletions(tab.st.Cursor(), []editor.Completion{{Label: "third"}})
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	if w.vimViewFor(tab).commandMode() {
		t.Fatal("completion Escape left Insert")
	}
	gen := tab.comp.gen
	w.updateFn = func(publish func()) {
		q.enqueue(func() {
			tt.Key(0, ui.KeyEscape)
			publish()
		})
	}
	w.requestCompletion(tab, editor.CompletionRequest{
		Version: tab.st.Buffer.Version(), Offset: tab.st.Cursor(), Explicit: true,
	})
	q.runOne(t)
	if !w.vimViewFor(tab).commandMode() || tab.comp.gen != gen+2 || tab.comp.meta != nil {
		t.Fatal("Insert exit did not invalidate the pending completion")
	}
	gen = tab.comp.gen
	w.requestCompletion(tab, editor.CompletionRequest{Version: tab.st.Buffer.Version(), Offset: tab.st.Cursor(), Prefix: "sec"})
	if tab.comp.gen != gen {
		t.Fatal("Normal started an automatic completion")
	}
	tab.st.Select(0, 0)
	tt.Type("v")
	tt.Type("l")
	tt.Key(0, ui.KeyEscape)
	if tab.st.Selection() != (editor.Selection{Anchor: 1, Head: 1}) || w.vimViewFor(tab).isVisual() {
		t.Fatalf("Visual Escape cursor = %v", tab.st.Selection())
	}
	tab.st.SetSelections(editor.Selection{Anchor: 0, Head: 0}, editor.Selection{Anchor: 4, Head: 4})
	sels := tab.st.Selections()
	tt.Type("x")
	if status := w.vimStatus(w.vimViewID(tab)); !status.MultiSelection || status.Message.Code != VimMultipleSelections || !slices.Equal(tab.st.Selections(), sels) {
		t.Fatalf("multi-selection command = %+v, %v", status, tab.st.Selections())
	}
	tt.Key(0, ui.KeyEscape)
	if len(tab.st.Selections()) != 1 {
		t.Fatal("Escape did not reduce native multiple selections")
	}
}

func TestVimFocusAndSplits(t *testing.T) {
	left := makeEditorTab(1, "left", "one\ntwo\nthree")
	w, _ := vimTestWorkbench(left)
	w.splitTab(left.id)
	right := w.activeTab()
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	left.st.Select(0, 0)
	tt.Type("v")
	tt.Type("l")
	selection := left.st.Selection()
	leftID, rightID := w.vimViewID(left), w.vimViewID(right)
	if leftID == rightID || w.vimStatus(leftID).Mode != vim.Visual {
		t.Fatal("left split did not acquire an independent Visual session")
	}
	tt.ClickAt(470, 10)
	tt.Type("f")
	if status := w.vimStatus(rightID); status.Mode != vim.Normal || status.PendingKeys != "f" {
		t.Fatalf("right split state = %+v", status)
	}
	if err := tt.Click("Other control"); err != nil {
		t.Fatal(err)
	}
	if w.vimStatus(rightID).PendingKeys != "" || w.vimStatus(leftID).Mode != vim.Visual || left.st.Selection() != selection {
		t.Fatalf("changing focus affected the wrong session: %+v, %+v", w.vimStatus(leftID), w.vimStatus(rightID))
	}
	tt.ClickAt(470, 10)
	tt.Type("1")
	tt.Type("d")
	next := w.newUntitledTab()
	tt.Frame()
	if w.vimStatus(rightID).PendingKeys != "" || w.vimStatus(w.vimViewID(next)).Mode != vim.Normal {
		t.Fatal("tab change retained a prefix or opened Untitled outside Normal")
	}
	w.dropTabs([]int{right.id})
	if w.vimStatus(rightID).Active {
		t.Fatal("closed view ID is still active")
	}
}

func TestVimSettingsLifecycle(t *testing.T) {
	tab := makeEditorTab(1, "settings.txt", "one\ntwo")
	w, _ := vimTestWorkbench(tab)
	w.applySettings(w.set)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	for _, key := range []string{"y", "y", "i", "X"} {
		tt.Type(key)
	}
	old := w.vimViewID(tab)
	update := w.set
	update.EditorVimMode = false
	w.applySettings(update)
	tt.Frame()
	if status := w.vimStatus(old); status.Enabled || status.Active || tab.st.NoInputMethod ||
		w.vim.register.Kind != vim.RegisterEmpty || !tab.st.Buffer.CanUndo() {
		t.Fatalf("Vim disable did not reset runtime or preserved history: %+v", status)
	}
	tt.Type("id")
	if got := tab.st.Buffer.String(); got != "Xidone\ntwo" {
		t.Fatalf("disabled native text = %q", got)
	}
	update.EditorVimMode = true
	w.applySettings(update)
	tt.Frame()
	id := w.vimViewID(tab)
	if id == old || w.vimStatus(id).Mode != vim.Normal {
		t.Fatal("re-enable reused previous session")
	}
	tt.Type("i")
	update.WorkbenchKeymap = string(keymap.PresetJetBrains)
	w.applySettings(update)
	if w.vimViewID(tab) != id || w.vimStatus(id).Mode != vim.Insert {
		t.Fatal("preset change reset the session")
	}
	update.EditorSelectionMode = "column"
	w.applySettings(update)
	tt.Frame()
	if status := w.vimStatus(w.vimViewID(tab)); !status.Enabled || status.Active || status.SuspendedReason != VimSuspendedColumnMode || tab.st.NoInputMethod {
		t.Fatalf("column mode = %+v", status)
	}
	update.EditorSelectionMode = "line"
	w.applySettings(update)
	tt.Frame()
	if status := w.vimStatus(w.vimViewID(tab)); !status.Active || status.Mode != vim.Normal || !tab.st.NoInputMethod {
		t.Fatalf("exiting column mode did not restore Normal: %+v", status)
	}
}

func TestVimViewFocusOwnership(t *testing.T) {
	tab := makeEditorTab(1, "prompt", "one two\none two")
	w, q := vimTestWorkbench(tab)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	view := w.vimViewID(tab)
	tt.Type("/")
	old := w.vimStatus(view).PromptID
	w.setVimPromptText(old, "two")
	if err := tt.Click("Other control"); err != nil {
		t.Fatal(err)
	}
	if status := w.vimStatus(view); status.Focused || status.PromptKind != vim.PromptNone {
		t.Fatalf("non-editor focus retained the prompt: %+v", status)
	}
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	tt.Type("/")
	id := w.vimStatus(view).PromptID
	w.setVimPromptText(old, "one")
	w.submitVimPrompt(old)
	w.cancelVimPrompt(old)
	if id == old || id.View != view || w.vimPromptHandle(id) == nil || w.vimStatus(view).PromptText != "" {
		t.Fatal("old draft callbacks affected a new prompt")
	}
	w.setVimPromptText(id, "two")
	w.submitVimPrompt(id)
	q.runOne(t)
	if status := w.vimStatus(view); status.LastQuery != "two" || status.Match == nil || tab.st.Cursor() != 4 {
		t.Fatalf("live draft submission = %+v, head %d", status, tab.st.Cursor())
	}
}

func TestVimPromptFocusPrecedence(t *testing.T) {
	tab := makeEditorTab(1, "prompt", "one two")
	w, _ := vimTestWorkbench(tab)
	var draft string
	calls := 0
	w.keys = keymap.New(w.goos, nil, []keymap.Binding{{Keys: "ctrl+r", Action: "file.new"}})
	w.keyIdx = indexKeys(w.keys, w.goos)
	w.cmds["file.new"] = func() { calls++ }
	tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
	tt := ui.NewTester(func(c *ui.Context) {
		w.declareKeys(c)
		ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
			w.configureVimInput(tab)
			editor.View(c.Key("editor"), tab.st).Bind(&tab.editorHandle).Grow(1)
			status := w.vimStatus(w.vimViewID(tab))
			if h := w.vimPromptHandle(status.PromptID); h != nil {
				ui.TextInput(c.Key("prompt"), &draft).Bind(h).Label("Vim prompt").
					OnChange(func() { w.setVimPromptText(status.PromptID, draft) })
			}
		})
		w.syncVimFocus(c)
	}, 400, 250)
	tt.ClickAt(110, 10)
	tt.Type("/")
	if err := tt.Click("Vim prompt"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl, ui.KeyR)
	tt.Type("two")
	status := w.vimStatus(w.vimViewID(tab))
	if calls != 0 || !status.PromptFocused || status.Focused || status.PromptText != "two" || status.Message.Code != "" {
		t.Fatalf("prompt focus = %+v, workbench shortcut calls %d", status, calls)
	}
	tt.SetFocused(false)
	w.submitVimPrompt(status.PromptID)
	if got := w.vimStatus(w.vimViewID(tab)); got.PromptID != (PromptID{}) || got.PromptFocused ||
		got.Searching || got.LastQuery != "" {
		t.Fatalf("blurred window accepted old prompt: %+v", got)
	}
	tt.SetFocused(true)
	tt.ClickAt(110, 10)
	tt.Type("/")
	next := w.vimStatus(w.vimViewID(tab))
	w.cancelVimPrompt(status.PromptID)
	if next.PromptID == (PromptID{}) || next.PromptID == status.PromptID ||
		w.vimStatus(w.vimViewID(tab)).PromptID != next.PromptID {
		t.Fatal("pre-blur callback affected the reopened prompt")
	}
}
