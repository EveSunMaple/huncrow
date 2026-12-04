package app

import (
	"slices"

	"github.com/egoist/mygo"
)

type quitApproval struct {
	valid  func() bool
	commit func()
}

type quitPlan struct {
	approvals   map[*appWindow]quitApproval
	waiting     *appWindow
	approvedAll bool
}

func (a *App) requestQuit() { a.quit() }

func (a *App) beforeQuit(e *mygo.QuitEvent) {
	if e.SessionEnding {
		a.quitting = nil
		a.rememberWindows()
		for _, w := range a.windows {
			w.wb.shutdown()
		}
		return
	}
	if plan := a.quitting; plan != nil {
		if !plan.approvedAll {
			e.PreventDefault()
			return
		}
		// The user could edit or open a window while the second native quit
		// was queued. Recheck all approvals before dropping any tabs.
		if next := a.nextQuitWindow(plan); next != nil {
			e.PreventDefault()
			plan.approvedAll = false
			a.askQuitWindow(plan, next)
			return
		}
		a.rememberWindows()
		for _, w := range a.windows {
			if approval, ok := plan.approvals[w]; ok {
				approval.commit()
			}
		}
		a.quitting = nil
		return
	}
	if !slices.ContainsFunc(a.windows, func(w *appWindow) bool { return !w.wb.canCloseImmediately() }) {
		a.rememberWindows()
		return
	}
	e.PreventDefault()
	a.quitting = &quitPlan{approvals: make(map[*appWindow]quitApproval)}
	a.advanceQuit(a.quitting)
}

func (a *App) advanceQuit(plan *quitPlan) {
	if a.quitting != plan || plan.waiting != nil {
		return
	}
	if next := a.nextQuitWindow(plan); next != nil {
		a.askQuitWindow(plan, next)
		return
	}
	plan.approvedAll = true
	a.quit()
}

func (a *App) nextQuitWindow(plan *quitPlan) *appWindow {
	for _, w := range a.windows {
		if w.wb.canCloseImmediately() {
			delete(plan.approvals, w)
			continue
		}
		if approval, ok := plan.approvals[w]; ok && approval.valid() {
			continue
		}
		return w
	}
	return nil
}

func (a *App) askQuitWindow(plan *quitPlan, w *appWindow) {
	plan.waiting = w
	a.focus(w)
	w.wb.askQuitApproval(func(approval quitApproval) {
		if a.quitting == plan && plan.waiting == w {
			plan.approvals[w] = approval
			plan.waiting = nil
			a.advanceQuit(plan)
		}
	}, func() {
		if a.quitting == plan {
			a.quitting = nil
		}
	})
}

func (w *Workbench) askQuitApproval(approved func(quitApproval), canceled func()) {
	w.updateLive(func() {
		w.requestClose(&closeRequest{saveSession: true, approve: approved, cancel: canceled})
	})
}

func (w *Workbench) approveQuit(req *draftClose) {
	req.approve(quitApproval{
		valid: func() bool { return w.pendingClose() == nil && !w.draftCloseChanged(req) },
		commit: func() {
			// Native OnClose flushes the kept drafts and clears discarded
			// file drafts before releasing the owners.
			w.finalizeClose(req)
			w.allowClose = true
		},
	})
}
