package vim

import "testing"

func TestVimWordObject(t *testing.T) {
	view := newTargetView("one,  two\n \tz", 0)
	for _, step := range []struct {
		key  string
		head int
	}{{"w", 3}, {"w", 6}, {"b", 3}, {"b", 0}, {"e", 2}, {"e", 3}, {"e", 8}, {"w", 12}, {"b", 6}} {
		if got := view.run(t, step.key); got.Cursor.Head != step.head {
			t.Fatalf("%s: got %+v, want head %d", step.key, got, step.head)
		}
	}
	for _, tc := range []struct {
		head int
		keys []string
		want Span
	}{
		{1, []string{"d", "i", "w"}, Span{0, 3}},
		{1, []string{"d", "a", "w"}, Span{0, 3}},
		{3, []string{"y", "i", "w"}, Span{3, 4}},
		{3, []string{"y", "a", "w"}, Span{3, 6}},
		{4, []string{"d", "i", "w"}, Span{4, 6}},
		{5, []string{"d", "a", "w"}, Span{4, 9}},
		{7, []string{"c", "a", "w"}, Span{4, 9}},
		{7, []string{"c", "i", "w"}, Span{6, 9}},
		{1, []string{"d", "2", "i", "w"}, Span{0, 4}},
		{1, []string{"d", "2", "a", "w"}, Span{0, 6}},
		{3, []string{"d", "2", "i", "w"}, Span{3, 6}},
		{7, []string{"y", "9", "i", "w"}, Span{6, 9}},
	} {
		got := newTargetView("one,  two\n \tz", tc.head).run(t, tc.keys...)
		if got.Span != tc.want || got.Kind != Characterwise {
			t.Errorf("%v at %d: got %+v, want characterwise span %+v", tc.keys, tc.head, got, tc.want)
		}
	}
	t.Run("inner counts blanks and around includes the following word", func(t *testing.T) {
		for _, tc := range []struct {
			head int
			keys []string
			span Span
		}{
			{0, []string{"d", "2", "i", "w"}, Span{0, 5}},
			{0, []string{"d", "3", "i", "w"}, Span{0, 8}},
			{0, []string{"d", "2", "a", "w"}, Span{0, 8}},
			{3, []string{"d", "a", "w"}, Span{3, 8}},
			{3, []string{"d", "2", "i", "w"}, Span{3, 8}},
		} {
			if got := newTargetView("one  two", tc.head).run(t, tc.keys...); got.Span != tc.span || got.Kind != Characterwise {
				t.Errorf("%v at %d: %+v, want %+v", tc.keys, tc.head, got, tc.span)
			}
		}
		if got := newTargetView("one  two  ", 3).run(t, "d", "a", "w"); got.Span != (Span{3, 8}) {
			t.Errorf("aw starting in whitespace: %+v, want the leading blanks and one word", got.Span)
		}
	})

	t.Run("Unicode classes", func(t *testing.T) {
		view := newTargetView("e\u0301界_٢…!\tΩ", 0)
		for _, step := range []struct {
			key  string
			head int
		}{{"e", 7}, {"w", 9}, {"e", 12}, {"w", 14}, {"b", 9}, {"b", 0}} {
			if got := view.run(t, step.key); got.Cursor.Head != step.head {
				t.Fatalf("%s: got %+v, want head %d", step.key, got, step.head)
			}
		}
		if got := view.run(t, "d", "i", "w"); got.Span != (Span{0, 9}) {
			t.Fatalf("Unicode word span: %+v", got.Span)
		}
	})
	t.Run("empty lines and horizontal whitespace", func(t *testing.T) {
		view := newTargetView("ab\n\n  cd", 0)
		for _, step := range []struct {
			key  string
			head int
		}{{"w", 3}, {"w", 6}, {"b", 3}, {"b", 0}, {"l", 1}, {"e", 7}, {"w", 7}} {
			if got := view.run(t, step.key); got.Cursor.Head != step.head {
				t.Fatalf("%s: got %+v, want head %d", step.key, got, step.head)
			}
		}
		if got := newTargetView("x\n\nlast", 2).run(t, "d", "i", "w"); got.Span != (Span{2, 2}) {
			t.Fatalf("empty line object: %+v", got.Span)
		}
		if got := newTargetView("a\u00a0\tb", 0).run(t, "d", "a", "w"); got.Span != (Span{0, 4}) {
			t.Fatalf("horizontal whitespace: %+v", got.Span)
		}
	})
}

func TestVimVisualRange(t *testing.T) {
	view := newTargetView("a界\nbc\nz", 1)
	for _, step := range []struct {
		key       string
		mode      Mode
		anchor    int
		head      int
		selection Selection
		kind      TargetKind
	}{
		{"v", Visual, 1, 1, Selection{1, 4}, Characterwise},
		{"h", Visual, 1, 0, Selection{4, 0}, Characterwise},
		{"V", VisualLine, 1, 0, Selection{5, 0}, Linewise},
		{"j", VisualLine, 1, 5, Selection{0, 8}, Linewise},
		{"v", Visual, 1, 5, Selection{1, 6}, Characterwise},
		{"<Esc>", Normal, 5, 5, Selection{5, 5}, Characterwise},
		{"V", VisualLine, 5, 5, Selection{5, 8}, Linewise},
		{"j", VisualLine, 5, 8, Selection{5, 9}, Linewise},
		{"V", Normal, 8, 8, Selection{8, 8}, Characterwise},
	} {
		got := view.run(t, step.key)
		span := Span{min(step.selection.Anchor, step.selection.Head), max(step.selection.Anchor, step.selection.Head)}
		if got.Cursor.Anchor != step.anchor || got.Cursor.Head != step.head || got.Selection != step.selection ||
			got.Span != span || got.Kind != step.kind || view.state.Status().Mode != step.mode {
			t.Fatalf("%s: got %+v in mode %v, want %+v and span %+v", step.key, got, view.state.Status().Mode, step, span)
		}
	}
	view = newTargetView("ae\u0301👩‍💻", 0)
	view.run(t, "v")
	if got := view.run(t, "l"); got.Selection != (Selection{0, 4}) || got.Cursor.Head != 1 {
		t.Fatalf("v l: %+v", got)
	}
	if got := view.run(t, "y"); got.Span != (Span{0, 4}) || got.Kind != Characterwise {
		t.Fatalf("Visual yank range: %+v", got)
	}
	if got := view.run(t, "v"); got.Selection != (Selection{1, 1}) || view.state.Status().Mode != Normal {
		t.Fatalf("v toggled off: %+v", got)
	}
	view = newTargetView("a\n", 2)
	if got := view.run(t, "V"); got.Span != (Span{2, 2}) || got.Kind != Linewise {
		t.Fatalf("trailing empty line: %+v", got)
	}

	t.Run("characterwise newline endpoints", func(t *testing.T) {
		view := newTargetView("ab\ncd", 0)
		view.run(t, "v")
		got := view.run(t, "$")
		if got.Cursor.Head != 2 || got.Selection != (Selection{0, 3}) || got.Span != (Span{0, 3}) {
			t.Fatalf("v$: %+v, want a logical cursor on LF and span [0,3)", got)
		}
		if got := view.run(t, "y"); got.Span != (Span{0, 3}) || got.Kind != Characterwise {
			t.Fatalf("v$y: %+v, want characterwise span [0,3)", got)
		}
		view.run(t, "V")
		if got := view.run(t, "v"); got.Cursor.Head != 2 || got.Selection != (Selection{0, 3}) {
			t.Fatalf("v$Vv: %+v, want the same LF endpoint", got)
		}
		if got := view.run(t, "<Esc>"); got.Selection != (Selection{1, 1}) {
			t.Fatalf("v$ Esc: %+v, want last Normal character", got)
		}

		view = newTargetView("a\n\nb", 2)
		view.run(t, "v")
		if got := view.run(t, "y"); got.Span != (Span{2, 3}) || got.Kind != Characterwise {
			t.Fatalf("vy on an empty line: %+v, want characterwise LF", got)
		}
		if got := view.run(t, "k"); got.Selection != (Selection{3, 0}) || got.Span != (Span{0, 3}) {
			t.Fatalf("reverse Visual starting on an empty line: %+v, want both newlines", got)
		}
		view = newTargetView("ab\ncd", 3)
		view.run(t, "v")
		if got := view.run(t, "$"); got.Selection != (Selection{3, 5}) || got.Cursor.Head != 5 {
			t.Fatalf("v$ without a terminating LF: %+v", got)
		}
		if got := view.run(t, "h"); got.Selection != (Selection{3, 5}) || got.Cursor.Head != 4 {
			t.Fatalf("v$h without a terminating LF: %+v, want head on d", got)
		}
		if got := view.run(t, "y"); got.Span != (Span{3, 5}) {
			t.Fatalf("v$hy without a terminating LF: %+v, want cd", got)
		}
		view = newTargetView("ab\ncd", 1)
		view.run(t, "v")
		if got := view.run(t, "l"); got.Selection != (Selection{1, 3}) || got.Cursor.Head != 2 {
			t.Fatalf("vl at the last character: %+v, want the terminating LF", got)
		}
	})
	t.Run("visual vertical motion retains the line-end boundary", func(t *testing.T) {
		view := newTargetView("ab\ncd\nx", 0)
		view.run(t, "v")
		view.run(t, "$")
		if got := view.run(t, "j"); got.Cursor.Head != 5 || got.Selection != (Selection{0, 6}) {
			t.Fatalf("v$j: %+v, want the second LF", got)
		}
		if got := view.run(t, "y"); got.Span != (Span{0, 6}) {
			t.Fatalf("v$jy: %+v, want ab\\ncd\\n", got)
		}
	})
	t.Run("entering visual preserves the normal line-end goal", func(t *testing.T) {
		view := newTargetView("ab\n12345", 0)
		view.run(t, "$")
		view.run(t, "v")
		view.run(t, "j")
		if got := view.run(t, "y"); got.Span != (Span{1, 8}) {
			t.Fatalf("$vjy: %+v, want b\\n12345", got)
		}
	})
}
