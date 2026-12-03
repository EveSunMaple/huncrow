package vim

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestVimOpenLine(t *testing.T) {
	seed := Register{RegisterCharacterwise, "keep"}
	for _, tc := range []struct {
		key, before, after string
		start, end         int
	}{
		{"o", "\tfoo\nbar", "\tfoo\n\t\nbar", 2, 6},
		{"O", "\tfoo\nbar", "\t\n\tfoo\nbar", 2, 1},
		{"O", "abc\nx", "\nabc\nx", 1, 0},
		{"o", "abc\n\tx", "abc\n\tx\n\t", 5, 8},
		{"O", "abc\n\tx", "abc\n\t\n\tx", 5, 5},
		{"o", "", "\n", 0, 1},
		{"O", "", "\n", 0, 0},
	} {
		t.Run(tc.key+"/"+tc.before, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{register: seed})
			view.mustRun(t, tc.key)
			view.assertState(t, tc.after, tc.end, Insert, 1, seed)
			if view.applies != 0 || !slices.Equal(view.opens, []bool{tc.key == "O"}) {
				t.Fatalf("opens = %+v, applies = %d", view.opens, view.applies)
			}
			view.mustRun(t, "<Esc>", "u")
			view.assertState(t, tc.before, tc.start, Normal, 0, seed)
		})
	}
	view := newEditView(editState{"abc", caret(1)}, &editWindow{register: seed})
	view.openErr = errors.New("open line rejected")
	if err := view.run(t, "o"); !errors.Is(err, view.openErr) {
		t.Fatalf("open returned %v", err)
	}
	view.assertState(t, "abc", 1, Normal, 0, seed)
}

func TestVimReplaceChar(t *testing.T) {
	seed := Register{RegisterLinewise, "keep"}
	for _, tc := range []struct {
		keys, before, after string
		start, end          int
	}{
		{"3 r 界", "abcz", "界界界z", 0, 6},
		{"2 r 界", "e\u0301ab", "界界b", 0, 3},
		{"2 r e\u0301", "abcz", "e\u0301e\u0301cz", 0, 3},
		{"v j r 界", "ab\ncd", "a界\n界界", 1, 1},
		{"V 3 j r 👩‍💻", "a\n\ncd\n", "👩‍💻\n\n👩‍💻👩‍💻\n", 0, 0},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{register: seed})
			view.mustRun(t, strings.Fields(tc.keys)...)
			view.assertState(t, tc.after, tc.end, Normal, 1, seed)
			if view.applies != 1 {
				t.Fatalf("expected one change, got %d", view.applies)
			}
			view.mustRun(t, "u")
			if view.state.text != tc.before || view.step != 0 || view.window.register != seed {
				t.Fatalf("undo did not restore %q: %+v", tc.before, view.state)
			}
		})
	}

	view := newEditView(editState{"ab\ncd", caret(1)}, &editWindow{register: seed})
	if err := view.run(t, "3", "r", "界"); !hasCommandError(err, NoMatch) {
		t.Fatalf("out-of-range replace = %v", err)
	}
	view.assertState(t, "ab\ncd", 1, Normal, 0, seed)
	view.mustRun(t, "r", "<CR>")
	if status := view.session.Status(); status.Message.Code != UnsupportedArgument || status.Awaiting != AwaitingNone {
		t.Fatalf("r Enter = %+v", status)
	}
	view.mustRun(t, "r", "<Esc>")
	view.assertState(t, "ab\ncd", 1, Normal, 0, seed)
	if view.applies != 0 {
		t.Fatal("failed or canceled replace applied text")
	}

	same := newEditView(editState{"aaa", caret(0)}, &editWindow{register: seed})
	same.mustRun(t, "3", "r", "a")
	same.assertState(t, "aaa", 2, Normal, 0, seed)
}

func TestVimJoinAndToggleCase(t *testing.T) {
	seed := Register{RegisterCharacterwise, "keep"}
	for _, tc := range []struct {
		keys, before, after string
		start, end, edits   int
	}{
		{"J", "ab\n \tcd\nef", "ab cd\nef", 0, 2, 1},
		{"3 J", "ab\n \tcd\nef", "ab cd ef", 0, 5, 1},
		{"9 J", "ab\n \tcd\nef", "ab cd ef", 0, 5, 1},
		{"J", "ab\t\ncd", "ab\tcd", 0, 3, 1},
		{"J", "ab  \ncd", "ab  cd", 1, 4, 1},
		{"J", "ab\n  )cd", "ab)cd", 0, 2, 1},
		{"J", "\n  ac", "ac", 0, 0, 1},
		{"J", "ac\n   ", "ac", 0, 1, 1},
		{"J", "a.\n x", "a. x", 0, 2, 1},
		{"V 2 j J", "ab\ncd\nef\nghi", "ab cd ef\nghi", 0, 5, 1},
		{"v J", "ab\ncd\nef", "ab cd\nef", 0, 2, 1},
		{"J", "ab\ncd", "ab\ncd", 4, 4, 0},
		{"3 ~", "aB界", "Ab界", 0, 2, 1},
		{"2 ~", "Ⱥſz", "ⱥSz", 0, 4, 1},
		{"9 ~", "aB界\nZ", "Ab界\nZ", 0, 2, 1},
		{"3 ~", "1234", "1234", 0, 3, 0},
		{"v j ~", "aB\ncD", "ab\nCd", 1, 1, 1},
		{"v k ~", "aB\ncD", "ab\nCd", 4, 1, 1},
		{"V k ~", "Ⱥſx\ncD", "ⱥSX\nCd", 7, 3, 1},
	} {
		t.Run(tc.keys+"/"+tc.before, func(t *testing.T) {
			view := newEditView(editState{tc.before, caret(tc.start)}, &editWindow{register: seed})
			view.mustRun(t, strings.Fields(tc.keys)...)
			view.assertState(t, tc.after, tc.end, Normal, tc.edits, seed)
			if view.applies != tc.edits {
				t.Fatalf("applies = %d, want %d", view.applies, tc.edits)
			}
			if tc.edits != 0 {
				view.mustRun(t, "u")
				if view.state.text != tc.before || view.step != 0 || view.window.register != seed {
					t.Fatalf("undo did not restore %q: %+v", tc.before, view.state)
				}
			}
		})
	}
}

func TestVimReadOnlyOperations(t *testing.T) {
	seed := Register{RegisterCharacterwise, "keep"}
	const clipboard = "system clipboard sentinel"
	for _, keys := range []string{
		"i", "a", "I", "A", "o", "O", "d d", "c i w", "x", "p", "P", "r 界", "J", "~", "u",
		"<C-R>", ": <redo> <CR>", "v d", "V c", "v r 界", "v J", "v ~", "V 2 <C-R>",
	} {
		t.Run(keys, func(t *testing.T) {
			window := &editWindow{register: seed, clipboard: clipboard}
			view := newEditView(editState{"(ab)\ncd", caret(1)}, window)
			view.readOnly = true
			tokens := strings.Fields(keys)
			if tokens[0] == "v" || tokens[0] == "V" {
				view.mustRun(t, tokens[0])
				tokens = tokens[1:]
			}
			if tokens[0] == ":" {
				tokens = []string{":", ": redo", "<CR>"}
			}
			old, mode, selects := view.state, view.session.Status().Mode, view.selects
			if err := view.run(t, tokens...); !hasCommandError(err, ReadOnly) || view.session.Status().Message.Code != ReadOnly {
				t.Fatalf("write returned %v, status %+v", err, view.session.Status())
			}
			if view.applies != 0 || len(view.opens) != 0 || len(view.history) != 0 || view.selects != selects ||
				view.version != 1 || view.state != old || view.session.Status().Mode != mode ||
				window.register != seed || window.clipboard != clipboard {
				t.Fatal("readonly command touched the host or window")
			}
		})
	}

	for _, tc := range []struct {
		keys, after string
		reg         Register
	}{
		{"y y", "z\n(ab)", Register{RegisterLinewise, "(ab)"}},
		{"v l y", "z(a", Register{RegisterCharacterwise, "(a"}},
		{"y %", "z(ab)", Register{RegisterCharacterwise, "(ab)"}},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			window := &editWindow{clipboard: clipboard}
			otherWindow := &editWindow{register: seed, clipboard: clipboard}
			reader := newEditView(editState{"(ab)\ncd", caret(0)}, window)
			reader.readOnly = true
			writer := newEditView(editState{"z", caret(0)}, window)
			other := newEditView(editState{"!", caret(0)}, otherWindow)

			writer.mustRun(t, "i")
			reader.mustRun(t, strings.Fields(tc.keys)...)
			if reader.version != 1 || reader.step != 0 || reader.session.Status().Mode != Normal ||
				writer.session.Status().Mode != Insert || other.session.Status().Mode != Normal {
				t.Fatal("readonly yank touched the document or another view mode")
			}
			writer.mustRun(t, "<Esc>", "p")
			if writer.state.text != tc.after || window.register != tc.reg {
				t.Fatalf("shared register %+v -> %q, want %+v -> %q", window.register, writer.state.text, tc.reg, tc.after)
			}
			writer.mustRun(t, "x")
			other.mustRun(t, "p")
			if other.state.text != "!keep" || otherWindow.register != seed ||
				window.clipboard != clipboard || otherWindow.clipboard != clipboard {
				t.Fatal("Vim changed another window's register or the system clipboard")
			}
		})
	}
}
