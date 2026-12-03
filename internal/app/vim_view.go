package app

import (
	"context"
	"slices"
	"sync/atomic"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
)

type vimWindow struct {
	active   *vimView
	register vim.Register
	bufferID map[weak.Pointer[editor.Buffer]]vim.BufferID
}

var nextVimBufferID atomic.Uint64

type vimView struct {
	vimEditor
	session     vim.Session
	prompt      ui.Handle
	focusLost   bool
	generation  uint64
	job         *vimJob
	visibleRows int
	writeQuit   *vimWriteQuit
}

type vimJob struct {
	frame      vim.Frame
	selections []editor.Selection
	group      int
	cancel     context.CancelFunc
}

type VimSuspendedReason uint8

const (
	VimNotSuspended VimSuspendedReason = iota
	VimSuspendedDiff
	VimSuspendedMerge
	VimSuspendedSelectionHistory
	VimSuspendedNonEditor
)

type VimStatus struct {
	Enabled, Active, ReadOnly bool
	SuspendedReason           VimSuspendedReason
	vim.Status
}

func (w *Workbench) vimStatus(t *docTab) VimStatus {
	if !w.set.EditorVimMode {
		return VimStatus{}
	}
	if v := w.vimViewFor(t); v != nil {
		return VimStatus{Enabled: true, Active: true, ReadOnly: v.Read().ReadOnly, Status: v.session.Status()}
	}
	return VimStatus{Enabled: true, SuspendedReason: t.vimSuspendedReason()}
}

func (t *docTab) vimSuspendedReason() VimSuspendedReason {
	if t != nil {
		switch t.kind {
		case kindDiff:
			return VimSuspendedDiff
		case kindMerge:
			return VimSuspendedMerge
		case kindSelectionHistory:
			return VimSuspendedSelectionHistory
		}
	}
	return VimSuspendedNonEditor
}

func (t *docTab) vimState() *editor.State {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		return nil
	}
	// Diff and merge use DiffView, whose private side editors cannot expose
	// per-side input or character selections in MyGo v0.10.0.
	if t.kind == kindRevision || t.kind == kindText && t.mdMode != mdModePreview {
		return t.st
	}
	return nil
}

func (w *Workbench) vimViewFor(t *docTab) *vimView {
	st := t.vimState()
	if !w.set.EditorVimMode || w.shutDown || st == nil || !w.hasTab(t) {
		return nil
	}
	if view := t.vim; view != nil {
		if view.current() {
			return view
		}
		t.resetVim()
	}
	key := weak.Make(st.Buffer)
	id := w.vim.bufferID[key]
	if id == 0 {
		if w.vim.bufferID == nil {
			w.vim.bufferID = make(map[weak.Pointer[editor.Buffer]]vim.BufferID)
		}
		for known := range w.vim.bufferID {
			if known.Value() == nil {
				delete(w.vim.bufferID, known)
			}
		}
		id = vim.BufferID(nextVimBufferID.Add(1))
		w.vim.bufferID[key] = id
	}
	t.vim = &vimView{vimEditor: vimEditor{tab: t, state: st, buffer: st.Buffer, id: id}}
	return t.vim
}

func (t *docTab) resetVim() {
	if v := t.vim; v != nil {
		v.cancelWork()
		v.EndInsertGroup()
		v.session.Reset()
		t.vim = nil
	}
}

func (w *Workbench) resetVimViews() {
	for _, tab := range w.tabs {
		tab.resetVim()
	}
	w.vim.active = nil
}

func (w *Workbench) syncVimActivity() {
	t := w.activeTab()
	var active *vimView
	if t != nil {
		active = t.vim
		if active != nil && !active.current() {
			t.resetVim()
			active = nil
		}
	}
	if old := w.vim.active; old != nil && old != active {
		old.cancelWork()
		old.EndInsertGroup()
	}
	w.vim.active = active
	if active != nil && active.job != nil && !active.job.matches(active) {
		active.cancelWork()
	}
}

func (w *Workbench) syncVimFocus(c *ui.Context) {
	if t := w.activeTab(); t != nil && t.vim != nil {
		t.vim.focusLost = !t.editorHandle.Focused(c) && !t.vim.prompt.FocusWithin(c)
	}
	w.syncVimActivity()
}

func (v *vimView) cancelWork() {
	if v.job != nil {
		v.job.cancel()
		v.job = nil
	}
	v.generation++
	v.session.CancelWork()
}

func (job *vimJob) matches(v *vimView) bool {
	current := v.Read()
	return current.BufferID != 0 && current.BufferID == job.frame.BufferID &&
		current.Text.Version() == job.frame.Text.Version() &&
		v.tab.group == job.group && slices.Equal(v.state.Selections(), job.selections) && !v.focusLost
}

func (w *Workbench) cancelVimInput(t *docTab, ev ui.InputEvent) {
	if t == nil || t.vim == nil || t.vim.job == nil {
		return
	}
	switch ev.Kind {
	case ui.InputKeyDown, ui.InputText, ui.InputCommand, ui.InputPointerDown:
		t.vim.cancelWork()
	}
}

func (w *Workbench) vimReadOnlyInput(t *docTab, e ui.Element) {
	if w.set.EditorVimMode && t.vimState() != nil && t.st.ReadOnly {
		e.TextCaret(ui.Rect{}).InputMethod(false)
	}
}

// executeVim is the document request entry point. Key routing is separate.
func (w *Workbench) executeVim(t *docTab, req vim.Request) error {
	v := w.vimViewFor(t)
	if v == nil && w.set.EditorVimMode && w.activeTab() == t && t != nil && t.vimState() == nil {
		return vimError(vim.Suspended)
	}
	if v == nil || w.activeTab() != t {
		return vimError(vim.StaleSnapshot)
	}
	w.syncVimActivity()
	if req.Kind != vim.RequestNone {
		v.cancelWork()
	}
	return v.session.Execute(req, vim.Host{
		Editor: v, Actions: vimActions{w: w, view: v}, Register: &w.vim.register,
		HalfPage: v.halfPage,
		Search: func(frame vim.Frame, compute func(context.Context) (vim.SearchResult, error), done func(vim.SearchResult, error)) {
			ctx, publish := w.startVimJob(v, frame)
			go func() {
				result, err := compute(ctx)
				publish(func() { done(result, err) })
			}()
		},
		Resolve: func(frame vim.Frame, req vim.Request, cursor vim.CursorState, done func(vim.Target, error)) {
			ctx, publish := w.startVimJob(v, frame)
			go func() {
				target, err := vim.ResolveTargetContext(ctx, frame, req, cursor)
				publish(func() { done(target, err) })
			}()
		},
	})
}

func (w *Workbench) ownsVimView(v *vimView) bool {
	return !w.shutDown && w.set.EditorVimMode && w.hasTab(v.tab) && v.tab.vim == v && v.current()
}

func (w *Workbench) startVimJob(v *vimView, frame vim.Frame) (context.Context, func(func())) {
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	v.job = &vimJob{frame: frame, selections: v.state.Selections(), group: v.tab.group, cancel: cancel}
	generation := v.generation
	return ctx, func(done func()) {
		w.update(func() {
			if v.generation != generation || v.job == nil {
				return
			}
			if !w.ownsVimView(v) || w.activeTab() != v.tab || !v.job.matches(v) {
				v.cancelWork()
				return
			}
			v.job.cancel()
			v.job = nil
			done()
		})
	}
}
