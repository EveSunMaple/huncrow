package vim

import (
	"strings"
	"testing"
)

func (view *targetView) page(t *testing.T, viewport *Viewport, keys ...string) HalfPageTarget {
	t.Helper()
	req := view.feed(t, keys...)
	status := view.state.Status()
	viewport.Frame, viewport.Cursor = view.frame, status.Cursor
	got, err := ResolveHalfPage(*viewport, req, status.ScrollLines)
	if err != nil {
		t.Fatalf("%v: %v", keys, err)
	}
	view.state.Finish(Result{Success: true, Cursor: &got.Cursor, ScrollLines: &got.ScrollLines})
	view.frame.Primary = got.Selection
	viewport.CursorRow, viewport.TopRow = got.CursorRow, got.TopRow
	viewport.PreviousVisibleRows = viewport.VisibleRows
	if got.CursorRow < got.TopRow || got.CursorRow-got.TopRow >= max(1, viewport.VisibleRows) {
		t.Fatalf("%v: cursor is outside the returned viewport: %+v", keys, got)
	}
	return got
}

func TestVimHalfPage(t *testing.T) {
	text := strings.TrimSuffix(strings.Repeat("x\n", 40), "\n")
	viewport := Viewport{
		VisibleRows: 20, RowCount: 40,
		OffsetAt: func(row int) (int, bool) { return row * 2, true },
	}
	t.Run("per-view scroll step and resizing", func(t *testing.T) {
		view := newTargetView(text, 0)
		port := viewport
		for _, step := range []struct {
			keys       []string
			step, row  int
			top, saved int
		}{
			{[]string{"<C-D>"}, 10, 10, 10, 0},
			{[]string{"3", "<C-D>"}, 3, 13, 13, 3},
			{[]string{"<C-U>"}, 3, 10, 10, 3},
			{[]string{"9", "9", "<C-D>"}, 20, 30, 20, 20},
		} {
			got := view.page(t, &port, step.keys...)
			if got.Step != step.step || got.CursorRow != step.row || got.Cursor.Head != step.row*2 ||
				got.TopRow != step.top || view.state.Status().ScrollLines != step.saved {
				t.Fatalf("%v: got %+v, want %+v", step.keys, got, step)
			}
		}
		other, otherPort := newTargetView(text, 0), viewport
		if got := other.page(t, &otherPort, "<C-D>"); got.Step != 10 || got.CursorRow != 10 {
			t.Fatalf("new view: %+v", got)
		}
		view.page(t, &port, "3", "<C-U>")
		port.VisibleRows = 12
		if got := view.page(t, &port, "<C-U>"); got.Step != 6 || got.ScrollLines != 0 || got.CursorRow != 21 || got.TopRow != 11 {
			t.Fatalf("resized viewport: %+v", got)
		}
		if got := view.page(t, &port, "<C-D>"); got.Step != 6 || got.ScrollLines != 0 || got.CursorRow != 27 {
			t.Fatalf("resized step in the opposite direction: %+v", got)
		}
	})
	t.Run("boundary and empty document", func(t *testing.T) {
		view, port := newTargetView(text, 76), viewport
		port.CursorRow, port.TopRow = 38, 20
		if got := view.page(t, &port, "<C-D>"); got.CursorRow != 39 || got.TopRow != 20 || got.Selection != (Selection{78, 78}) {
			t.Fatalf("EOF: %+v", got)
		}
		if got := view.page(t, &port, "4", "0", "<C-U>"); got.CursorRow != 19 || got.Step != 20 || got.TopRow != 0 {
			t.Fatalf("window reaches BOF before cursor: %+v", got)
		}
		if got := view.page(t, &port, "<C-U>"); got.CursorRow != 0 || got.TopRow != 0 || got.Selection != (Selection{}) {
			t.Fatalf("BOF: %+v", got)
		}
		empty := newTargetView("", 0)
		noRows := Viewport{VisibleRows: 1}
		if got := empty.page(t, &noRows, "<C-D>"); got.Step != 1 || got.Target != (Target{}) || got.TopRow != 0 {
			t.Fatalf("empty document: %+v", got)
		}
	})
	t.Run("readonly linewise extension", func(t *testing.T) {
		view, port := newTargetView(text, 8), viewport
		view.frame.ReadOnly = true
		port.CursorRow = 4
		view.run(t, "V")
		got := view.page(t, &port, "<C-D>")
		if got.Kind != Linewise || got.Cursor != (CursorState{Anchor: 8, Head: 28}) ||
			got.Span != (Span{8, 30}) || got.Selection != (Selection{8, 30}) {
			t.Fatalf("readonly VisualLine down: %+v", got)
		}
		view.page(t, &port, "<C-U>")
		got = view.page(t, &port, "<C-U>")
		if got.Kind != Linewise || got.Cursor != (CursorState{Anchor: 8, Head: 0}) ||
			got.Selection != (Selection{10, 0}) || view.state.Status().Mode != VisualLine {
			t.Fatalf("readonly VisualLine up across anchor: %+v", got)
		}
	})
	t.Run("screen rows include wraps and padding", func(t *testing.T) {
		view := newTargetView("abcd\nx\n yz\nend\n", 0)
		offsets := []int{0, 2, -1, 8, 11, -1}
		port := Viewport{
			VisibleRows: 4, RowCount: len(offsets),
			OffsetAt: func(row int) (int, bool) { return offsets[row], offsets[row] >= 0 },
		}
		if got := view.page(t, &port, "<C-D>"); got.CursorRow != 3 || got.Cursor.Head != 8 || got.TopRow != 2 {
			t.Fatalf("forward past alignment padding and folded text: %+v", got)
		}
		if got := view.page(t, &port, "9", "<C-D>"); got.CursorRow != 4 || got.Cursor.Head != 11 || got.TopRow != 2 {
			t.Fatalf("bottom padding is not a target: %+v", got)
		}
		if got := view.page(t, &port, "2", "<C-U>"); got.CursorRow != 1 || got.Cursor.Head != 2 || got.TopRow != 0 {
			t.Fatalf("backward onto a soft wrap: %+v", got)
		}
		offsets = []int{0, 2, -1, -1, -1, 8, 11}
		port.RowCount = len(offsets)
		view.run(t, "0")
		port.CursorRow = 0
		if got := view.page(t, &port, "2", "<C-D>"); got.CursorRow != 5 || got.Cursor.Head != 8 || got.TopRow != 2 {
			t.Fatalf("long padding block: %+v", got)
		}
		view = newTargetView("abcd\nx\n yz\nend\n", 11)
		port.CursorRow, port.TopRow = 6, 3
		if got := view.page(t, &port, "2", "<C-U>"); got.CursorRow != 1 || got.Cursor.Head != 2 || got.TopRow != 1 {
			t.Fatalf("long padding block upward: %+v", got)
		}
		offsets = []int{0, -1, -1, -1, -1, -1, -1, 11}
		view = newTargetView("abcd\nx\n yz\nend\n", 0)
		port.CursorRow, port.TopRow, port.RowCount = 0, 0, len(offsets)
		if got := view.page(t, &port, "2", "<C-D>"); got.CursorRow != 7 || got.Cursor.Head != 11 || got.TopRow != 4 {
			t.Fatalf("viewport entirely over padding: %+v", got)
		}
	})
}
