package vim

import "testing"

type targetView struct {
	frame Frame
	state Session
}

func newTargetView(text string, head int) *targetView {
	return &targetView{frame: Frame{
		Text: memoryText(text), Primary: Selection{head, head}, SelectionCount: 1,
	}}
}

func (view *targetView) feed(t *testing.T, keys ...string) Request {
	t.Helper()
	var req Request
	for _, token := range keys {
		key := Key{Kind: KeyText, Text: token}
		switch token {
		case "<Esc>":
			key = Key{Kind: KeyEscape}
		case "<C-D>":
			key = Key{Kind: KeyHalfDown}
		case "<C-U>":
			key = Key{Kind: KeyHalfUp}
		}
		var consumed bool
		req, consumed = view.state.Feed(key)
		if !consumed {
			t.Fatalf("key %q was not consumed", token)
		}
	}
	return req
}

func (view *targetView) run(t *testing.T, keys ...string) Target {
	t.Helper()
	req := view.feed(t, keys...)
	target, err := ResolveTarget(view.frame, req, view.state.Status().Cursor)
	if err != nil {
		t.Fatalf("%v: %v", keys, err)
	}
	switch req.Kind {
	case RequestMode, RequestSelect:
		view.state.Finish(Result{Success: true, Mode: &req.TargetMode, Cursor: &target.Cursor})
		view.frame.Primary = target.Selection
	case RequestMove:
		view.state.Finish(Result{Success: true, Cursor: &target.Cursor})
		view.frame.Primary = target.Selection
	}
	return target
}

func TestVimGraphemeBoundary(t *testing.T) {
	view := newTargetView("a界e\u0301👩‍💻", 0)
	for _, step := range []struct {
		key string
		pos int
	}{
		{"l", 1}, {"l", 4}, {"l", 7}, {"l", 7},
		{"h", 4}, {"h", 1}, {"h", 0}, {"h", 0},
	} {
		if got := view.run(t, step.key); got.Selection != (Selection{step.pos, step.pos}) {
			t.Fatalf("%s: got %+v, want caret at %d", step.key, got, step.pos)
		}
	}
	for _, tc := range []struct {
		text string
		head int
		keys []string
		span Span
	}{
		{"a界e\u0301👩‍💻", 4, []string{"x"}, Span{4, 7}},
		{"a界e\u0301👩‍💻", 18, []string{"x"}, Span{7, 18}},
		{"a界e\u0301👩‍💻", 5, []string{"2", "x"}, Span{4, 18}},
		{"a\n\n界", 2, []string{"x"}, Span{2, 2}},
		{"a\n", 2, []string{"x"}, Span{2, 2}},
		{"", 0, []string{"x"}, Span{}},
	} {
		if got := newTargetView(tc.text, tc.head).run(t, tc.keys...); got.Span != tc.span {
			t.Errorf("%q at %d: got %+v, want %+v", tc.text, tc.head, got.Span, tc.span)
		}
	}
}

func TestVimMotion(t *testing.T) {
	t.Run("logical lines and preferred column", func(t *testing.T) {
		view := newTargetView("\tab界c\nx\n\t012345\n", 3)
		for _, step := range []struct {
			key  string
			head int
		}{{"j", 8}, {"j", 13}, {"k", 8}, {"k", 3}, {"j", 8}} {
			got := view.run(t, step.key)
			if got.Cursor.Head != step.head || !got.Cursor.HasPreferredColumn || got.Cursor.PreferredColumn != 3 {
				t.Fatalf("%s: %+v, want head %d and column 3", step.key, got.Cursor, step.head)
			}
		}
		view.run(t, "0")
		if got := view.run(t, "j"); got.Cursor.Head != 10 || got.Cursor.PreferredColumn != 0 {
			t.Fatalf("move after changing column: %+v", got.Cursor)
		}
		if got := view.run(t, "9", "j"); got.Cursor.Head != 18 {
			t.Fatalf("clamp on final empty line: %+v", got.Cursor)
		}
	})
	t.Run("line endpoints", func(t *testing.T) {
		for _, tc := range []struct {
			head int
			keys []string
			want int
		}{
			{13, []string{"g", "g"}, 2}, {2, []string{"G"}, 11},
			{2, []string{"2", "G"}, 8}, {2, []string{"9", "9", "g", "g"}, 11},
			{13, []string{"0"}, 10}, {13, []string{"^"}, 11}, {11, []string{"$"}, 14},
			{3, []string{"2", "$"}, 8}, {8, []string{"9", "k"}, 2},
		} {
			view := newTargetView("\t one\n  z\n\tlast", tc.head)
			if got := view.run(t, tc.keys...); got.Selection != (Selection{tc.want, tc.want}) {
				t.Errorf("%v: got %+v, want caret at %d", tc.keys, got, tc.want)
			}
		}
		view := newTargetView("xx\nabcd", 3)
		req := view.feed(t, "2", "$")
		if got, err := ResolveTarget(view.frame, req, CursorState{}); got != (Target{}) || !hasCommandError(err, NoMatch) {
			t.Fatalf("2$ from the last line: %+v, %v", got, err)
		}
		if got := newTargetView("xx\nabcd", 0).run(t, "3", "$"); got.Cursor.Head != 6 {
			t.Fatalf("3$ with some progress: %+v, want last character", got)
		}
	})
	t.Run("dollar preserves line end across vertical moves", func(t *testing.T) {
		view := newTargetView("ab\n12345", 0)
		view.run(t, "$")
		if got := view.run(t, "j"); got.Cursor.Head != 7 {
			t.Fatalf("$j: %+v, want last character of the longer line", got.Cursor)
		}
		if got := view.run(t, "k"); got.Cursor.Head != 1 {
			t.Fatalf("$jk: %+v, want last character of the shorter line", got.Cursor)
		}
		view = newTargetView("ab\n12345", 3)
		view.run(t, "$")
		if got := view.run(t, "k"); got.Cursor.Head != 1 {
			t.Fatalf("$k: %+v, want last character of the shorter line", got.Cursor)
		}
		view.run(t, "0")
		if got := view.run(t, "j"); got.Cursor.Head != 3 {
			t.Fatalf("$k0j: %+v, want first character of the longer line", got.Cursor)
		}
	})
	t.Run("insert endpoints", func(t *testing.T) {
		for _, tc := range []struct {
			key  string
			head int
			exit int
		}{{"i", 5, 2}, {"a", 8, 5}, {"I", 2, 1}, {"A", 8, 5}} {
			view := newTargetView(" \t界e\u0301", 5)
			if got := view.run(t, tc.key); got.Cursor.Head != tc.head || view.state.Status().Mode != Insert {
				t.Fatalf("%q: %+v, want Insert at %d", tc.key, got, tc.head)
			}
			if got := view.run(t, "<Esc>"); got.Cursor.Head != tc.exit || view.state.Status().Mode != Normal {
				t.Fatalf("Esc after %s: %+v, want Normal at %d", tc.key, got, tc.exit)
			}
		}
		for _, tc := range []struct {
			text       string
			caret, pos int
		}{{"a\n界", 2, 2}, {"a\n", 2, 2}, {"ae\u0301", 2, 1}, {"", 0, 0}} {
			view := newTargetView(tc.text, tc.caret)
			view.state.Finish(Result{Success: true, Mode: new(Insert)})
			if got := view.run(t, "<Esc>"); got.Cursor.Head != tc.pos {
				t.Errorf("Esc at %d in %q: %+v, want %d", tc.caret, tc.text, got, tc.pos)
			}
		}
	})
}
