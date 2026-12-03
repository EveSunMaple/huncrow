package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

func newUntitledDraftTestWorkbench(t *testing.T, dir string) (*Workbench, <-chan func()) {
	t.Helper()
	w := New(Options{StateDir: dir})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	return w, updates
}

func openUntitledDraftTestFolder(t *testing.T, w *Workbench, updates <-chan func(), root string) {
	t.Helper()
	w.openFolder(root)
	pumpUpdatesUntil(t, updates, func() bool { return !w.openingWorkspace || w.confirm != nil })
	if w.confirm != nil || w.ws == nil || !sameFolder(w.ws.Root(), canonicalFolder(root)) {
		t.Fatalf("opening %q did not finish without a confirmation: workspace=%v confirmation=%v", root, w.ws, w.confirm)
	}
}

func newUntitledDraftTestTab(t *testing.T, w *Workbench, body string) *docTab {
	t.Helper()
	w.run("file.new")
	tab := w.activeTab()
	if tab == nil || !tab.isUntitled() || tab.st == nil {
		t.Fatalf("file.new did not immediately open an untitled editor: %+v", tab)
	}
	tab.st.Buffer.Set(body)
	return tab
}

func waitForUntitledDraftWrite(t *testing.T, updates <-chan func(), state *draftState) session.DraftSnapshot {
	t.Helper()
	if state == nil || state.latest.Sequence == 0 {
		t.Fatal("no untitled draft snapshot was staged")
	}
	pumpUpdatesUntil(t, updates, func() bool { return state.writing == 0 })
	snapshot, err := state.owner.Load()
	if err != nil || snapshot.Sequence != state.latest.Sequence || snapshot.Sequence != state.committed {
		t.Fatalf("draft snapshot = %+v, %v; want committed sequence %d", snapshot, err, state.latest.Sequence)
	}
	return snapshot
}

func assertUntitledDraftTestTab(t *testing.T, tab *docTab, n int, text string) {
	t.Helper()
	if tab == nil || tab.st == nil || tab.untitled != n || tab.path != "" || tab.name() != locales.UntitledTitle(n) {
		t.Fatalf("restored tab = %+v; want %s", tab, locales.UntitledTitle(n))
	}
	if !tab.dirty() || tab.recovered || tab.deleted || tab.conflict || tab.err != nil || tab.st.Buffer.String() != text {
		t.Fatalf("untitled tab text=%q dirty=%v recovered=%v deleted=%v conflict=%v err=%v; want dirty %q",
			tab.st.Buffer.String(), tab.dirty(), tab.recovered, tab.deleted, tab.conflict, tab.err, text)
	}
}

func TestUntitledDraftRoundTrip(t *testing.T) {
	for _, scope := range []string{"workspace", "standalone"} {
		t.Run(scope, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			w, updates := newUntitledDraftTestWorkbench(t, dir)
			if scope == "workspace" {
				openUntitledDraftTestFolder(t, w, updates, root)
			}
			tab := newUntitledDraftTestTab(t, w, "first\nsecond\n")
			w.setTabMetadata(tab, document.UTF16LE, document.CRLF)
			w.run("editor.split")
			if peer := w.activeTab(); peer == nil || peer == tab || peer.st == nil || peer.st.Buffer != tab.st.Buffer {
				t.Fatal("test needs two views of the same buffer")
			}
			newUntitledDraftTestTab(t, w, "")
			state := w.drafts
			if scope == "standalone" {
				if w.standaloneLoad == nil && w.standaloneDrafts == nil {
					t.Fatal("file.new did not request standalone draft ownership")
				}
				pumpUpdatesUntil(t, updates, func() bool { return w.standaloneDrafts != nil })
				state = w.standaloneDrafts
			}
			w.syncDrafts()
			snapshot := waitForUntitledDraftWrite(t, updates, state)
			want := session.Draft{Untitled: 1, Text: "first\nsecond\n", Encoding: document.UTF16LE,
				EOL: document.CRLF, SavedEncoding: tab.savedEnc, SavedEOL: tab.savedEOL}
			if len(snapshot.Drafts) != 1 || snapshot.Drafts[0] != want {
				t.Fatalf("stored drafts = %+v; want one draft %+v", snapshot.Drafts, want)
			}
			w.shutdown()
			restored, restoredUpdates := newUntitledDraftTestWorkbench(t, dir)
			if scope == "workspace" {
				openUntitledDraftTestFolder(t, restored, restoredUpdates, root)
			} else {
				restored.loadStandaloneDrafts(true)
				pumpUpdatesUntil(t, restoredUpdates, func() bool { return restored.standaloneLoad == nil })
			}
			if len(restored.tabs) != 1 {
				t.Fatalf("restored %d tabs; want one untitled draft", len(restored.tabs))
			}
			tab = restored.tabs[0]
			assertUntitledDraftTestTab(t, tab, 1, want.Text)
			if tab.enc != want.Encoding || tab.eol != want.EOL || tab.savedEnc != want.SavedEncoding || tab.savedEOL != want.SavedEOL {
				t.Fatalf("restored encoding/EOL = %s/%s, saved %s/%s", tab.enc, tab.eol, tab.savedEnc, tab.savedEOL)
			}
			if next := newUntitledDraftTestTab(t, restored, ""); next.untitled != 2 {
				t.Fatalf("next untitled number = %d; want 2", next.untitled)
			}
		})
	}
}

func TestUntitledWindowCloseWaitsForDraft(t *testing.T) {
	dir := t.TempDir()
	w, updates := newUntitledDraftTestWorkbench(t, dir)
	tab := newUntitledDraftTestTab(t, w, "latest edit")
	if w.standaloneLoad == nil || w.canCloseImmediately() {
		t.Fatal("native close must take the draft-writing path")
	}
	w.askCloseWithSave(w.tabIDs(), true, w.quitWindow)
	if w.confirm != nil || w.allowClose || !w.hasTab(tab) || w.pendingClose() == nil {
		t.Fatal("window close must keep the tab until the draft write returns, without a confirmation")
	}
	pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
	snapshot := waitForUntitledDraftWrite(t, updates, w.standaloneDrafts)
	if !w.allowClose || w.hasTab(tab) || len(snapshot.Drafts) != 1 || snapshot.Drafts[0].Text != "latest edit" {
		t.Fatalf("window closed=%v, tabs=%d, stored drafts=%+v", w.allowClose, len(w.tabs), snapshot.Drafts)
	}
}

func TestUntitledWindowCloseWithoutOwnerPrompts(t *testing.T) {
	w, _ := newUntitledDraftTestWorkbench(t, "")
	tab := newUntitledDraftTestTab(t, w, "no state directory")
	w.askCloseWithSave(w.tabIDs(), true, w.quitWindow)
	if w.confirm == nil || len(w.confirm.dirty) != 1 || w.confirm.dirty[0] != tab.id || w.allowClose || !w.hasTab(tab) {
		t.Fatal("a dirty untitled editor with no draft owner must ask before closing")
	}
}

func TestUntitledWindowCloseCancelsAfterDraftWriteFailure(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	w, updates := newUntitledDraftTestWorkbench(t, dir)
	openUntitledDraftTestFolder(t, w, updates, root)
	tab := newUntitledDraftTestTab(t, w, "kept edit")
	if err := w.drafts.owner.Close(); err != nil {
		t.Fatal(err)
	}
	canceled := false
	w.requestClose(&closeRequest{saveSession: true, then: w.quitWindow, cancel: func() { canceled = true }})
	pumpUpdatesUntil(t, updates, func() bool { return canceled || w.confirm != nil || w.allowClose })
	if !canceled || w.allowClose || w.pendingClose() != nil || !w.hasTab(tab) || len(w.toasts) == 0 {
		t.Fatal("a draft write error must report the failure, cancel close and retain the editor")
	}
	assertUntitledDraftTestTab(t, tab, 1, "kept edit")
}

func TestUntitledDiscardAndSaveClearDrafts(t *testing.T) {
	for _, action := range []string{"discard", "save"} {
		t.Run(action, func(t *testing.T) {
			dir, dst := t.TempDir(), filepath.Join(t.TempDir(), "saved.txt")
			w, updates := newUntitledDraftTestWorkbench(t, dir)
			tab := newUntitledDraftTestTab(t, w, "draft text")
			pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
			w.syncDrafts()
			state := w.standaloneDrafts
			before := waitForUntitledDraftWrite(t, updates, state)
			if len(before.Drafts) != 1 || before.Drafts[0].Untitled != 1 {
				t.Fatalf("initial draft snapshot = %+v", before)
			}
			if action == "discard" {
				w.run("tab.close")
				if w.confirm == nil || len(w.confirm.dirty) != 1 || w.confirm.dirty[0] != tab.id {
					t.Fatal("closing an individual untitled tab must prompt")
				}
				w.discardClose(w.confirm)
				if !w.hasTab(tab) {
					t.Fatal("discard must wait until the draft is removed")
				}
			} else {
				w.saveDialogFn = func(mygo.SaveDialogOptions) (string, error) { return dst, nil }
				w.run("file.save")
				pumpUpdatesUntil(t, updates, func() bool { return w.saveAsCurrent == nil && !tab.saving })
				if data, err := os.ReadFile(dst); err != nil || string(data) != "draft text" || tab.isUntitled() || tab.dirty() {
					t.Fatalf("saved file = %q, %v; tab untitled=%v dirty=%v", data, err, tab.isUntitled(), tab.dirty())
				}
				w.syncDrafts()
			}
			after := waitForUntitledDraftWrite(t, updates, state)
			if after.Sequence <= before.Sequence || len(after.Drafts) != 0 || w.hasTab(tab) != (action == "save") {
				t.Fatalf("%s left tab open=%v and draft snapshot %+v", action, w.hasTab(tab), after)
			}
		})
	}
}

func TestUntitledWorkspaceSwitchAndCloseRestoreDraft(t *testing.T) {
	dir, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	w, updates := newUntitledDraftTestWorkbench(t, dir)
	openUntitledDraftTestFolder(t, w, updates, first)
	tab := newUntitledDraftTestTab(t, w, "first workspace")
	openUntitledDraftTestFolder(t, w, updates, second)
	if w.hasTab(tab) || len(w.tabs) != 0 {
		t.Fatal("the first workspace draft should not appear in the second workspace")
	}
	openUntitledDraftTestFolder(t, w, updates, first)
	assertUntitledDraftTestTab(t, w.activeTab(), 1, "first workspace")
	w.activeTab().st.Buffer.Set("edited after switching back")
	w.closeFolder()
	pumpUpdatesUntil(t, updates, func() bool { return w.ws == nil || w.confirm != nil })
	if w.confirm != nil || w.ws != nil || len(w.tabs) != 0 {
		t.Fatal("closing the workspace must preserve its untitled draft without prompting")
	}
	openUntitledDraftTestFolder(t, w, updates, first)
	assertUntitledDraftTestTab(t, w.activeTab(), 1, "edited after switching back")
}

func TestUntitledWorkspaceCloseRetainsStandaloneDraft(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	w, updates := newUntitledDraftTestWorkbench(t, dir)
	tab := newUntitledDraftTestTab(t, w, "before opening the workspace")
	pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
	openUntitledDraftTestFolder(t, w, updates, root)
	w.closeFolder()
	pumpUpdatesUntil(t, updates, func() bool { return w.ws == nil || w.confirm != nil })
	if w.ws != nil || w.confirm != nil || w.hasTab(tab) {
		t.Fatal("closing the workspace must hot-exit the standalone tab")
	}
	newUntitledDraftTestTab(t, w, "after closing the workspace")
	pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
	w.syncDrafts()
	drafts := waitForUntitledDraftWrite(t, updates, w.standaloneDrafts).Drafts
	if len(drafts) != 2 || drafts[0].Text != "before opening the workspace" || drafts[1].Text != "after closing the workspace" {
		t.Fatalf("standalone drafts after closing a workspace = %+v; want both edits", drafts)
	}
}

func TestUntitledStandaloneStartupKeepsImmediateInput(t *testing.T) {
	dir := t.TempDir()
	owner, err := session.ClaimStandaloneDrafts(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDraftOwner(owner) })
	if err := owner.Save(session.DraftSnapshot{Sequence: 1, Drafts: []session.Draft{{Untitled: 1, Text: "old draft"}}}); err != nil {
		t.Fatal(err)
	}
	closeDraftOwner(owner)
	w, updates := newUntitledDraftTestWorkbench(t, dir)
	w.loadStandaloneDrafts(true)
	fresh := newUntitledDraftTestTab(t, w, "typed before recovery")
	pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
	if !w.hasTab(fresh) || len(w.tabs) != 2 {
		t.Fatalf("startup retained the typing tab=%v, tab count=%d; want both drafts", w.hasTab(fresh), len(w.tabs))
	}
	assertUntitledDraftTestTab(t, fresh, 2, "typed before recovery")
	for _, tab := range w.tabs {
		if tab != fresh {
			assertUntitledDraftTestTab(t, tab, 1, "old draft")
		}
	}
}

func TestUntitledAppQuitRechecksLatestDraft(t *testing.T) {
	w, updates := newUntitledDraftTestWorkbench(t, t.TempDir())
	tab := newUntitledDraftTestTab(t, w, "before approval")
	pumpUpdatesUntil(t, updates, func() bool { return w.standaloneLoad == nil })
	quitRequests := 0
	a := &App{windows: []*appWindow{{win: &windowTestWindow{focused: func() {}}, wb: w}},
		activate: func() {}, quit: func() { quitRequests++ }}
	a.beforeQuit(&mygo.QuitEvent{})
	pumpUpdatesUntil(t, updates, func() bool { return quitRequests == 1 || w.confirm != nil })
	if w.confirm != nil || !w.hasTab(tab) || w.allowClose || quitRequests != 1 {
		t.Fatal("quit approval must keep the tab without prompting until native quit is retried")
	}
	tab.st.Buffer.Set("after approval")
	a.beforeQuit(&mygo.QuitEvent{})
	pumpUpdatesUntil(t, updates, func() bool { return quitRequests == 2 || w.confirm != nil })
	snapshot := waitForUntitledDraftWrite(t, updates, w.standaloneDrafts)
	if w.confirm != nil || !w.hasTab(tab) || quitRequests != 2 || len(snapshot.Drafts) != 1 || snapshot.Drafts[0].Text != "after approval" {
		t.Fatalf("quit must reapprove the edited buffer; requests=%d, draft snapshot=%+v", quitRequests, snapshot)
	}
	a.beforeQuit(&mygo.QuitEvent{})
	if a.quitting != nil || !w.allowClose || w.hasTab(tab) {
		t.Fatal("the reapproved quit must commit the close")
	}
	w.shutdown()
	loaded := openStandaloneDrafts(w.stateDir(), "", true)
	t.Cleanup(func() { closeDraftOwner(loaded.owner) })
	if loaded.err != nil || len(loaded.records) != 1 || loaded.records[0].draft.Text != "after approval" {
		t.Fatalf("native shutdown lost the last approved draft: %+v", loaded)
	}
}
