package app

import (
	"context"
	"errors"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/vim"
)

type vimActions struct {
	w    *Workbench
	view *vimView
}

type vimWriteQuit struct {
	start    reloadSnapshot
	untitled bool
	edited   bool
	waiters  []func(vim.ActionResult)
	result   *vim.ActionResult
}

func (a vimActions) Dispatch(action vim.Action, done func(vim.ActionResult)) {
	if !a.w.ownsVimView(a.view) {
		done(vim.ActionResult{Err: vimError(vim.StaleSnapshot)})
		return
	}
	v := a.view
	viewID := v.viewID
	v.actionGen++
	generation := v.actionGen
	v.pendingAction = action
	complete := done
	done = func(result vim.ActionResult) {
		owned := a.w.ownsVimView(v) && v.viewID == viewID
		current := owned && v.actionGen == generation
		if current {
			v.pendingAction = vim.ActionNone
		}
		// A superseded action must not wipe a prompt the user opened after
		// it; its failure stays visible in the tab's own save feedback.
		if !current && v.session.Status().PromptKind != vim.PromptNone {
			return
		}
		if owned && result.Err != nil {
			v.notice = vim.Message{}
			v.cancelPrompt()
		}
		complete(result)
	}
	if action == vim.Close {
		a.close(nil, done)
		return
	}
	if a.view.Read().ReadOnly {
		done(vim.ActionResult{Err: vimError(vim.ReadOnly)})
		return
	}
	switch action {
	case vim.Save:
		a.save(func(err error) {
			if a.w.ownsVimView(v) && v.viewID == viewID {
				if err == nil && v.actionGen == generation && a.w.activeTab() == v.tab && v.session.Status().PromptKind == vim.PromptNone {
					v.notice = vim.Message{Code: vimMessageSaved, Severity: vim.SeverityInfo}
				}
				done(vim.ActionResult{Err: err})
			}
		})
	case vim.SaveAndClose:
		a.writeQuit(done)
	default:
		done(vim.ActionResult{Err: vimError(vim.UnknownCommand)})
	}
}

func (a vimActions) save(done func(error)) {
	w, t := a.w, a.view.tab
	if t.path != "" && t.canSaveOriginal() && !t.needsClosePrompt() && t.saveErr == nil &&
		w.savingTab(t) == nil && !w.isQueuedForSaveAs(t) && !w.tree.changingPath(t.path) {
		done(nil)
		return
	}
	original, untitled := snapshotReload(t), t.isUntitled()
	complete := func(saved bool) {
		switch {
		case !w.isSameDocument(t, original):
			done(vimError(vim.StaleSnapshot))
		case saved:
			done(nil)
		case t.lossy:
			done(document.ErrLossy)
		case t.saveErr != nil:
			done(t.saveErr)
		case t.conflict:
			done(document.ErrConflict)
		default:
			done(vimError(vim.ActionFailed))
		}
	}
	saveAsDone := func(err error) {
		switch {
		case !untitled && !w.isSameDocument(t, original):
			err = vimError(vim.StaleSnapshot)
		case errors.Is(err, context.Canceled):
			err = vimError(vim.Canceled)
		}
		done(err)
	}
	if job := w.saveAsCurrent; job != nil && sameSaveAsTab(job.tab, t) {
		job.done = chainSaveAsDone(job.done, saveAsDone)
		return
	}
	for i := range w.saveAsQueue {
		job := &w.saveAsQueue[i]
		if sameSaveAsTab(job.tab, t) {
			job.done = chainSaveAsDone(job.done, saveAsDone)
			return
		}
	}
	if untitled {
		w.saveUntitledAfter(t, false, saveAsDone)
		return
	}
	w.saveTabAfter(t, false, complete)
}

func (a vimActions) writeQuit(done func(vim.ActionResult)) {
	v := a.view
	if pending := v.writeQuit; pending != nil {
		if pending.result != nil {
			done(*pending.result)
		} else {
			pending.waiters = append(pending.waiters, done)
		}
		return
	}
	t := v.tab
	ticket := &vimWriteQuit{
		start: snapshotReload(t), untitled: t.isUntitled(), waiters: []func(vim.ActionResult){done},
	}
	v.writeQuit = ticket
	a.save(func(err error) {
		if !a.w.ownsVimView(v) || v.writeQuit != ticket {
			return
		}
		if err == nil && !ticket.canClose(t) {
			err = vimError(vim.StaleSnapshot)
		}
		if err != nil {
			v.writeQuit = nil
			ticket.finish(vim.ActionResult{Err: err})
			return
		}
		a.close(ticket, ticket.finish)
	})
}

func (ticket *vimWriteQuit) finish(result vim.ActionResult) {
	ticket.result = &result
	waiters := ticket.waiters
	ticket.waiters = nil
	for _, done := range waiters {
		done(result)
	}
}

func (ticket *vimWriteQuit) canClose(t *docTab) bool {
	if ticket.edited || t.needsClosePrompt() || t.isUntitled() || t.path == "" ||
		t.loadGen != ticket.start.loadGen || t.metaVer != ticket.start.metaVer {
		return false
	}
	if ticket.untitled {
		return t.pathGen == ticket.start.pathGen+1
	}
	return t.path == ticket.start.path && t.pathGen == ticket.start.pathGen
}

func (a vimActions) close(ticket *vimWriteQuit, done func(vim.ActionResult)) {
	w, v := a.w, a.view
	t, before := v.tab, snapshotReload(v.tab)
	// A pending native close can wait for I/O or draft persistence. Keep
	// checking the original document when that pipeline resumes.
	valid := func() bool {
		if !w.ownsVimView(v) || t.loadGen != before.loadGen {
			return false
		}
		return ticket == nil || v.writeQuit == ticket &&
			ticket.canClose(t) && sameAutoSaveRevision(before, snapshotReload(t))
	}
	cancelled := false
	release := func() {
		if v.writeQuit == ticket {
			v.writeQuit = nil
		}
	}
	w.requestClose(&closeRequest{
		ids: []int{t.id}, valid: valid, then: release,
		cancel: func() { cancelled = true; release() },
	})
	switch {
	case cancelled:
		done(vim.ActionResult{Err: vimError(vim.Canceled)})
	case w.hasTab(t):
		done(vim.ActionResult{Disposition: vim.CloseRequested})
	default:
		done(vim.ActionResult{Disposition: vim.Closed})
	}
}

func (w *Workbench) noteVimSaveCompletion(t *docTab, before reloadSnapshot) {
	if !w.set.EditorVimMode {
		return
	}
	for _, tab := range w.tabs {
		v := tab.vim
		if v == nil || v.writeQuit == nil || !v.current() || v.buffer != t.st.Buffer {
			continue
		}
		ticket := v.writeQuit
		ticket.edited = ticket.edited || v.buffer.Version() != before.version ||
			ticket.untitled && ticket.start.version != before.version
	}
}

func (w *Workbench) noteVimSaveEdited(buffer *editor.Buffer) {
	if !w.set.EditorVimMode {
		return
	}
	for _, tab := range w.tabs {
		if v := tab.vim; v != nil && v.writeQuit != nil && v.buffer == buffer && v.current() {
			v.writeQuit.edited = true
		}
	}
}
