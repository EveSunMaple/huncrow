package app

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) openStandaloneFile(path string, preview bool) *docTab {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		w.toast(locales.OpenDocumentFailed(fs.ErrInvalid.Error()))
		return nil
	}
	if !w.ensureStandaloneDrafts(func() { w.openStandaloneFile(path, preview) }, nil) {
		return nil
	}
	return w.openDocument(path, preview, w.activeGroup, standaloneDocument)
}

type standaloneOpen struct {
	open, failed func()
}

// ensureStandaloneDrafts starts recovery and ownership, optionally queuing an open until ready.
func (w *Workbench) ensureStandaloneDrafts(open, failed func()) bool {
	if w.shutDown {
		return false
	}
	if w.standaloneDrafts != nil || w.standaloneBusy || w.stateDir() == "" {
		return true
	}
	w.standalonePending = append(w.standalonePending, standaloneOpen{open, failed})
	if w.standaloneLoad == nil {
		w.loadStandaloneDrafts(false)
	}
	return false
}

func openStandaloneDrafts(dir string, fallback document.Encoding, recoverOnly bool) loadedDrafts {
	owner, err := session.ClaimStandaloneDrafts(dir, recoverOnly)
	drafts := readDraftOwner(owner, err, nil, fallback)
	if recoverOnly && drafts.err == nil && len(drafts.records) == 0 {
		closeDraftOwner(drafts.owner)
		return loadedDrafts{}
	}
	return drafts
}

// Startup only takes ownership if there is a draft to restore. An explicit
// open waits for ownership before presenting an editable standalone tab.
func (w *Workbench) loadStandaloneDrafts(recoverOnly bool) {
	dir := w.stateDir()
	if dir == "" {
		w.startWorkspace()
		return
	}
	// Only the UI or shutdown consumes the result. The worker can publish it
	// even when the window can no longer run the queued update.
	load := make(chan loadedDrafts, 1)
	w.standaloneLoad = load
	fallback := w.fallbackEncoding()
	go func() {
		load <- openStandaloneDrafts(dir, fallback, recoverOnly)
		w.update(func() {
			if w.standaloneLoad == load {
				w.finishStandaloneDraftLoad(<-load, recoverOnly)
			}
		})
	}()
}

func (w *Workbench) finishStandaloneDraftLoad(drafts loadedDrafts, recoverOnly bool) {
	defer w.continueClose()
	w.standaloneLoad = nil
	switch {
	case errors.Is(drafts.err, session.ErrDraftsInUse):
		w.standaloneBusy = true
		w.resumeStandaloneOpens(false)
	case drafts.err != nil:
		closeDraftOwner(drafts.owner)
		msg := locales.DraftRestoreFailed(drafts.err.Error())
		w.logf(outputApp, true, msg)
		w.toast(msg)
		w.resumeStandaloneOpens(true)
	case drafts.owner != nil:
		w.installDrafts(drafts, true)
		w.resumeStandaloneOpens(false)
		w.syncDrafts()
	case len(w.standalonePending) != 0:
		w.loadStandaloneDrafts(false)
	}
	if recoverOnly {
		w.startWorkspace()
	}
}

func (w *Workbench) resumeStandaloneOpens(failed bool) {
	pending := w.standalonePending
	w.standalonePending = nil
	for _, req := range pending {
		switch {
		case !failed && req.open != nil:
			req.open()
		case failed && req.failed != nil:
			req.failed()
		}
	}
}

func (w *Workbench) closeStandaloneDrafts() {
	if load := w.standaloneLoad; load != nil {
		w.standaloneLoad = nil
		closeDraftOwner((<-load).owner)
	}
	w.standalonePending = nil
	if w.standaloneDrafts != nil {
		closeDraftOwner(w.standaloneDrafts.owner)
		w.standaloneDrafts = nil
	}
}

func (w *Workbench) startWorkspace() {
	w.loadRecent(w.restoreRecent)
}
