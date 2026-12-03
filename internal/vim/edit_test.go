package vim

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestVimOperators(t *testing.T) {
	for _, tc := range []struct {
		keys                string
		before, after, copy string
		start, end, steps   int
		mode                Mode
	}{
		{"2 d 3 w", "a b c d e f g h", "g h", "a b c d e f ", 0, 0, 1, Normal},
		{"d i w", "one  two", "  two", "one", 1, 0, 1, Normal},
		{"d a w", "one  two", "two", "one  ", 1, 0, 1, Normal},
		{"d b", "abc def", "abc ef", "d", 5, 4, 1, Normal},
		{"c w", "aa bb", " bb", "aa", 0, 0, 1, Insert},
		{"c i w", "aa bb", " bb", "aa", 1, 0, 1, Insert},
		{"c a w", "aa bb", "bb", "aa ", 1, 0, 1, Insert},
		{"y w", "abc def", "abc def", "c ", 2, 2, 0, Normal},
		{"y b", "abc def", "abc def", "d", 5, 4, 0, Normal},
		{"y i w", "one  two", "one  two", "one", 1, 0, 0, Normal},
		{"y a w", "one  two", "one  two", "one  ", 1, 0, 0, Normal},
		{"v h d", "a界e\u0301!", "a!", "界e\u0301", 4, 1, 1, Normal},
		{"v l c", "abcd", "ad", "bc", 1, 1, 1, Insert},
		{"v h y", "abcd", "abcd", "bc", 2, 1, 0, Normal},
		{"x", "a界z", "az", "界", 1, 1, 1, Normal},
		{"3 x", "ae\u0301界\ncd", "a\ncd", "e\u0301界", 1, 0, 1, Normal},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{})
			view.mustRun(t, strings.Fields(tc.keys)...)
			view.assertState(t, tc.after, tc.end, tc.mode, tc.steps, Register{RegisterCharacterwise, tc.copy})
			if view.applies != tc.steps || view.version != uint64(1+tc.steps) {
				t.Fatalf("applies = %d, version = %d, want %d applies", view.applies, view.version, tc.steps)
			}
		})
	}
}

func TestVimLineRegister(t *testing.T) {
	for _, tc := range []struct {
		name, keys, before, after, copy string
		start, end, steps               int
		mode                            Mode
	}{
		{"dd middle", "d d", "abc\n   def\nghi", "   def\nghi", "abc", 1, 3, 1, Normal},
		{"dd EOF without LF", "d d", "  abc\ndef", "  abc", "def", 8, 2, 1, Normal},
		{"dd EOF with LF", "d d", "  abc\ndef\n", "  abc\n", "def", 8, 2, 1, Normal},
		{"dd only line", "d d", "abc", "", "abc", 1, 0, 1, Normal},
		{"dd only line with LF", "d d", "abc\n", "", "abc", 1, 0, 1, Normal},
		{"dd empty in the middle", "d d", "abc\n\ndef", "abc\ndef", "", 4, 4, 1, Normal},
		{"dd final empty line", "d d", "abc\n", "abc", "", 4, 0, 1, Normal},
		{"yy normal caret", "y y", "abc", "abc", "abc", 1, 1, 0, Normal},
		{"yy LF terminated", "y y", "abc\n", "abc\n", "abc", 1, 1, 0, Normal},
		{"yy empty document", "y y", "", "", "", 0, 0, 0, Normal},
		{"yy empty line", "y y", "abc\n\ndef", "abc\n\ndef", "", 4, 4, 0, Normal},
		{"Vj yank", "V j y", "abc\n  def\nghi", "abc\n  def\nghi", "abc\n  def", 1, 0, 0, Normal},
		{"Vk yank", "V k y", "  abc\n  def", "  abc\n  def", "  abc\n  def", 8, 2, 0, Normal},
		{"V includes terminal empty", "V j y", "abc\n", "abc\n", "abc\n", 1, 0, 0, Normal},
		{"cc keeps separator", "c c", "\tabc\ndef", "\ndef", "\tabc", 2, 0, 1, Insert},
		{"cc EOF without LF", "c c", "abc\ndef", "abc\n", "def", 5, 4, 1, Insert},
		{"cc EOF with LF", "c c", "abc\ndef\n", "abc\n\n", "def", 5, 4, 1, Insert},
		{"cc only line", "c c", "abc", "", "abc", 1, 0, 1, Insert},
		{"cc empty", "c c", "abc\n\ndef", "abc\n\ndef", "", 4, 4, 0, Insert},
		{"2cc one blank", "2 c c", "a\nb\nc", "\nc", "a\nb", 0, 0, 1, Insert},
		{"visual line change", "V j c", "abc\ndef\nghi", "\nghi", "abc\ndef", 1, 0, 1, Insert},
		{"visual line delete", "V j d", "abc\ndef\nghi", "ghi", "abc\ndef", 1, 0, 1, Normal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{})
			view.mustRun(t, strings.Fields(tc.keys)...)
			view.assertState(t, tc.after, tc.end, tc.mode, tc.steps, Register{RegisterLinewise, tc.copy})
			if view.applies != tc.steps || view.version != uint64(1+tc.steps) {
				t.Fatalf("applies = %d, version = %d, want %d applies", view.applies, view.version, tc.steps)
			}
		})
	}
}

func TestVimPut(t *testing.T) {
	for _, tc := range []struct {
		name, keys, before, after string
		reg                       Register
		start, end                int
	}{
		{"p after cluster", "p", "a界z", "a界e\u0301Zz", Register{RegisterCharacterwise, "e\u0301Z"}, 1, 7},
		{"P before cluster", "P", "a界z", "a界界z", Register{RegisterCharacterwise, "界"}, 1, 1},
		{"2p counts", "2 p", "ab", "a界Z界Zb", Register{RegisterCharacterwise, "界Z"}, 0, 8},
		{"2P counts", "2 P", "ab", "a界Z界Zb", Register{RegisterCharacterwise, "界Z"}, 1, 8},
		{"p empty", "p", "", "界Z", Register{RegisterCharacterwise, "界Z"}, 0, 3},
		{"p with LF", "p", "abc\ndef", "abA\nBc\ndef", Register{RegisterCharacterwise, "A\nB"}, 1, 2},
		{"2P with LF", "2 P", "abc", "aA\nBA\nBbc", Register{RegisterCharacterwise, "A\nB"}, 1, 1},
		{"p starts with LF", "p", "abc", "abc\nB", Register{RegisterCharacterwise, "\nB"}, 2, 2},
		{"p below unterminated", "2 p", "a\nB", "a\nB\n  界\nq\n  界\nq", Register{RegisterLinewise, "  界\nq"}, 2, 6},
		{"p below terminated", "p", "a\nB\n", "a\nB\nX\n", Register{RegisterLinewise, "X"}, 2, 4},
		{"p at terminal empty", "p", "a\n", "a\n\nX", Register{RegisterLinewise, "X"}, 2, 3},
		{"P above first", "P", "abc", "   q\nabc", Register{RegisterLinewise, "   q"}, 2, 3},
		{"P above middle", "P", "a\nB\nc", "a\nq\nB\nc", Register{RegisterLinewise, "q"}, 2, 2},
		{"P empty line", "P", "\ndef", "\n\ndef", Register{RegisterLinewise, ""}, 0, 0},
		{"p empty line", "p", "\ndef", "\n\ndef", Register{RegisterLinewise, ""}, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{register: tc.reg})
			view.mustRun(t, strings.Fields(tc.keys)...)
			view.assertState(t, tc.after, tc.end, Normal, 1, tc.reg)
			view.mustRun(t, "u")
			view.assertState(t, tc.before, tc.start, Normal, 0, tc.reg)
			if view.applies != 1 || !slices.Equal(view.history, []bool{false}) {
				t.Fatalf("applies %d, history %+v", view.applies, view.history)
			}
		})
	}
	t.Run("yy p at EOF", func(t *testing.T) {
		for _, tc := range []struct {
			before, want, copy string
			head, end          int
		}{
			{"a\nB", "a\nB\nB", "B", 2, 4},
			{"a\nB\n", "a\nB\nB\n", "B", 2, 4},
			{"", "\n", "", 0, 1},
		} {
			view := newEditView(editState{tc.before, caret(tc.head)}, &editWindow{})
			view.mustRun(t, "y", "y", "p")
			view.assertState(t, tc.want, tc.end, Normal, 1, Register{RegisterLinewise, tc.copy})
		}
	})
	t.Run("expanded size rejected", func(t *testing.T) {
		for _, kind := range []RegisterKind{RegisterCharacterwise, RegisterLinewise} {
			reg := Register{kind, strings.Repeat("x", maxEditBytes/maxCount+1)}
			view := newEditView(editState{"abc", caret(1)}, &editWindow{register: reg})
			if err := view.run(t, "9", "9", "9", "9", "p"); !hasCommandError(err, EditTooLarge) {
				t.Fatalf("large put returned %v", err)
			}
			view.assertState(t, "abc", 1, Normal, 0, reg)
			if view.applies != 0 || view.selects != 0 {
				t.Fatal("oversized put touched the host")
			}
		}
	})
}

func TestVimEditFailure(t *testing.T) {
	seed := Register{RegisterCharacterwise, "sentinel"}
	t.Run("missing register", func(t *testing.T) {
		view := newEditView(editState{"a", caret(0)}, &editWindow{})
		if err := view.run(t, "p"); !hasCommandError(err, NoRegister) {
			t.Fatalf("no register: %v", err)
		}
		view.assertState(t, "a", 0, Normal, 0, Register{})
	})
	t.Run("malformed and split ranges", func(t *testing.T) {
		view := newEditView(editState{"a界b", caret(0)}, &editWindow{register: seed})
		for _, span := range []Span{{-1, 2}, {2, 1}, {0, 6}, {0, 2}} {
			op := EditRequest{Request: Request{Kind: RequestEdit, Operator: OperatorDelete}, Target: Target{Span: span}}
			if plan, err := PlanEdit(view.Read(), op, seed); !hasCommandError(err, InvalidRange) || plan != (EditPlan{}) {
				t.Errorf("%+v: plan %+v, error %v", span, plan, err)
			}
		}
		view.assertState(t, "a界b", 0, Normal, 0, seed)
	})
	t.Run("snapshot or selection changes before commit", func(t *testing.T) {
		for _, advanceVersion := range []bool{true, false} {
			view := newEditView(editState{"abc", caret(0)}, &editWindow{register: seed})
			reads := 0
			wantHead := 0
			if !advanceVersion {
				wantHead = 1
			}
			view.onRead = func() {
				reads++
				if reads != 2 {
					return
				}
				if advanceVersion {
					view.version++
				} else {
					view.state.selection = caret(wantHead)
				}
			}
			if err := view.run(t, "c", "i", "w"); !hasCommandError(err, StaleSnapshot) || view.applies != 0 {
				t.Fatalf("stale plan ran: error %v, applies %d", err, view.applies)
			}
			view.assertState(t, "abc", wantHead, Normal, 0, seed)
		}
	})
	t.Run("host rejects apply or selection", func(t *testing.T) {
		rejected := errors.New("host rejected edit")
		view := newEditView(editState{"abc", caret(0)}, &editWindow{register: seed})
		view.applyErr = rejected
		if err := view.run(t, "c", "i", "w"); !errors.Is(err, rejected) || view.applies != 1 {
			t.Fatalf("rejected apply: error %v, applies %d", err, view.applies)
		}
		view.assertState(t, "abc", 0, Normal, 0, seed)
		view.mustRun(t, "V")
		old := view.state
		view.selectErr = rejected
		if err := view.run(t, "y"); !errors.Is(err, rejected) {
			t.Fatalf("rejected select: %v", err)
		}
		if view.state != old || view.session.Status().Mode != VisualLine || view.window.register != seed {
			t.Fatal("rejected yank changed the selection, mode or register")
		}
	})
	t.Run("adapter rechecks version and permission", func(t *testing.T) {
		view := newEditView(editState{"abc", caret(0)}, &editWindow{register: seed})
		frame := view.Read()
		req := Request{Kind: RequestEdit, Edit: EditDeleteChar, Count: 1}
		target, err := ResolveTarget(frame, req, CursorState{})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := PlanEdit(frame, EditRequest{Request: req, Target: target}, seed)
		if err != nil || plan.Change == nil || plan.Change.Text != "" || plan.Change.Version != frame.Text.Version() {
			t.Fatalf("delete plan = %+v, %v", plan, err)
		}
		view.version++
		if err := view.Apply(*plan.Change); !hasCommandError(err, StaleSnapshot) {
			t.Fatalf("stale apply: %v", err)
		}
		view.readOnly = true
		if err := view.Apply(*plan.Change); !hasCommandError(err, ReadOnly) {
			t.Fatalf("readonly apply: %v", err)
		}
		view.assertState(t, "abc", 0, Normal, 0, seed)
	})
}
