package app

import (
	"os"
	"runtime"
	"strconv"
	"testing"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

func vimCommandBarTester(w *Workbench) (*ui.Tester, *bool, *bool) {
	p := theme.For(false)
	var bodyFocused, promptFocused bool
	tt := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		w.declareKeys(c)
		ui.Column(c).Fill().AlignItems(ui.Stretch).
			ObserveInput(func(ev ui.InputEvent) { w.observeWindowInput(c, ev) }).
			Children(func() {
				ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
					groups := 1
					if w.splitOpen {
						groups = 2
					}
					for gi := range groups {
						group := gi
						pane := ui.Column(c.Key("editor-group-" + strconv.Itoa(group))).
							Bind(&w.paneHandles[group]).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch)
						pane.ObserveInput(func(ev ui.InputEvent) {
							w.observeVimCommandInput(group, ev)
						})
						pane.HandleInput(func(ev ui.InputEvent) bool {
							if ev.Kind == ui.InputPointerDown && w.splitOpen && w.activeGroup != group {
								w.setActiveGroup(group)
							}
							return false
						})
						pane.Children(func() {
							t := w.activeTabIn(group)
							if t != nil && t.st != nil {
								tab := t
								tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
								w.configure(tab, p)
								w.configureVimInput(tab)
								e := editor.View(c.Key("editor-"+strconv.Itoa(tab.id)), tab.st).
									Bind(&tab.editorHandle).Grow(1).MinHeight(0).MinWidth(0).
									Label("Document " + strconv.Itoa(tab.id))
								w.vimReadOnlyInput(tab, e)
								if tab.focusEditor {
									tab.focusEditor = false
									w.focusControl(c, &tab.editorHandle)
								}
								if w.focusGroupPending == group+1 {
									w.focusGroupPending = 0
									w.focusControl(c, &tab.editorHandle)
								}
							}
							w.vimCommandBarFor(c, p, group)
						})
					}
				})
				ui.PrimaryButton(c.Key("other"), "Other control")
			})
		w.syncVimFocus(c)
		if t := w.activeTab(); t != nil {
			bodyFocused = t.editorHandle.Focused(c)
			promptFocused = t.vim != nil && t.vim.prompt.Focused(c)
		} else {
			bodyFocused, promptFocused = false, false
		}
	}, 720, 320)
	return tt, &bodyFocused, &promptFocused
}

// P2-1: Command bar state lives on Workbench.vim, releases ViewID references on
// request end / tab close / shutdown, and does not pin closed windows in a
// package-level map.
func TestVimCommandBarWindowStateAndLifecycle(t *testing.T) {
	t.Run("isolated per window and cleared on tab close and reset", func(t *testing.T) {
		tabA := makeEditorTab(1, "a.txt", "alpha foo\nbeta foo\n")
		tabB := makeEditorTab(2, "b.txt", "other\n")
		w1, _ := vimTestWorkbench(tabA, tabB)
		tt1, _, _ := vimCommandBarTester(w1)

		tab2 := makeEditorTab(1, "c.txt", "second window\n")
		w2, _ := vimTestWorkbench(tab2)
		tt2, _, _ := vimCommandBarTester(w2)

		tt1.ClickAt(110, 10)
		tt1.Type(":")
		if w1.vim.bar.promptID == (PromptID{}) || w2.vim.bar.promptID != (PromptID{}) {
			t.Fatalf("command bar state leaked across windows: w1=%+v w2=%+v", w1.vim.bar, w2.vim.bar)
		}

		// Closing the tab clears held ViewID/PromptID immediately.
		w1.dropTabs([]int{tabA.id})
		if w1.vim.bar.promptID != (PromptID{}) || w1.vim.bar.draft != "" {
			t.Fatalf("dropTabs retained command bar state: %+v", w1.vim.bar)
		}
		if w1.vim.active != nil && w1.vim.active.tab == tabA {
			t.Fatal("dropTabs left closed tab in w.vim.active")
		}

		// Reopen prompt on remaining tab, then Escape clears held PromptID.
		tt1.Frame()
		tt1.ClickAt(110, 10)
		tt1.Type(":")
		if w1.vim.bar.promptID == (PromptID{}) {
			t.Fatal("expected promptID for active prompt")
		}
		tt1.Key(0, ui.KeyEscape)
		if w1.vim.bar.promptID != (PromptID{}) || w1.vim.bar.draft != "" {
			t.Fatalf("cancel retained prompt state: %+v", w1.vim.bar)
		}

		// Shutdown clears command bar state on w2 without affecting w1.
		tt2.ClickAt(110, 10)
		tt2.Type("/")
		if w2.vim.bar.promptID == (PromptID{}) {
			t.Fatal("expected promptID on w2")
		}
		w2.shutdown()
		if w2.vim.bar.promptID != (PromptID{}) || w2.vim.bar.draft != "" || w2.vim.active != nil {
			t.Fatalf("shutdown retained vim state: bar=%+v active=%v", w2.vim.bar, w2.vim.active)
		}
	})

	t.Run("closed workbench with search and save is garbage collectible", func(t *testing.T) {
		var weakW weak.Pointer[Workbench]
		func() {
			tab := vimFile(t, "alpha foo\nbeta foo\n")
			w, q := vimTestWorkbench(tab)
			weakW = weak.Make(w)

			// Capture w in RenderFindBar closure (same reference chain as production configure).
			p := theme.For(false)
			w.configure(tab, p)

			// Execute search and save.
			v := w.vimViewFor(tab)
			v.session.Feed(vim.Key{Text: "/"})
			v.session.SetPromptText("foo")
			req, _ := v.session.SubmitPrompt()
			if err := w.executeVim(tab, req); err != nil {
				t.Fatal(err)
			}
			q.runOne(t)

			tab.st.Buffer.Set("modified foo\n")
			if err := vimEx(w, tab, "w"); err != nil {
				t.Fatal(err)
			}
			pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })

			w.shutdown()
			// Break local tab->w closures as window teardown drops tabs.
			w.tabs = nil
		}()

		for range 8 {
			runtime.GC()
			if weakW.Value() == nil {
				return
			}
		}
		t.Fatal("closed Workbench was still retained after GC")
	})
}

// P2-2: Moving a tab with an active prompt to another group (or otherwise
// transferring focus to the editor body) cancels the prompt and pending focus;
// the initial-focus exemption applies only once per PromptID.
func TestVimCommandBarMoveTabAndFocusExemption(t *testing.T) {
	t.Run("move tab to other group via shortcut cancels prompt and restores normal keys", func(t *testing.T) {
		tabA := makeEditorTab(1, "a.txt", "line1\nline2\nline3\n")
		tabB := makeEditorTab(2, "b.txt", "second\n")
		tabC := makeEditorTab(3, "c.txt", "right\n")
		tabC.group = 1
		w, _ := vimTestWorkbench(tabA, tabB, tabC)
		w.splitOpen = true
		w.activeGroup = 0
		w.groupActive = [2]int{tabA.id, tabC.id}
		w.active = tabA.id
		w.keys = keymap.New(w.goos, nil, []keymap.Binding{
			{Keys: "ctrl+shift+m", Action: "editor.moveToOtherGroup"},
		})
		w.keyIdx = indexKeys(w.keys, w.goos)
		w.cmds["editor.moveToOtherGroup"] = w.moveActiveToOtherGroup

		tt, bodyFocused, promptFocused := vimCommandBarTester(w)
		tt.ClickAt(80, 10)
		tabA.st.Select(0, 0)
		tt.Type(":")

		viewID := w.vimViewID(tabA)
		if !*promptFocused || w.vimStatus(viewID).PromptKind != vim.PromptEx {
			t.Fatalf("prompt did not open and focus: promptFocused=%v status=%+v", *promptFocused, w.vimStatus(viewID))
		}

		// Move active tab with open draft to the other editor group via shortcut.
		tt.Key(ui.Ctrl|ui.Shift, ui.KeyM)
		if tabA.group != 1 || w.activeGroup != 1 || w.activeTab() != tabA {
			t.Fatalf("tab did not move to group 1: group=%d activeGroup=%d active=%v", tabA.group, w.activeGroup, w.activeTab())
		}
		if status := w.vimStatus(viewID); status.PromptKind != vim.PromptNone {
			t.Fatalf("moved tab retained open prompt: %+v", status)
		}
		if w.vim.bar.promptID != (PromptID{}) || !*bodyFocused || *promptFocused {
			t.Fatalf("moved tab focus/bar state wrong: bar=%+v body=%v prompt=%v", w.vim.bar, *bodyFocused, *promptFocused)
		}

		// Keys in the moved editor must execute Normal commands instead of being swallowed.
		tt.Type("j")
		if pos := tabA.st.CursorPos(); pos.Line != 1 {
			t.Fatalf("Normal j after moving tab did not move cursor: line=%d", pos.Line)
		}
	})

	t.Run("focus transfer to editor body cancels prompt and initial exemption applies once", func(t *testing.T) {
		tab := makeEditorTab(1, "a.txt", "first\nsecond\n")
		w, _ := vimTestWorkbench(tab)
		p := theme.For(false)
		var directFocusEditor bool
		var bodyFocused, promptFocused bool

		tt := ui.NewTester(func(c *ui.Context) {
			w.services = c.Services()
			ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
				tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
				w.configureVimInput(tab)
				editor.View(c.Key("editor-1"), tab.st).Bind(&tab.editorHandle).Grow(1).Label("Document")
				if directFocusEditor {
					directFocusEditor = false
					// Bypass focusControl (like Shift+Tab or direct Handle.Focus).
					tab.editorHandle.Focus(c)
				}
				w.vimCommandBarFor(c, p, 0)
			})
			w.syncVimFocus(c)
			bodyFocused = tab.editorHandle.Focused(c)
			promptFocused = tab.vim != nil && tab.vim.prompt.Focused(c)
		}, 480, 260)

		tt.ClickAt(80, 10)
		tab.st.Select(0, 0)
		tt.Type(":")
		viewID := w.vimViewID(tab)
		id1 := w.vimStatus(viewID).PromptID
		if !promptFocused || id1 == (PromptID{}) {
			t.Fatalf("initial prompt did not focus: focused=%v id=%+v", promptFocused, id1)
		}

		// Move focus directly back to editor body without pointer down.
		directFocusEditor = true
		tt.Frame()
		if !bodyFocused || promptFocused {
			t.Fatalf("focus did not transfer to editor: body=%v prompt=%v", bodyFocused, promptFocused)
		}
		if status := w.vimStatus(viewID); status.PromptKind != vim.PromptNone {
			t.Fatalf("exemption allowed prompt to survive body focus: %+v", status)
		}
		if w.vim.bar.promptID != (PromptID{}) {
			t.Fatalf("stale promptID retained: %+v", w.vim.bar.promptID)
		}

		// Normal keys must work immediately.
		tt.Type("j")
		if tab.st.CursorPos().Line != 1 {
			t.Fatalf("Normal j swallowed after focus moved back to editor: line=%d", tab.st.CursorPos().Line)
		}

		// Reopening : gets a new PromptID and its own one-time focus exemption.
		tt.Type(":")
		id2 := w.vimStatus(viewID).PromptID
		if !promptFocused || id2 == (PromptID{}) || id2 == id1 {
			t.Fatalf("reopened prompt did not acquire fresh PromptID/focus: focused=%v id1=%+v id2=%+v", promptFocused, id1, id2)
		}

		// focusControl to editor body (e.g. t.focusEditor / focusGroupPending) also cancels prompt.
		tab.focusEditor = true
		// Trigger through requestControlFocus path directly via w.focusControl on next frame.
		w.cancelVimPromptUnless(&tab.editorHandle)
		if status := w.vimStatus(viewID); status.PromptKind != vim.PromptNone {
			t.Fatalf("cancelVimPromptUnless did not cancel prompt: %+v", status)
		}
	})
}

// P2-3: "Saved" notice is published only by that :w save's completion callback,
// validated by view ownership and action generation, never inferred from PendingAction.
func TestVimSaveNoticeOwnershipAndGeneration(t *testing.T) {
	t.Run("delayed :w superseded by undo and :q does not show Saved", func(t *testing.T) {
		w, tab, updates := formatSaveWorkbench(t, t.TempDir())
		w.set.EditorVimMode = true
		started, release := pendingSaveFormatter(tab)
		viewID := w.vimViewID(tab)

		// Submit :w while file is dirty -> write is blocked in formatter.
		if err := vimEx(w, tab, "w"); err != nil {
			t.Fatal(err)
		}
		waitSignal(t, started, "start delayed :w formatter")
		if status := w.vimStatus(viewID); status.PendingAction != vim.Save || status.Message.Code != "" {
			t.Fatalf("in-flight :w status = %+v", status)
		}

		// Undo back to clean version, then execute :q before :w completes.
		vimKeys(t, w, tab, "u")
		if tab.dirty() {
			t.Fatal("expected clean buffer after undo")
		}
		if err := vimEx(w, tab, "q"); err != nil {
			t.Fatal(err)
		}
		// Close is blocked by I/O, PendingAction is cleared by Close, buffer is clean —
		// command bar must NOT prematurely report Saved.
		if status := w.vimStatus(viewID); status.PendingAction != vim.ActionNone || status.Message.Code != "" {
			t.Fatalf("superseded :w showed premature notice after :q: %+v", status)
		}

		// Even if the pending close is canceled before write finishes, the superseded
		// :w generation must not publish Saved when it completes.
		if w.closing != nil {
			req := w.closing
			w.closing = nil
			req.cancelClose()
		}
		close(release)
		runNextUpdate(t, updates, "finish delayed formatter")
		runNextUpdate(t, updates, "finish delayed write")
		if status := w.vimStatus(viewID); status.Message.Code != "" {
			t.Fatalf("superseded :w published Saved on completion: %+v", status)
		}
	})

	t.Run("clean and completed async :w publish Saved for owning active view", func(t *testing.T) {
		tab := vimFile(t, "hello\n")
		w, q := vimTestWorkbench(tab)
		viewID := w.vimViewID(tab)

		// Clean :w finishes synchronously and publishes Saved.
		if err := vimEx(w, tab, "w"); err != nil {
			t.Fatal(err)
		}
		if status := w.vimStatus(viewID); status.Message.Code != vimMessageSaved || status.Message.Severity != vim.SeverityInfo {
			t.Fatalf("clean :w status = %+v, want Saved info", status)
		}

		// Dirty :w publishes Saved only after async completion callback fires.
		tab.st.Buffer.Set("updated\n")
		if err := vimEx(w, tab, "w"); err != nil {
			t.Fatal(err)
		}
		if status := w.vimStatus(viewID); status.Message.Code != "" {
			t.Fatalf("in-flight dirty :w already had message: %+v", status)
		}
		pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
		if status := w.vimStatus(viewID); status.Message.Code != vimMessageSaved || status.Message.Severity != vim.SeverityInfo {
			t.Fatalf("completed dirty :w status = %+v, want Saved info", status)
		}
	})

	t.Run("inactive tab or replaced view does not receive Saved", func(t *testing.T) {
		tab := vimFile(t, "hello\n")
		other := makeEditorTab(2, "other.txt", "stay\n")
		w, q := vimTestWorkbench(tab, other)
		tab.st.Buffer.Set("changed\n")
		if err := vimEx(w, tab, "w"); err != nil {
			t.Fatal(err)
		}
		w.activate(other.id, false)
		pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
		if got := w.vimStatus(w.vimViewID(other)).Message.Code; got != "" {
			t.Fatalf("inactive :w polluted other tab: %q", got)
		}
		w.activate(tab.id, false)
		if got := w.vimStatus(w.vimViewID(tab)).Message.Code; got != "" {
			t.Fatalf("background :w left stale Saved on tab: %q", got)
		}
	})
}

// P3-1: Wrap notices come from actual executed Vim search results (seq, direction,
// wrapped), never guessed via ObserveInput; ordinary Find Bar input never triggers them.
func TestVimSearchWrapOutcomeAndFindBarIsolation(t *testing.T) {
	tab := makeEditorTab(1, "search.txt", "alpha foo\nbeta foo\n")
	w, q := vimTestWorkbench(tab)
	tt, _, _ := vimCommandBarTester(w)
	tt.ClickAt(80, 10)
	tab.st.Select(0, 0)
	viewID := w.vimViewID(tab)

	// /foo -> first match (not wrapped).
	tt.Type("/")
	tt.Type("foo")
	tt.Key(0, ui.KeyEnter)
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome != (VimSearchOutcome{Seq: 1, Direction: vim.Forward, Wrapped: false}) || st.Message.Code != "" {
		t.Fatalf("first /foo = outcome %+v, msg %+v", st.SearchOutcome, st.Message)
	}

	// n -> second match (not wrapped).
	tt.Type("n")
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome != (VimSearchOutcome{Seq: 2, Direction: vim.Forward, Wrapped: false}) || st.Message.Code != "" {
		t.Fatalf("second n = outcome %+v, msg %+v", st.SearchOutcome, st.Message)
	}

	// n -> wraps forward (BOTTOM -> TOP).
	tt.Type("n")
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome != (VimSearchOutcome{Seq: 3, Direction: vim.Forward, Wrapped: true}) ||
		st.Message.Code != vimMessageSearchWrapBot || st.Message.Severity != vim.SeverityInfo {
		t.Fatalf("wrapped forward n = outcome %+v, msg %+v", st.SearchOutcome, st.Message)
	}

	// Open ordinary Find Bar and type N and n -> must clear prior wrap and never trigger Vim wrap hint.
	w.runEditorCommand(tab, editor.Find)
	tt.Frame()
	if st := w.vimStatus(viewID); st.Message.Code != "" {
		t.Fatalf("opening Find Bar left stale Vim message: %+v", st.Message)
	}
	tt.Type("N")
	tt.Type("n")
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome.Seq != 3 || st.Message.Code != "" {
		t.Fatalf("Find Bar n/N triggered Vim wrap: outcome=%+v msg=%+v", st.SearchOutcome, st.Message)
	}

	// Close Find Bar, refocus editor, execute real Vim reverse repeat N -> wraps backward (TOP -> BOTTOM).
	tt.Key(0, ui.KeyEscape)
	tt.ClickAt(80, 10)
	tab.st.Select(6, 6) // back on first "foo"
	tt.Type("N")
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome != (VimSearchOutcome{Seq: 4, Direction: vim.Backward, Wrapped: true}) ||
		st.Message.Code != vimMessageSearchWrapTop || st.Message.Severity != vim.SeverityInfo {
		t.Fatalf("wrapped backward N = outcome %+v, msg %+v", st.SearchOutcome, st.Message)
	}

	// Backward ?foo then N reverses to Forward wrap.
	tt.Type("?")
	tt.Type("foo")
	tt.Key(0, ui.KeyEnter)
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome.Direction != vim.Backward || st.SearchOutcome.Wrapped {
		t.Fatalf("?foo from second match = %+v", st.SearchOutcome)
	}
	tt.Type("n")
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome.Direction != vim.Backward || !st.SearchOutcome.Wrapped || st.Message.Code != vimMessageSearchWrapTop {
		t.Fatalf("?foo + n wrap = outcome %+v msg %+v", st.SearchOutcome, st.Message)
	}
	tt.Type("N")
	q.runOne(t)
	tt.Frame()
	if st := w.vimStatus(viewID); st.SearchOutcome.Direction != vim.Forward || !st.SearchOutcome.Wrapped || st.Message.Code != vimMessageSearchWrapBot {
		t.Fatalf("?foo + N wrap = outcome %+v msg %+v", st.SearchOutcome, st.Message)
	}
}

// P3-2: Switching active view and receiving the next key uniformly consume
// transient messages (both session errors and app notices); returning to a tab
// never resurrects old errors.
func TestVimTransientMessageConsumption(t *testing.T) {
	t.Run("switching tabs and returning does not resurrect :abc error or notices", func(t *testing.T) {
		tabA := vimFile(t, "alpha\nbeta\n")
		tabB := makeEditorTab(2, "b.txt", "other\n")
		w, _ := vimTestWorkbench(tabA, tabB)
		viewA := w.vimViewID(tabA)

		// Produce :abc error on tab A.
		_ = vimEx(w, tabA, "abc")
		if got := w.vimStatus(viewA).Message.Code; got != vim.UnknownCommand {
			t.Fatalf(":abc error = %q, want UnknownCommand", got)
		}

		// Switch to tab B and back to tab A -> error must be consumed.
		w.activate(tabB.id, true)
		w.activate(tabA.id, true)
		if got := w.vimStatus(viewA).Message.Code; got != "" {
			t.Fatalf("returning to tab A resurrected error: %q", got)
		}

		// Same for Saved notice across split group switch.
		if err := vimEx(w, tabA, "w"); err != nil {
			t.Fatal(err)
		}
		if got := w.vimStatus(viewA).Message.Code; got != vimMessageSaved {
			t.Fatalf("clean :w notice = %q, want Saved", got)
		}
		tabB.group = 1
		w.splitOpen = true
		w.groupActive = [2]int{tabA.id, tabB.id}
		w.setActiveGroup(1)
		w.setActiveGroup(0)
		if got := w.vimStatus(viewA).Message.Code; got != "" {
			t.Fatalf("returning to group 0 resurrected Saved notice: %q", got)
		}
	})

	t.Run("next key dismisses error and notice while pure modifier and key-up preserve them", func(t *testing.T) {
		tab := vimFile(t, "alpha\nbeta\n")
		w, _ := vimTestWorkbench(tab)
		viewID := w.vimViewID(tab)

		_ = vimEx(w, tab, "abc")
		// KeyUp and pure modifier KeyDown must not dismiss.
		w.observeVimCommandInput(0, ui.InputEvent{Kind: ui.InputKeyUp, Key: ui.KeyEnter})
		w.observeVimCommandInput(0, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeShiftLeft})
		if got := w.vimStatus(viewID).Message.Code; got != vim.UnknownCommand {
			t.Fatalf("key-up/modifier dismissed error prematurely: %q", got)
		}

		// Any real non-modifier KeyDown (e.g. KeyEnter) consumes the error uniformly.
		w.observeVimCommandInput(0, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter})
		if got := w.vimStatus(viewID).Message.Code; got != "" {
			t.Fatalf("next key did not dismiss error: %q", got)
		}

		// Also verify via cancelVimInput (direct editor input without pane wrapper).
		_ = vimEx(w, tab, "abc")
		w.cancelVimInput(tab, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeSuperLeft})
		if got := w.vimStatus(viewID).Message.Code; got != vim.UnknownCommand {
			t.Fatalf("modifier-only cancelVimInput dismissed error: %q", got)
		}
		w.cancelVimInput(tab, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyBackspace})
		if got := w.vimStatus(viewID).Message.Code; got != "" {
			t.Fatalf("cancelVimInput non-modifier key did not dismiss error: %q", got)
		}
	})
}

// P3-3: Message takes precedence over a prompt draft; replacing an active prompt
// cancels its draft and restores focus to the editor body.
func TestVimMessagePrecedenceOverPrompt(t *testing.T) {
	t.Run("async :w failure replaces newly opened : prompt and restores editor focus", func(t *testing.T) {
		w, tab, updates := formatSaveWorkbench(t, t.TempDir())
		w.set.EditorVimMode = true
		started, release := pendingSaveFormatter(tab)
		tt, bodyFocused, promptFocused := vimCommandBarTester(w)

		tt.ClickAt(80, 10)
		tab.st.Select(0, 0)
		viewID := w.vimViewID(tab)

		// Submit :w via prompt -> starts delayed save.
		tt.Type(":")
		tt.Type("w")
		tt.Key(0, ui.KeyEnter)
		waitSignal(t, started, "start async :w save")

		// While save is still in flight, open a new : prompt and type into it.
		tt.Type(":")
		tt.Type("q")
		if !*promptFocused || w.vimStatus(viewID).PromptKind != vim.PromptEx || w.vim.bar.draft != "q" {
			t.Fatalf("new prompt before save failure: focused=%v status=%+v draft=%q", *promptFocused, w.vimStatus(viewID), w.vim.bar.draft)
		}

		// Modify disk file externally so the delayed save fails with conflict.
		if err := os.WriteFile(tab.path, []byte("external conflict\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		close(release)
		runNextUpdate(t, updates, "finish formatter")
		runNextUpdate(t, updates, "finish failed write")
		tt.Frame()

		st := w.vimStatus(viewID)
		if st.Message.Code == "" || st.Message.Severity != vim.SeverityError {
			t.Fatalf("expected save failure error message, got %+v", st.Message)
		}
		if st.PromptKind != vim.PromptNone || w.vim.bar.promptID != (PromptID{}) || w.vim.bar.draft != "" {
			t.Fatalf("failed save did not cancel open draft: status=%+v bar=%+v", st, w.vim.bar)
		}
		if !*bodyFocused || *promptFocused {
			t.Fatalf("replacing prompt with error did not restore editor focus: body=%v prompt=%v", *bodyFocused, *promptFocused)
		}

		// Next key clears the error and acts in Normal mode without being swallowed.
		tt.Type("l")
		if got := w.vimStatus(viewID).Message.Code; got != "" {
			t.Fatalf("next key did not clear error: %q", got)
		}
		if tab.st.Cursor() == 0 {
			t.Fatal("Normal l did not move cursor after error replaced prompt")
		}
	})

	t.Run("message overrides simultaneously open session prompt on render", func(t *testing.T) {
		tab := makeEditorTab(1, "p.txt", "line1\nline2\n")
		w, _ := vimTestWorkbench(tab)
		tt, bodyFocused, promptFocused := vimCommandBarTester(w)

		tt.ClickAt(80, 10)
		tab.st.Select(0, 0)
		tt.Type(":")
		tt.Type("ab")
		viewID := w.vimViewID(tab)
		if !*promptFocused || w.vimStatus(viewID).PromptKind != vim.PromptEx {
			t.Fatalf("expected focused prompt before message injection: focused=%v status=%+v", *promptFocused, w.vimStatus(viewID))
		}

		// Inject a session message directly without canceling PromptKind first.
		tab.vim.session.Finish(vim.Result{
			Message: vim.Message{Code: vim.ActionFailed, Args: []string{"disk full"}, Severity: vim.SeverityError},
		})
		tt.Frame()

		st := w.vimStatus(viewID)
		if st.Message.Code != vim.ActionFailed || vimMessageText(st.Message) != locales.VimMsgActionFailedArg("disk full") {
			t.Fatalf("expected ActionFailed message, got %+v", st.Message)
		}
		if st.PromptKind != vim.PromptNone || w.vim.bar.promptID != (PromptID{}) || w.vim.bar.draft != "" {
			t.Fatalf("message precedence did not cancel draft: status=%+v bar=%+v", st, w.vim.bar)
		}
		if !*bodyFocused || *promptFocused {
			t.Fatalf("focus not restored to editor when message replaced input: body=%v prompt=%v", *bodyFocused, *promptFocused)
		}
	})
}

func TestVimSupersededSaveFailureKeepsNewPrompt(t *testing.T) {
	tab := vimFile(t, "old\n")
	w, q := vimTestWorkbench(tab)
	tab.st.Buffer.Set("changed\n")
	if err := os.WriteFile(tab.path, []byte("external modification\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v := w.vimViewFor(tab)
	var results []vim.ActionResult
	vimActions{w: w, view: v}.Dispatch(vim.Save, func(r vim.ActionResult) { results = append(results, r) })
	if !tab.saving {
		t.Fatal(":w did not start an async write")
	}
	v.actionGen++ // a later action (such as :q) supersedes the in-flight :w
	vimKeys(t, w, tab, ":")
	prompt := w.vimStatus(w.vimViewID(tab)).PromptID
	if prompt == (PromptID{}) {
		t.Fatal("expected an open command prompt")
	}
	pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
	status := w.vimStatus(w.vimViewID(tab))
	if status.PromptKind == vim.PromptNone || status.PromptID != prompt || status.Message.Code != "" {
		t.Fatalf("superseded :w failure disturbed the new prompt: %+v", status)
	}
	if len(results) != 0 {
		t.Fatalf("superseded :w reported %+v into the session", results)
	}
}
