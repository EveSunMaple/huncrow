package app

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/locales"
)

const actionSaveAs = "file.saveAs"

func (t *docTab) canSaveAs() bool {
	return t != nil && t.kind == kindText && t.st != nil
}

func (w *Workbench) saveAsActive() {
	w.saveAs(w.activeTab())
}

func (w *Workbench) saveAs(t *docTab) {
	if !t.canSaveAs() || w.savingTab(t) != nil || w.win == nil {
		return
	}
	t.saving = true
	win, source := w.win, snapshotReload(t)
	ext := filepath.Ext(t.name())
	copyName := locales.SaveAsCopyName(strings.TrimSuffix(t.name(), ext)) + ext
	opts := mygo.SaveDialogOptions{
		Parent: win, Title: locales.ActionFileSaveAs(), ButtonLabel: locales.ActionSave(),
		DefaultPath: filepath.Join(filepath.Dir(source.path), copyName), CreateDirectories: true,
	}
	go func() {
		path, err := mygo.Dialog.Save(opts)
		w.update(func() { w.saveAsPicked(t, source, path, err) })
	}()
}

func (w *Workbench) saveAsPicked(t *docTab, source reloadSnapshot, path string, err error) {
	if err != nil || path == "" || !w.isSameDocument(t, source) {
		w.endSaveAs(t)
		if err != nil {
			w.reportSaveAsFailure(t.name(), err)
		}
		return
	}
	path = filepath.Clean(path)
	if fsutil.EqualPath(path, source.path) || w.tabForPath(path) != nil {
		w.endSaveAs(t)
		w.reportSaveAsFailure(filepath.Base(path), document.ErrConflict)
		return
	}
	finish := w.beginFileChange([]string{path})
	if finish == nil {
		w.endSaveAs(t)
		return
	}
	before := snapshotReload(t)
	result := w.prepareSave(t, before)
	opts := document.SaveOptions{TrimTrailingSpace: w.set.FilesTrimTrailing, FinalNewline: w.set.FilesFinalNewline}
	go func() {
		result = result.write(path, document.Stamp{}, opts)
		w.update(func() {
			defer finish()
			w.savedAs(t, path, result)
		})
	}()
}

func (w *Workbench) endSaveAs(t *docTab) {
	recheck := t.recheck
	done := t.finishSave()
	if recheck && w.hasTab(t) {
		w.check(t)
	}
	w.continueClose()
	if done != nil {
		done(false)
	}
}

func (w *Workbench) reportSaveAsFailure(name string, err error) {
	reason := err.Error()
	if errors.Is(err, document.ErrConflict) {
		reason = locales.SaveAsDestinationExists()
	}
	msg := locales.SaveFailed(name, reason)
	w.logf(outputApp, true, msg)
	w.toast(msg)
}

func (w *Workbench) savedAs(t *docTab, path string, result saveResult) {
	defer w.endSaveAs(t)
	if result.err != nil {
		w.abortClose(t)
		w.reportSaveAsFailure(filepath.Base(path), result.err)
		return
	}
	if result.verifyErr != nil {
		w.abortClose(t)
		w.reportSaveAsFailure(filepath.Base(path), result.verifyErr)
		return
	}
	if result.diskState != document.Unchanged {
		w.abortClose(t)
		w.reportSaveAsFailure(filepath.Base(path), document.ErrConflict)
		return
	}
	if !w.isSameDocument(t, result.before) {
		return
	}
	if w.tabForPath(path) != nil {
		w.toast(locales.SaveAsCopyStillOpen(filepath.Base(path)))
		return
	}
	views := []*docTab{t}
	for _, peer := range w.peerTabs(t) {
		if peer.st != nil && peer.st.Buffer == result.before.st.Buffer {
			views = append(views, peer)
		}
	}
	if !t.langOverride {
		t.st.Buffer.SetLanguage(languageFor(path))
	}
	for _, tab := range views {
		releaseMedia(tab)
		w.lspCloseTab(tab)
		tab.path, tab.lossy, tab.preview = path, false, false
		tab.scope = nil
		if tab.access == workspaceDocument {
			tab.access = externalDocument
		}
		tab.pathGen++
		tab.st.Label = tab.name()
		tab.st.ReadOnly = tab.info == infoLongLine || tab.info == infoLarge
		if tab.info == infoReadOnly {
			tab.info = infoNone
		}
	}
	result.before.path = path
	w.applySavedDocument(t, result)
	for _, tab := range views {
		w.loadBase(tab)
	}
	w.noteActiveEditorChanged()
	w.syncOpenDocuments()
	w.noteRecent(path)
}
