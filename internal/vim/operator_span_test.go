package vim

import "testing"

func TestVimOperatorSpan(t *testing.T) {
	for _, tc := range []struct {
		head int
		keys []string
		span Span
		kind TargetKind
	}{
		{0, []string{"d", "2", "w"}, Span{0, 6}, Characterwise},
		{0, []string{"d", "e"}, Span{0, 3}, Characterwise},
		{0, []string{"c", "w"}, Span{0, 3}, Characterwise},
		{2, []string{"c", "w"}, Span{2, 3}, Characterwise},
		{0, []string{"c", "2", "w"}, Span{0, 4}, Characterwise},
		{2, []string{"c", "e"}, Span{2, 4}, Characterwise},
		{4, []string{"c", "w"}, Span{4, 6}, Characterwise},
		{6, []string{"d", "w"}, Span{6, 9}, Characterwise},
		{3, []string{"d", "2", "w"}, Span{3, 9}, Characterwise},
		{0, []string{"d", "$"}, Span{0, 9}, Characterwise},
		{0, []string{"d", "2", "$"}, Span{0, 13}, Linewise},
		{0, []string{"d", "j"}, Span{0, 13}, Linewise},
		{12, []string{"d", "k"}, Span{0, 13}, Linewise},
		{12, []string{"y", "g", "g"}, Span{0, 13}, Linewise},
		{0, []string{"d", "d"}, Span{0, 10}, Linewise},
		{8, []string{"d", "b"}, Span{6, 8}, Characterwise},
		{7, []string{"d", "h"}, Span{6, 7}, Characterwise},
		{7, []string{"d", "0"}, Span{0, 7}, Characterwise},
		{7, []string{"d", "^"}, Span{0, 7}, Characterwise},
		{7, []string{"d", "l"}, Span{7, 8}, Characterwise},
		{8, []string{"d", "l"}, Span{8, 9}, Characterwise},
	} {
		got := newTargetView("one,  two\n \tz", tc.head).run(t, tc.keys...)
		if got.Span != tc.span || got.Kind != tc.kind || got.Selection.Anchor != got.Selection.Head {
			t.Errorf("%v at %d: got %+v, want span %+v and kind %v", tc.keys, tc.head, got, tc.span, tc.kind)
		}
	}
	view := newTargetView("one  \n  two", 0)
	if got := view.run(t, "d", "w"); got.Span != (Span{0, 5}) {
		t.Errorf("dw on last word: %+v, want up to LF", got)
	}
	if got := view.run(t, "c", "w"); got.Span != (Span{0, 3}) {
		t.Errorf("cw on last word: %+v, want up to end of word", got)
	}
	if got := newTargetView("one  \n\n", 0).run(t, "c", "2", "w"); got.Span != (Span{0, 7}) {
		t.Errorf("counted cw with no later word: %+v, want up to end of document", got)
	}

	t.Run("operator motion blocked at the buffer edge", func(t *testing.T) {
		for _, tc := range []struct {
			head int
			keys []string
		}{
			{2, []string{"d", "j"}}, {0, []string{"d", "k"}}, {2, []string{"d", "2", "$"}},
			{2, []string{"2", "d", "d"}}, {2, []string{"y", "j"}}, {0, []string{"c", "k"}},
		} {
			view := newTargetView("a\nb", tc.head)
			req := view.feed(t, tc.keys...)
			if got, err := ResolveTarget(view.frame, req, CursorState{}); got != (Target{}) || !hasCommandError(err, NoMatch) {
				t.Errorf("%v at %d: %+v, %v, want a rejected operator", tc.keys, tc.head, got, err)
			}
		}
		for _, tc := range []struct {
			head int
			keys []string
			span Span
		}{
			{2, []string{"d", "d"}, Span{2, 3}}, {2, []string{"d", "G"}, Span{2, 3}},
			{0, []string{"3", "d", "d"}, Span{0, 3}}, {0, []string{"d", "3", "$"}, Span{0, 3}},
			{0, []string{"d", "3", "j"}, Span{0, 3}}, {2, []string{"d", "3", "k"}, Span{0, 3}},
		} {
			if got := newTargetView("a\nb", tc.head).run(t, tc.keys...); got.Span != tc.span || got.Kind != Linewise {
				t.Errorf("%v at %d: %+v, want linewise %+v", tc.keys, tc.head, got, tc.span)
			}
		}
	})
	t.Run("operator w at the line break", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			head int
			op   string
			span Span
			kind TargetKind
		}{
			{"one  \n  two", 3, "d", Span{3, 5}, Characterwise},
			{"one  \n  two", 3, "c", Span{3, 5}, Characterwise},
			{"one  \n  two", 0, "y", Span{0, 5}, Characterwise},
			{"abc\n\n  xyz", 4, "d", Span{4, 5}, Linewise},
			{"abc\n\n  xyz", 4, "c", Span{4, 5}, Linewise},
			{"abc\n\n  xyz", 4, "y", Span{4, 5}, Linewise},
		} {
			if got := newTargetView(tc.text, tc.head).run(t, tc.op, "w"); got.Span != tc.span || got.Kind != tc.kind {
				t.Errorf("%sw at %d in %q: %+v, want span %+v with kind %v", tc.op, tc.head, tc.text, got, tc.span, tc.kind)
			}
		}
	})
	t.Run("counted w stops before the empty line separator", func(t *testing.T) {
		for _, op := range []string{"d", "y"} {
			got := newTargetView("abc\n\nxyz", 1).run(t, op, "2", "w")
			if got.Span != (Span{1, 4}) || got.Kind != Characterwise {
				t.Errorf("%s2w from b: %+v, want characterwise [1,4)", op, got)
			}
		}
		got := newTargetView("abc\n\nxyz", 0).run(t, "d", "2", "w")
		if got.Span != (Span{0, 5}) || got.Kind != Linewise {
			t.Errorf("d2w from a: %+v, want linewise [0,5)", got)
		}
	})
	t.Run("cross-line exclusive and delete spans", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			head int
			keys []string
			span Span
			kind TargetKind
		}{
			{"foo bar\nbaz", 8, []string{"d", "b"}, Span{4, 7}, Characterwise},
			{"  bar\nbaz", 6, []string{"y", "b"}, Span{0, 6}, Linewise},
			{"ab\ncd\nef", 0, []string{"d", "2", "$"}, Span{0, 6}, Linewise},
			{"ab\ncd\nef", 0, []string{"y", "2", "$"}, Span{0, 5}, Characterwise},
			{"(\n)\nnext", 0, []string{"d", "%"}, Span{0, 4}, Linewise},
			{"(\n)\nnext", 2, []string{"d", "%"}, Span{0, 4}, Linewise},
			{"(\n)\nnext", 0, []string{"y", "%"}, Span{0, 3}, Characterwise},
			{"  (  \n  )  \nnext", 2, []string{"d", "%"}, Span{0, 12}, Linewise},
		} {
			if got := newTargetView(tc.text, tc.head).run(t, tc.keys...); got.Span != tc.span || got.Kind != tc.kind {
				t.Errorf("%v at %d in %q: %+v, want span %+v with kind %v", tc.keys, tc.head, tc.text, got, tc.span, tc.kind)
			}
		}
	})
	t.Run("word end reaches the last blank at EOF", func(t *testing.T) {
		if got := newTargetView("one   ", 2).run(t, "e"); got.Cursor.Head != 5 {
			t.Errorf("e: %+v, want head 5", got)
		}
		if got := newTargetView("one   ", 2).run(t, "d", "e"); got.Span != (Span{2, 6}) {
			t.Errorf("de: %+v, want [2,6)", got)
		}
		if got := newTargetView("one   ", 0).run(t, "c", "2", "w"); got.Span != (Span{0, 6}) {
			t.Errorf("c2w: %+v, want [0,6)", got)
		}
	})
}
