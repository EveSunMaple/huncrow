package vim

const (
	NoUndo     MessageCode = "NoUndo"
	NoRedo     MessageCode = "NoRedo"
	EditFailed MessageCode = "EditFailed"
)

// Editor binds one view and is used on its owning goroutine. Its adapter keeps
// the requested view bound to the original buffer throughout an operation.
//
// Read supplies a stable, nonzero BufferID and an immutable LF-normalized
// snapshot. Different buffer instances must have different IDs even at the
// same version. Apply rechecks buffer ID, version and write permission before
// replacing the text and setting After in one operation. Select is allowed in
// read-only views.
//
// OpenLine verifies the expected frame and write permission. It opens the
// line relative to expected.Primary.Head regardless of the selection direction
// or secondary selections. Native indentation and EOL handling apply, and the
// returned head is the insertion point. A rejected Apply or OpenLine leaves
// text, history and all selections unchanged.
//
// History rechecks permission, takes one step in the native undo/redo stack,
// and collapses to one valid Normal-mode grapheme caret in that operation. It
// returns that caret on success. A false result leaves text, history and
// selections unchanged. The controller uses the returned caret directly.
//
// Apply with BeginInsertGroup groups the change and the ensuing native Insert
// input into one undo step for this view and buffer. This requires a group
// that spans input events. MyGo's Buffer.Transact around Apply alone ends
// before subsequent input. EndInsertGroup is infallible and idempotent. The
// controller calls it after a successful Insert exit. The adapter also closes
// the group on Vim reset or disable, view teardown, buffer replacement or loss
// of ownership. The group includes edits from the initiating view only.
type Editor interface {
	Read() Frame
	Select(Selection) error
	Apply(Change) error
	OpenLine(above bool, expected Frame) (head int, err error)
	History(redo bool) (head int, ok bool)
	EndInsertGroup()
}

// ExecuteEdit handles editing, insert-mode transitions and history for one
// view. The caller supplies its window's register and publishes the returned
// value after success. Other requests are handled by the view controller.
func (s *Session) ExecuteEdit(editor Editor, req Request, reg Register) (Register, error) {
	return s.executeEditWithFrame(editor, editor.Read(), req, reg)
}

func (s *Session) executeEditWithFrame(editor Editor, frame Frame, req Request, reg Register) (Register, error) {
	result, next, err := s.executeEdit(editor, frame, req, reg)
	if err != nil {
		return reg, s.finishError(err, EditFailed, false)
	}
	s.Finish(result)
	return next, nil
}

func (s *Session) executeEdit(editor Editor, frame Frame, req Request, reg Register) (Result, Register, error) {
	if req.Kind == RequestAction {
		action, err := ParseEx(req.PromptText)
		if err != nil {
			return Result{}, reg, err
		}
		if action != Redo {
			return Result{}, reg, commandError(UnknownCommand, req.PromptText)
		}
		req.Kind, req.History = RequestHistory, HistoryRedo
	}
	writes := writesEditor(req)
	if frame.ReadOnly && writes {
		return Result{}, reg, commandError(ReadOnly)
	}
	if frame.BufferID == 0 || frame.Text == nil {
		return Result{}, reg, commandError(StaleSnapshot)
	}
	if req.Kind == RequestHistory {
		current := editor.Read()
		if current.ReadOnly {
			return Result{}, reg, commandError(ReadOnly)
		}
		if !sameFrame(current, frame) {
			return Result{}, reg, commandError(StaleSnapshot)
		}
		result, err := executeHistory(editor, req)
		return result, reg, err
	}
	plan, err := planEditorRequest(frame, req, s.cursor, reg)
	if err != nil {
		return Result{}, reg, err
	}
	return s.commitEdit(editor, frame, req, plan, reg)
}

func writesEditor(req Request) bool {
	return req.Kind == RequestHistory || req.Kind == RequestMode && req.TargetMode == Insert ||
		req.Kind == RequestEdit && req.Operator != OperatorYank
}

func sameFrame(a, b Frame) bool {
	return a.BufferID != 0 && a.BufferID == b.BufferID && a.Text != nil && b.Text != nil &&
		a.Text.Version() == b.Text.Version() && a.Primary == b.Primary && a.SelectionCount == b.SelectionCount
}

func (s *Session) commitEdit(editor Editor, frame Frame, req Request, plan EditPlan, reg Register) (Result, Register, error) {
	current := editor.Read()
	if current.ReadOnly && writesEditor(req) {
		return Result{}, reg, commandError(ReadOnly)
	}
	if !sameFrame(current, frame) {
		return Result{}, reg, commandError(StaleSnapshot)
	}
	result, err := applyEditPlan(editor, current, plan)
	if err != nil {
		return Result{}, reg, err
	}
	if req.Kind == RequestMode && req.Motion == MotionExitInsert {
		editor.EndInsertGroup()
	}
	if plan.Register != nil {
		reg = *plan.Register
	}
	return result, reg, nil
}

func planEditorRequest(frame Frame, req Request, cursor CursorState, reg Register) (EditPlan, error) {
	if req.Kind != RequestEdit && req.Kind != RequestMode {
		return EditPlan{}, commandError(UnknownCommand)
	}
	target, err := ResolveTarget(frame, req, cursor)
	if err != nil {
		return EditPlan{}, err
	}
	if req.Kind == RequestMode {
		return EditPlan{Selection: target.Selection, Mode: req.TargetMode}, nil
	}
	return PlanEdit(frame, EditRequest{Request: req, Target: target}, reg)
}

func applyEditPlan(editor Editor, frame Frame, plan EditPlan) (Result, error) {
	selection := plan.Selection
	var err error
	switch {
	case plan.OpenLine != EditNone:
		var head int
		head, err = editor.OpenLine(plan.OpenLine == EditOpenAbove, frame)
		selection = caret(head)
	case plan.Change != nil:
		err = editor.Apply(*plan.Change)
	case frame.Primary != selection || frame.SelectionCount != 1:
		err = editor.Select(selection)
	}
	if err != nil {
		return Result{}, err
	}
	return editResult(plan.Mode, selection), nil
}

func executeHistory(editor Editor, req Request) (Result, error) {
	redo := req.History == HistoryRedo
	if !redo && req.History != HistoryUndo {
		return Result{}, commandError(UnknownCommand)
	}
	var head int
	for step := range max(1, req.Count) {
		if next, ok := editor.History(redo); ok {
			head = next
			continue
		}
		if step > 0 {
			break
		}
		if redo {
			return Result{}, commandError(NoRedo)
		}
		return Result{}, commandError(NoUndo)
	}
	return editResult(Normal, caret(head)), nil
}

func editResult(mode Mode, selection Selection) Result {
	return Result{
		Success: true, Mode: &mode,
		Cursor: &CursorState{Anchor: selection.Anchor, Head: selection.Head},
	}
}
