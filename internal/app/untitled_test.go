package app

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func pumpUpdatesUntil(t *testing.T, updates <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !done() {
		select {
		case fn := <-updates:
			fn()
		case <-deadline.C:
			t.Fatal("timed out waiting for async UI update")
		}
	}
}

func TestUntitledNewWithoutWorkspaceAndNumberReuse(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)

	// New File menu entries must remain enabled without an open workspace.
	if e, ok := findMenuEntry(w.appFileMenuEntries(true), locales.ActionFileNew()); !ok || e.Disabled {
		t.Fatalf("app File > New File disabled without workspace: ok=%v disabled=%v", ok, e.Disabled)
	}
	w.goos = "darwin"
	if it := findNativeItem(w.nativeFileMenuItems(), locales.ActionFileNew()); it == nil || it.Disabled {
		t.Fatalf("native File > New File disabled without workspace: %+v", it)
	}

	if got, want := locales.In("en").UntitledTitle(1), "Untitled-1"; got != want {
		t.Fatalf("en UntitledTitle(1) = %q; want %q", got, want)
	}
	if got, want := locales.In("zh-Hans").UntitledTitle(2), "未命名-2"; got != want {
		t.Fatalf("zh-Hans UntitledTitle(2) = %q; want %q", got, want)
	}
	if got, want := locales.In("zh-Hant").UntitledTitle(3), "未命名-3"; got != want {
		t.Fatalf("zh-Hant UntitledTitle(3) = %q; want %q", got, want)
	}

	w.run("file.new")
	u1 := w.activeTab()
	if u1 == nil || !u1.isUntitled() || u1.untitled != 1 || u1.path != "" || u1.kind != kindText || u1.st == nil {
		t.Fatalf("first untitled tab invalid: %+v", u1)
	}
	if u1.access != standaloneDocument || u1.scope != nil || u1.preview || !u1.focusEditor {
		t.Fatalf("first untitled metadata invalid: access=%v scope=%v preview=%v focus=%v", u1.access, u1.scope, u1.preview, u1.focusEditor)
	}
	if got, want := u1.name(), locales.UntitledTitle(1); got != want {
		t.Fatalf("u1.name() = %q; want %q", got, want)
	}
	if got, want := w.windowTitle(), locales.UntitledTitle(1); got != want {
		t.Fatalf("windowTitle() = %q; want %q", got, want)
	}

	w.run("file.new")
	u2 := w.activeTab()
	if u2 == nil || u2.untitled != 2 || u2.name() != locales.UntitledTitle(2) {
		t.Fatalf("second untitled tab = %+v; want Untitled-2", u2)
	}

	// Closing Untitled-1 frees number 1 so the next new file reuses it.
	w.closeTabs([]int{u1.id})
	if w.hasTab(u1) || w.confirm != nil {
		t.Fatalf("closing empty Untitled-1 should drop immediately: hasTab=%v confirm=%v", w.hasTab(u1), w.confirm)
	}
	w.run("file.new")
	u3 := w.activeTab()
	if u3 == nil || u3.untitled != 1 || u3.name() != locales.UntitledTitle(1) {
		t.Fatalf("reused untitled tab = %+v; want Untitled-1", u3)
	}
}

func TestUntitledNewWithWorkspaceVsTreeNewFile(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.tree.reset()

	w.run("file.new")
	u := w.activeTab()
	if u == nil || !u.isUntitled() || u.untitled != 1 {
		t.Fatalf("file.new with workspace should create untitled tab, got %+v", u)
	}
	if u.access != externalDocument || u.scope != nil {
		t.Fatalf("workspace untitled access=%v scope=%v; want externalDocument, nil", u.access, u.scope)
	}
	if w.tree.edit != nil {
		t.Fatalf("file.new must not enter tree inline edit, got %+v", w.tree.edit)
	}

	// Untitled text belongs to workspace drafts, independently of layout and file tools.
	u.st.Buffer.Set("scratch")
	if len(w.sessionState().Tabs) != 0 {
		t.Fatalf("sessionState should skip untitled tab: %+v", w.sessionState().Tabs)
	}
	if views := w.draftViews(nil, false); len(views) != 1 || views[0].data.Untitled != 1 || views[0].buffer != u.st.Buffer {
		t.Fatalf("workspace draft views = %+v; want Untitled-1", views)
	}
	if len(w.draftViews(nil, true)) != 0 {
		t.Fatal("standalone draft views must skip workspace untitled tabs")
	}
	if len(w.unsavedTexts()) != 0 {
		t.Fatal("unsavedTexts should skip untitled tab")
	}
	if lspEligible(u) || w.canAutoSave(u) {
		t.Fatalf("untitled tab must not be LSP-eligible or autosave-eligible")
	}

	// tree.newFile continues to open inline creation in the file tree.
	tabCount := len(w.tabs)
	w.run("tree.newFile")
	if w.tree.edit == nil || w.tree.edit.kind != editNewFile {
		t.Fatalf("tree.newFile did not enter inline file creation: %+v", w.tree.edit)
	}
	if len(w.tabs) != tabCount {
		t.Fatalf("tree.newFile unexpectedly changed tab count from %d to %d", tabCount, len(w.tabs))
	}
}

func TestUntitledTabsDoNotCollideByEmptyPathAndSplitSharesBuffer(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)

	u1 := w.newUntitledTab()
	u2 := w.newUntitledTab()

	if w.tabFor("") != nil || w.tabForInGroup("", 0) != nil || w.tabForPath("") != nil || w.scopedTab("", -1, u1.access) != nil {
		t.Fatal("empty path lookups must never return an untitled tab")
	}
	if len(w.peerTabs(u1)) != 0 || len(w.peerTabs(u2)) != 0 {
		t.Fatalf("distinct untitled tabs must not be peers: u1=%v u2=%v", w.peerTabs(u1), w.peerTabs(u2))
	}
	if inside("", "/tmp") || inside("/tmp/file", "") || inside("", "") || w.tree.changingPath("") {
		t.Fatal("empty path must never satisfy inside/changingPath")
	}

	// Split u1 into group 1: shares buffer and untitled number without colliding with u2.
	w.activate(u1.id, false)
	w.run("editor.split")
	if !w.splitOpen || len(w.groupTabs(1)) != 1 {
		t.Fatalf("expected split peer for u1 in group 1: splitOpen=%v g1=%d", w.splitOpen, len(w.groupTabs(1)))
	}
	peer := w.groupTabs(1)[0]
	if peer.untitled != u1.untitled || peer.st == nil || peer.st.Buffer != u1.st.Buffer || peer.st == u1.st {
		t.Fatalf("split peer did not share u1 buffer cleanly: peer=%+v", peer)
	}
	if peers := w.peerTabs(u1); len(peers) != 1 || peers[0] != peer {
		t.Fatalf("peerTabs(u1) = %v; want [%v]", peers, peer)
	}
	if len(w.peerTabs(u2)) != 0 {
		t.Fatalf("peerTabs(u2) should stay empty, got %v", w.peerTabs(u2))
	}

	// Editing via u1 updates peer and marks both dirty, leaving u2 clean.
	u1.st.Buffer.Set("shared text")
	if peer.st.Buffer.String() != "shared text" || !u1.dirty() || !peer.dirty() || u2.dirty() {
		t.Fatalf("shared buffer edit mismatch: peer=%q dirty=(%v,%v,%v)", peer.st.Buffer.String(), u1.dirty(), peer.dirty(), u2.dirty())
	}

	// Moving u2 to group 1 must not treat u1's split peer as an existing copy of u2.
	w.moveTabToOtherGroup(u2.id)
	if !w.hasTab(u2) || u2.group != 1 || len(w.groupTabs(1)) != 2 {
		t.Fatalf("moving u2 collided with u1 peer: hasTab=%v group=%d g1=%d", w.hasTab(u2), u2.group, len(w.groupTabs(1)))
	}

	// Closing one split view of dirty u1 does not prompt while its peer remains open.
	w.closeTabs([]int{u1.id})
	if w.hasTab(u1) || w.confirm != nil || !w.hasTab(peer) {
		t.Fatalf("closing split view with surviving peer should not prompt: hasU1=%v hasPeer=%v confirm=%v", w.hasTab(u1), w.hasTab(peer), w.confirm)
	}
}

func TestUntitledDirtyAndClosePrompt(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)

	u := w.newUntitledTab()
	if u.dirty() || u.needsClosePrompt() {
		t.Fatal("fresh empty untitled tab must not be dirty")
	}

	// Changing EOL on an empty untitled tab still leaves it empty/clean on close.
	w.setTabEOL(u, document.CRLF)
	if u.dirty() || u.needsClosePrompt() {
		t.Fatal("empty untitled tab should not prompt after metadata-only change")
	}

	u.st.Buffer.Set("content")
	if !u.dirty() || !u.needsClosePrompt() {
		t.Fatal("non-empty untitled tab must be dirty and require close prompt")
	}
	w.closeTabs([]int{u.id})
	if w.confirm == nil || !w.hasTab(u) || len(w.confirm.dirty) != 1 || w.confirm.dirty[0] != u.id {
		t.Fatalf("closing dirty untitled tab did not open confirm dialog: confirm=%+v hasTab=%v", w.confirm, w.hasTab(u))
	}
	w.confirm = nil

	// Clearing content returns to clean and closes without prompt.
	u.st.Buffer.Set("")
	if u.dirty() || u.needsClosePrompt() {
		t.Fatal("emptied untitled tab must become clean again")
	}
	w.closeTabs([]int{u.id})
	if w.confirm != nil || w.hasTab(u) {
		t.Fatalf("closing emptied untitled tab should drop without prompt: confirm=%v hasTab=%v", w.confirm, w.hasTab(u))
	}
}

func TestUntitledSaveStandaloneCancelAndLanguageExtension(t *testing.T) {
	dir := t.TempDir()
	updates := make(chan func(), 32)
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.updateFn = func(fn func()) { updates <- fn }

	u := w.newUntitledTab()
	u.st.Buffer.Set("package main\n")

	// Cancel keeps the tab untitled and preserves its text.
	var seenOpts mygo.SaveDialogOptions
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		seenOpts = opts
		return "", nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u.saving && w.saveAsCurrent == nil })
	if want := locales.UntitledTitle(1) + ".txt"; seenOpts.DefaultPath != want {
		t.Fatalf("DefaultPath without workspace = %q; want %q", seenOpts.DefaultPath, want)
	}
	if !u.isUntitled() || u.path != "" || !u.dirty() || u.st.Buffer.String() != "package main\n" {
		t.Fatalf("canceled save altered untitled tab: untitled=%d path=%q dirty=%v text=%q", u.untitled, u.path, u.dirty(), u.st.Buffer.String())
	}

	// Saving turns it into an ordinary standalone file tab and detects language by path.
	dst := filepath.Join(dir, "hello.go")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		return dst, nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u.saving && w.saveAsCurrent == nil })
	if u.isUntitled() || u.path != dst || u.name() != "hello.go" || u.st.Label != "hello.go" || u.dirty() {
		t.Fatalf("saved untitled tab state wrong: untitled=%d path=%q name=%q label=%q dirty=%v",
			u.untitled, u.path, u.name(), u.st.Label, u.dirty())
	}
	if u.access != standaloneDocument || u.scope != nil {
		t.Fatalf("standalone saved tab access=%v scope=%v; want standaloneDocument, nil", u.access, u.scope)
	}
	if lang := u.st.Buffer.Language(); lang == nil || lang.Name != "Go" {
		t.Fatalf("saved .go language = %v; want Go", lang)
	}
	// New files use the platform line ending (CRLF on Windows) by default.
	wantSaved := "package main\n"
	if w.newEOL() == document.CRLF {
		wantSaved = "package main\r\n"
	}
	raw, err := os.ReadFile(dst)
	if err != nil || string(raw) != wantSaved {
		t.Fatalf("saved file content = %q, %v; want %q", raw, err, wantSaved)
	}

	// Manual language override supplies the default save extension and stays sticky.
	u2 := w.newUntitledTab()
	u2.st.Buffer.Set("print(1)\n")
	py := languageFor("x.py")
	if py == nil {
		t.Fatal("expected Python language")
	}
	w.setTabLanguage(u2, py)
	dst2 := filepath.Join(dir, "notes.txt")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		seenOpts = opts
		return dst2, nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u2.saving && w.saveAsCurrent == nil })
	if want := locales.UntitledTitle(1) + ".py"; seenOpts.DefaultPath != want {
		t.Fatalf("DefaultPath with Python override = %q; want %q", seenOpts.DefaultPath, want)
	}
	if lang := u2.st.Buffer.Language(); lang == nil || lang.Name != "Python" {
		t.Fatalf("manual language override was lost on save: %v", lang)
	}

	// Saving an empty untitled tab via file.save must still invoke the save dialog.
	u3 := w.newUntitledTab()
	emptyDst := filepath.Join(dir, "empty.txt")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		return emptyDst, nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u3.saving && w.saveAsCurrent == nil })
	if u3.isUntitled() || u3.path != emptyDst || u3.dirty() {
		t.Fatalf("empty untitled save failed: untitled=%d path=%q dirty=%v", u3.untitled, u3.path, u3.dirty())
	}
	if raw, err := os.ReadFile(emptyDst); err != nil || len(raw) != 0 {
		t.Fatalf("empty saved file = %q, %v; want empty file", raw, err)
	}
}

func TestUntitledSaveInsideAndOutsideWorkspace(t *testing.T) {
	wsDir := t.TempDir()
	subDir := filepath.Join(wsDir, "sub")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Open(wsDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	updates := make(chan func(), 32)
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.tree.reset()
	w.updateFn = func(fn func()) { updates <- fn }

	// Saving inside workspace promotes both split views to workspaceDocument with WorkspaceTarget.
	u1 := w.newUntitledTab()
	u1.st.Buffer.Set("package sub\n")
	w.splitTab(u1.id)
	peer := w.groupTabs(1)[0]

	var seenDefault string
	inWS := filepath.Join(ws.Root(), "sub", "mod.go")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		seenDefault = opts.DefaultPath
		return inWS, nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u1.saving && !peer.saving && w.saveAsCurrent == nil })
	if want := filepath.Join(ws.Root(), locales.UntitledTitle(1)+".txt"); seenDefault != want {
		t.Fatalf("workspace DefaultPath = %q; want %q", seenDefault, want)
	}
	for _, view := range []*docTab{u1, peer} {
		if view.isUntitled() || view.path != inWS || view.access != workspaceDocument || view.scope != ws || view.dirty() {
			t.Fatalf("workspace-saved view %d invalid: untitled=%d path=%q access=%v scope=%v dirty=%v",
				view.id, view.untitled, view.path, view.access, view.scope, view.dirty())
		}
		if view.stamp.WorkspaceTarget == "" {
			t.Fatalf("workspace-saved view %d missing WorkspaceTarget", view.id)
		}
		if state, err := view.documentFile().Check(view.stamp); err != nil || state != document.Unchanged {
			t.Fatalf("workspace-saved view %d Check = %v, %v; want Unchanged", view.id, state, err)
		}
	}

	// Saving outside workspace keeps externalDocument and nil scope.
	// Also verify saveAsDefaultPath honors a selected directory in the file tree.
	u2 := w.newUntitledTab()
	subWS := filepath.Join(ws.Root(), "sub")
	w.tree.setEntries(ws.Root(), []workspace.Entry{{Name: "sub", Path: subWS, IsDir: true}})
	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		w.filesView(c, p)
	}, 300, 300)
	tt.Frame()
	w.tree.selected = 0
	if got, want := w.saveAsDefaultPath(u2), filepath.Join(subWS, locales.UntitledTitle(1)+".txt"); got != want {
		t.Fatalf("DefaultPath with selected folder = %q; want %q", got, want)
	}

	u2.st.Buffer.Set("outside\n")
	outPath := filepath.Join(outsideDir, "outside.txt")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		return outPath, nil
	}
	w.run("file.save")
	pumpUpdatesUntil(t, updates, func() bool { return !u2.saving && w.saveAsCurrent == nil })
	if u2.isUntitled() || u2.path != outPath || u2.access != externalDocument || u2.scope != nil || u2.dirty() {
		t.Fatalf("outside-saved tab invalid: untitled=%d path=%q access=%v scope=%v dirty=%v",
			u2.untitled, u2.path, u2.access, u2.scope, u2.dirty())
	}
}

func TestUntitledSaveAllSerializesDialogsAndCancelContinuesQueue(t *testing.T) {
	dir := t.TempDir()
	updates := make(chan func(), 32)
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.updateFn = func(fn func()) { updates <- fn }

	u1 := w.newUntitledTab()
	u1.st.Buffer.Set("first")
	u2 := w.newUntitledTab()
	u2.st.Buffer.Set("second")
	u3 := w.newUntitledTab() // empty, must not prompt

	var active atomic.Int32
	var maxActive atomic.Int32
	var prompts []string
	dst2 := filepath.Join(dir, "second.txt")
	w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
		cur := active.Add(1)
		defer active.Add(-1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		prompts = append(prompts, opts.DefaultPath)
		if len(prompts) == 1 {
			return "", nil // cancel Untitled-1
		}
		return dst2, nil // save Untitled-2
	}

	w.run("file.saveAll")
	pumpUpdatesUntil(t, updates, func() bool {
		return w.saveAsCurrent == nil && len(w.saveAsQueue) == 0 && !u1.saving && !u2.saving
	})

	if maxActive.Load() != 1 {
		t.Fatalf("Save All opened %d dialogs concurrently; want 1", maxActive.Load())
	}
	if len(prompts) != 2 {
		t.Fatalf("Save All prompted %d times (%v); want 2", len(prompts), prompts)
	}
	if !u1.isUntitled() || !u1.dirty() || u1.st.Buffer.String() != "first" {
		t.Fatalf("canceled u1 state = untitled:%d dirty:%v text:%q", u1.untitled, u1.dirty(), u1.st.Buffer.String())
	}
	if u2.isUntitled() || u2.path != dst2 || u2.dirty() {
		t.Fatalf("saved u2 state = untitled:%d path:%q dirty:%v", u2.untitled, u2.path, u2.dirty())
	}
	if !u3.isUntitled() || u3.dirty() {
		t.Fatalf("empty u3 should stay clean untitled: untitled:%d dirty:%v", u3.untitled, u3.dirty())
	}
	if raw, err := os.ReadFile(dst2); err != nil || string(raw) != "second" {
		t.Fatalf("dst2 content = %q, %v; want %q", raw, err, "second")
	}
}

func TestUntitledCloseSaveAndCancelAbortsClose(t *testing.T) {
	t.Run("cancel_aborts_close_and_skips_remaining_close_queue", func(t *testing.T) {
		updates := make(chan func(), 32)
		w := New(Options{})
		t.Cleanup(w.shutdown)
		w.updateFn = func(fn func()) { updates <- fn }

		u1 := w.newUntitledTab()
		u1.st.Buffer.Set("alpha")
		u2 := w.newUntitledTab()
		u2.st.Buffer.Set("beta")

		calls := 0
		w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
			calls++
			return "", nil
		}

		closed, canceled := false, false
		w.requestClose(&closeRequest{
			ids:    w.tabIDs(),
			then:   func() { closed = true },
			cancel: func() { canceled = true },
		})
		if w.confirm == nil {
			t.Fatal("expected close confirmation dialog")
		}
		w.saveAndClose(w.confirm)
		pumpUpdatesUntil(t, updates, func() bool { return w.saveAsCurrent == nil && !u1.saving })

		if calls != 1 {
			t.Fatalf("dialog calls after close cancel = %d; want 1", calls)
		}
		if closed || !canceled || w.closing != nil || w.confirm != nil {
			t.Fatalf("close state after cancel: closed=%v canceled=%v closing=%v confirm=%v", closed, canceled, w.closing, w.confirm)
		}
		if !w.hasTab(u1) || !w.hasTab(u2) || !u1.isUntitled() || !u2.isUntitled() || u1.st.Buffer.String() != "alpha" {
			t.Fatal("canceling save during close must keep untitled tabs and content intact")
		}
	})

	t.Run("save_all_in_close_completes_close", func(t *testing.T) {
		dir := t.TempDir()
		updates := make(chan func(), 32)
		w := New(Options{})
		t.Cleanup(w.shutdown)
		w.updateFn = func(fn func()) { updates <- fn }

		u1 := w.newUntitledTab()
		u1.st.Buffer.Set("one")
		u2 := w.newUntitledTab()
		u2.st.Buffer.Set("two")

		dsts := []string{filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")}
		idx := 0
		w.saveDialogFn = func(opts mygo.SaveDialogOptions) (string, error) {
			p := dsts[idx]
			idx++
			return p, nil
		}

		closed, canceled := false, false
		w.requestClose(&closeRequest{
			ids:    w.tabIDs(),
			then:   func() { closed = true },
			cancel: func() { canceled = true },
		})
		if w.confirm == nil {
			t.Fatal("expected close confirmation dialog")
		}
		w.saveAndClose(w.confirm)
		pumpUpdatesUntil(t, updates, func() bool { return closed })

		if canceled || len(w.tabs) != 0 {
			t.Fatalf("after saveAndClose: canceled=%v remainingTabs=%d", canceled, len(w.tabs))
		}
		for i, want := range []string{"one", "two"} {
			if raw, err := os.ReadFile(dsts[i]); err != nil || string(raw) != want {
				t.Fatalf("dsts[%d] = %q, %v; want %q", i, raw, err, want)
			}
		}
	})
}

func assertEditorTextFieldFocused(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	a, ok := tt.AccessByRole(ui.RoleTextField, name)
	if !ok {
		t.Fatalf("missing textField %q in accessibility tree", name)
	}
	if !a.Focused {
		t.Fatalf("textField %q is not focused", name)
	}
}

func TestUntitledAndSplitFocusEditor(t *testing.T) {
	t.Run("cmd_n_focuses_and_accepts_typing", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()

		tt.Key(ui.Super, ui.KeyN)
		u := w.activeTab()
		if u == nil || !u.isUntitled() {
			t.Fatalf("after Cmd+N: active tab = %+v; want untitled", u)
		}
		assertEditorTextFieldFocused(t, tt, u.name())
		tt.Type("hello")
		if got := u.st.Buffer.String(); got != "hello" {
			t.Fatalf("after Cmd+N + Type: buffer = %q; want %q", got, "hello")
		}
	})

	t.Run("menu_command_focuses_and_accepts_typing", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()

		w.run("file.new")
		tt.Frame()
		u := w.activeTab()
		if u == nil || !u.isUntitled() {
			t.Fatalf("after file.new: active tab = %+v; want untitled", u)
		}
		assertEditorTextFieldFocused(t, tt, u.name())
		tt.Type("menu")
		if got := u.st.Buffer.String(); got != "menu" {
			t.Fatalf("after file.new + Type: buffer = %q; want %q", got, "menu")
		}
	})

	t.Run("double_click_empty_tab_bar_focuses_and_accepts_typing", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()

		tabList, ok := tt.AccessByRole(ui.RoleTabList, "")
		if !ok {
			t.Fatal("missing tabList in initial view")
		}
		x := tabList.Bounds.X + tabList.Bounds.W - 20
		y := tabList.Bounds.Y + tabList.Bounds.H/2
		tt.ClickAt(x, y)
		tt.ClickAt(x, y)
		u := w.activeTab()
		if u == nil || !u.isUntitled() {
			t.Fatalf("after double-click empty tab bar: active tab = %+v; want untitled", u)
		}
		assertEditorTextFieldFocused(t, tt, u.name())
		tt.Type("dbl")
		if got := u.st.Buffer.String(); got != "dbl" {
			t.Fatalf("after double-click + Type: buffer = %q; want %q", got, "dbl")
		}
	})

	t.Run("split_editor_focuses_new_peer_and_accepts_typing", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()

		tt.Key(ui.Super, ui.KeyN)
		u1 := w.activeTab()
		if u1 == nil {
			t.Fatal("expected initial untitled tab")
		}
		if err := tt.Click(locales.ActionSplitEditor()); err != nil {
			t.Fatalf("click split editor: %v", err)
		}
		if !w.splitOpen || w.activeGroup != 1 {
			t.Fatalf("after split: splitOpen=%v activeGroup=%d", w.splitOpen, w.activeGroup)
		}
		peer := w.activeTab()
		if peer == nil || peer == u1 {
			t.Fatalf("expected active split peer, got %+v", peer)
		}
		// Verify Group 1's new split textField (right pane) is focused, not Group 0's,
		// and directly accepts typed input.
		var fields []ui.AccessInfo
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleTextField && a.Name == peer.name() {
				fields = append(fields, a)
			}
		}
		if len(fields) != 2 {
			t.Fatalf("expected 2 textFields named %q after split, got %d", peer.name(), len(fields))
		}
		if fields[0].Focused || !fields[1].Focused {
			t.Fatalf("after split: textField focus = (%v, %v); want (false, true)", fields[0].Focused, fields[1].Focused)
		}
		tt.Type("split")
		if got := peer.st.Buffer.String(); got != "split" {
			t.Fatalf("after split + Type: buffer = %q; want %q", got, "split")
		}
	})
}
