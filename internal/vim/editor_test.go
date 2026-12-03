package vim

import (
	"strings"
	"sync/atomic"
	"testing"
)

type editSnapshot struct {
	memoryText
	version uint64
}

func (text editSnapshot) Version() uint64 { return text.version }

type editState struct {
	text      string
	selection Selection
}

type editStep struct{ before, after editState }

type editWindow struct {
	register  Register
	clipboard string
}

type editView struct {
	state    editState
	session  Session
	window   *editWindow
	bufferID BufferID
	version  uint64
	readOnly bool

	steps                []editStep
	step                 int
	applies              int
	selects              int
	opens                []bool
	history              []bool
	onRead               func()
	applyErr             error
	openErr              error
	selectErr            error
	keepHistorySelection bool
	insertGroup          bool
}

var _ Editor = (*editView)(nil)

var nextEditBufferID atomic.Uint64

func newEditView(doc editState, window *editWindow) *editView {
	return &editView{state: doc, window: window, bufferID: BufferID(nextEditBufferID.Add(1)), version: 1}
}

func (view *editView) Read() Frame {
	if view.onRead != nil {
		view.onRead()
	}
	return Frame{
		BufferID: view.bufferID,
		Text:     editSnapshot{memoryText(view.state.text), view.version}, Primary: view.state.selection,
		SelectionCount: 1, ReadOnly: view.readOnly,
	}
}

func (view *editView) Select(selection Selection) error {
	view.selects++
	if view.selectErr != nil {
		return view.selectErr
	}
	view.state.selection = selection
	return nil
}

func (view *editView) Apply(change Change) error {
	view.applies++
	if view.readOnly {
		return commandError(ReadOnly)
	}
	if view.applyErr != nil {
		return view.applyErr
	}
	if change.BufferID == 0 || change.BufferID != view.bufferID || change.Version != view.version {
		return commandError(StaleSnapshot)
	}
	doc := view.state.text
	view.record(editState{doc[:change.Start] + change.Text + doc[change.End:], change.After})
	view.insertGroup = change.BeginInsertGroup
	return nil
}

func (view *editView) OpenLine(above bool, expected Frame) (int, error) {
	view.opens = append(view.opens, above)
	if view.readOnly {
		return 0, commandError(ReadOnly)
	}
	if view.openErr != nil {
		return 0, view.openErr
	}
	if expected.BufferID == 0 || expected.BufferID != view.bufferID ||
		expected.Text.Version() != view.version || expected.Primary != view.state.selection {
		return 0, commandError(StaleSnapshot)
	}
	doc := memoryText(view.state.text)
	line := doc.LineOf(expected.Primary.Head)
	start, end := doc.LineStart(line), doc.LineEnd(line)
	content := doc.Slice(start, end)
	indent := content[:len(content)-len(strings.TrimLeft(content, " \t"))]
	at, replacement, head := end, "\n"+indent, end+1+len(indent)
	if above {
		at, replacement, head = start, indent+"\n", start+len(indent)
	}
	view.record(editState{doc.Slice(0, at) + replacement + doc.Slice(at, doc.Len()), caret(head)})
	return head, nil
}

func (view *editView) record(after editState) {
	view.steps = append(view.steps[:view.step], editStep{view.state, after})
	view.state = after
	view.step++
	view.version++
}

func (view *editView) History(redo bool) (int, bool) {
	view.history = append(view.history, redo)
	if view.readOnly || (redo && view.step == len(view.steps)) || (!redo && view.step == 0) {
		return 0, false
	}
	step := view.step
	var next editState
	if redo {
		next = view.steps[step].after
		step++
	} else {
		step--
		next = view.steps[step].before
	}
	if view.keepHistorySelection {
		next.selection = view.state.selection
	}
	target, err := ResolveTarget(Frame{Text: memoryText(next.text), Primary: next.selection},
		Request{Kind: RequestSelect, Mode: Normal, TargetMode: Normal}, CursorState{})
	if err != nil {
		panic(err)
	}
	next.selection = target.Selection
	view.state = next
	view.step = step
	view.version++
	return next.selection.Head, true
}

func (view *editView) EndInsertGroup() { view.insertGroup = false }

func (view *editView) insertText(value string) {
	head := view.state.selection.Head
	doc := view.state.text
	after := editState{doc[:head] + value + doc[head:], caret(head + len(value))}
	if !view.insertGroup {
		view.record(after)
		return
	}
	view.steps[view.step-1].after = after
	view.state = after
	view.version++
}

func (view *editView) run(t *testing.T, keys ...string) error {
	t.Helper()
	for _, token := range keys {
		if draft, ok := strings.CutPrefix(token, ": "); ok {
			view.session.SetPromptText(draft)
			continue
		}
		key := Key{Kind: KeyText, Text: token}
		switch token {
		case "<Esc>":
			key.Kind = KeyEscape
		case "<C-R>":
			key.Kind = KeyRedo
		case "<CR>":
			key.Kind = KeyEnter
		}
		req, consumed := view.session.Feed(key)
		if !consumed {
			mode := view.session.Status().Mode
			if mode == Insert && key.Kind == KeyText {
				view.insertText(token)
				continue
			}
			t.Fatalf("key %q not consumed in mode %v", token, mode)
		}
		if err := view.runRequest(req); err != nil {
			return err
		}
	}
	return nil
}

func (view *editView) runRequest(req Request) error {
	switch req.Kind {
	case RequestNone:
		return nil
	case RequestMove, RequestSelect:
		target, err := ResolveTarget(view.Read(), req, view.session.Status().Cursor)
		if err != nil {
			return err
		}
		if err := view.Select(target.Selection); err != nil {
			return err
		}
		result := Result{Success: true, Cursor: &target.Cursor}
		if req.Kind == RequestSelect {
			result.Mode = &req.TargetMode
		}
		view.session.Finish(result)
		return nil
	default:
		next, err := view.session.ExecuteEdit(view, req, view.window.register)
		if err == nil {
			view.window.register = next
		}
		return err
	}
}

func (view *editView) mustRun(t *testing.T, keys ...string) {
	t.Helper()
	if err := view.run(t, keys...); err != nil {
		t.Fatalf("%v: %v", keys, err)
	}
}

func (view *editView) assertState(t *testing.T, doc string, head int, mode Mode, steps int, register Register) {
	t.Helper()
	want := editState{doc, caret(head)}
	if status := view.session.Status(); view.state != want || status.Mode != mode || view.step != steps || view.window.register != register {
		t.Fatalf("state = %+v, mode %v, history %d, register %+v; want %+v, mode %v, history %d, register %+v",
			view.state, status.Mode, view.step, view.window.register, want, mode, steps, register)
	}
}

func TestVimHistory(t *testing.T) {
	seed := Register{RegisterCharacterwise, "b"}
	view := newEditView(editState{"abcd", caret(0)}, &editWindow{})
	view.mustRun(t, "x", "x")
	view.assertState(t, "cd", 0, Normal, 2, seed)
	view.mustRun(t, "2", "u")
	view.assertState(t, "abcd", 0, Normal, 0, seed)
	view.mustRun(t, ":", ": redo", "<CR>")
	view.assertState(t, "bcd", 0, Normal, 1, seed)
	view.mustRun(t, "9", "<C-R>")
	view.assertState(t, "cd", 0, Normal, 2, seed)
	if got := len(view.history); got != 5 {
		t.Fatalf("history calls = %d, want 5", got)
	}

	// The native shortcut uses the same history as Ctrl+R and :redo.
	if _, ok := view.History(false); !ok {
		t.Fatal("native undo was unavailable")
	}
	view.keepHistorySelection = true
	view.mustRun(t, "v", "$", "<C-R>")
	view.assertState(t, "cd", 1, Normal, 2, seed)
	view.mustRun(t, "V")
	old := view.state
	if err := view.run(t, "<C-R>"); !hasCommandError(err, NoRedo) {
		t.Fatalf("empty redo = %v", err)
	}
	if view.state != old || view.session.Status().Mode != VisualLine || view.session.Status().Message.Code != NoRedo {
		t.Fatalf("empty redo changed the selection or mode: %+v", view.session.Status())
	}
}
