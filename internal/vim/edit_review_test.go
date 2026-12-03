package vim

import (
	"errors"
	"slices"
	"testing"
)

func TestVimTerminatedLastLine(t *testing.T) {
	seed := Register{RegisterLinewise, "keep"}
	view := newEditView(editState{"a\nb\n", caret(2)}, &editWindow{register: seed})
	if err := view.run(t, "2", "d", "d"); !hasCommandError(err, NoMatch) {
		t.Fatalf("2dd on the last real line returned %v", err)
	}
	view.assertState(t, "a\nb\n", 2, Normal, 0, seed)
	view.mustRun(t, "J")
	view.assertState(t, "a\nb\n", 2, Normal, 0, seed)
	if view.applies != 0 || view.version != 1 {
		t.Fatal("an edit used the zero-byte line after the terminal LF")
	}

	view.mustRun(t, "k", "3", "J")
	view.assertState(t, "a b\n", 1, Normal, 1, seed)
}

func TestVimEditBufferIdentity(t *testing.T) {
	seed := Register{RegisterCharacterwise, "keep"}
	t.Run("buffer switches between reads", func(t *testing.T) {
		view := newEditView(editState{"abc", caret(0)}, &editWindow{register: seed})
		other := newEditView(editState{"xyz", caret(0)}, view.window)
		view.version, other.version = 0, 0
		reads := 0
		view.onRead = func() {
			reads++
			if reads == 2 {
				view.state, view.bufferID = other.state, other.bufferID
			}
		}
		if err := view.run(t, "x"); !hasCommandError(err, StaleSnapshot) {
			t.Fatalf("same-version buffer swap returned %v", err)
		}
		view.assertState(t, "xyz", 0, Normal, 0, seed)
		if view.applies != 0 || view.selects != 0 || view.version != 0 {
			t.Fatal("stale plan touched the replacement buffer")
		}
	})
	t.Run("adapter verifies the buffer at apply", func(t *testing.T) {
		first := newEditView(editState{"abc", caret(0)}, &editWindow{register: seed})
		other := newEditView(editState{"xyz", caret(0)}, first.window)
		first.version, other.version = 0, 0
		req := Request{Kind: RequestEdit, Edit: EditDeleteChar}
		plan, err := planEditorRequest(first.Read(), req, CursorState{}, seed)
		if err != nil || plan.Change == nil {
			t.Fatalf("x plan = %+v, %v", plan, err)
		}
		if plan.Change.BufferID != first.bufferID {
			t.Fatalf("change has buffer %v, want %v", plan.Change.BufferID, first.bufferID)
		}
		if err := other.Apply(*plan.Change); !hasCommandError(err, StaleSnapshot) {
			t.Fatalf("apply to a different buffer returned %v", err)
		}
		first.assertState(t, "abc", 0, Normal, 0, seed)
		other.assertState(t, "xyz", 0, Normal, 0, seed)
	})
}

func TestVimHistoryCommitsCaret(t *testing.T) {
	reg := Register{RegisterCharacterwise, "a"}
	view := newEditView(editState{"abcd", caret(0)}, &editWindow{})
	view.mustRun(t, "x", "u", "v", "$")
	view.keepHistorySelection = true
	view.selectErr = errors.New("standalone selection rejected")
	selects := view.selects
	view.mustRun(t, "<C-R>")
	view.assertState(t, "bcd", 2, Normal, 1, reg)
	if view.selects != selects || !slices.Equal(view.history, []bool{false, true}) ||
		view.session.Status().Cursor.Head != 2 {
		t.Fatalf("redo tried a second selection or lost the resulting caret: %+v", view.session.Status())
	}
}

func TestVimEmptyDeletes(t *testing.T) {
	t.Run("second dd keeps previous yank", func(t *testing.T) {
		view := newEditView(editState{"keep", caret(0)}, &editWindow{})
		reg := Register{RegisterLinewise, "keep"}
		view.mustRun(t, "d", "d", "d", "d")
		view.assertState(t, "", 0, Normal, 1, reg)
		view.mustRun(t, "p")
		view.assertState(t, "\nkeep", 1, Normal, 2, reg)
		if view.applies != 2 {
			t.Fatalf("applied %d changes, want two", view.applies)
		}
	})
	t.Run("character visual delete exits Visual", func(t *testing.T) {
		reg := Register{RegisterCharacterwise, "keep"}
		view := newEditView(editState{"", caret(0)}, &editWindow{register: reg})
		view.mustRun(t, "v", "d")
		view.assertState(t, "", 0, Normal, 0, reg)
		view.mustRun(t, "i", "Z", "<Esc>")
		view.assertState(t, "Z", 0, Normal, 1, reg)
	})
}

func TestVimOpenLineUsesHead(t *testing.T) {
	const doc = "a\nb\nc"
	for _, tc := range []struct {
		key, after string
		selection  Selection
		head       int
	}{
		{"o", "a\n\nb\nc", Selection{Anchor: len(doc), Head: 0}, 2},
		{"O", "a\nb\n\nc", Selection{Anchor: 0, Head: len(doc)}, 4},
	} {
		t.Run(tc.key, func(t *testing.T) {
			view := newEditView(editState{doc, tc.selection}, &editWindow{})
			view.openErr = errors.New("host refused to open line")
			if err := view.run(t, tc.key); !errors.Is(err, view.openErr) {
				t.Fatalf("rejected open line returned %v", err)
			}
			if view.state != (editState{doc, tc.selection}) || view.session.Status().Mode != Normal ||
				view.step != 0 || view.selects != 0 {
				t.Fatal("rejected open line altered the selected range")
			}
			view.openErr = nil
			view.mustRun(t, tc.key)
			view.assertState(t, tc.after, tc.head, Insert, 1, Register{})
			if view.applies != 0 || view.selects != 0 || len(view.opens) != 2 {
				t.Fatal("open line required an extra edit or selection")
			}
		})
	}
}

func TestVimChangeInsertGroup(t *testing.T) {
	reg := Register{RegisterCharacterwise, "one"}
	view := newEditView(editState{"one two", caret(0)}, &editWindow{})
	view.mustRun(t, "c", "i", "w", "X", "<Esc>")
	view.assertState(t, "X two", 0, Normal, 1, reg)
	if view.insertGroup {
		t.Fatal("Insert exit left the change group open")
	}
	view.mustRun(t, "u")
	view.assertState(t, "one two", 0, Normal, 0, reg)
	view.mustRun(t, "<C-R>")
	view.assertState(t, "X two", 1, Normal, 1, reg)
	view.mustRun(t, "i", "Y", "<Esc>", "u")
	view.assertState(t, "X two", 1, Normal, 1, reg)
}

func TestVimYankUpPreservesColumn(t *testing.T) {
	const doc = "abcdef\nabcdef"
	view := newEditView(editState{doc, caret(len("abcdef\nabcd"))}, &editWindow{})
	view.mustRun(t, "y", "k")
	view.assertState(t, doc, 4, Normal, 0, Register{RegisterLinewise, doc})
	if view.version != 1 || view.applies != 0 {
		t.Fatal("yk modified the text or history")
	}
}
