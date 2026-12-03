package app

import (
	"math"
	"sort"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
)

const vimViewportUnavailable vim.MessageCode = "ViewportUnavailable"

func (v *vimView) halfPage(frame vim.Frame, req vim.Request, cursor vim.CursorState, step int) (vim.HalfPageTarget, error) {
	st := v.state
	text := frame.Text.(editor.Snapshot)
	height := st.ViewportHeight()
	rowHeight := vimRowHeight(st, text)
	if st.FitContent || height <= 0 || rowHeight <= 0 {
		return vim.HalfPageTarget{}, vimError(vimViewportUnavailable)
	}
	rowAt := func(y float64) int { return int(math.Round(y / rowHeight)) }
	lineTop := func(line int) int { return rowAt(st.LineTop(line)) }
	head := frame.Primary.Head
	if req.Mode == vim.Visual || req.Mode == vim.VisualLine {
		head = cursor.Head
	}
	origin := text.Pos(head)
	originRow := lineTop(origin.Line)
	if lineTop(origin.Line+1)-originRow != 1 {
		return vim.HalfPageTarget{}, vimError(vimViewportUnavailable)
	}
	// LineTop excludes folded lines. Search the geometry directly so a
	// screen-row lookup stays logarithmic even for a large document.
	wrapped := false
	viewport := vim.Viewport{
		Frame: frame, Cursor: cursor, CursorRow: originRow,
		TopRow: int(math.Floor(st.ScrollY() / rowHeight)), RowCount: lineTop(text.LineCount()),
		VisibleRows: max(1, int(math.Floor(height/rowHeight))), PreviousVisibleRows: v.visibleRows,
		OffsetAt: func(row int) (int, bool) {
			line := sort.Search(text.LineCount(), func(i int) bool { return lineTop(i+1) > row })
			if line >= text.LineCount() {
				return 0, false
			}
			wrapped = lineTop(line+1)-lineTop(line) != 1
			return text.Offset(editor.Pos{Line: line, Col: origin.Col}), true
		},
	}
	target, err := vim.ResolveHalfPage(viewport, req, step)
	if err != nil {
		return vim.HalfPageTarget{}, err
	}
	// MyGo exposes logical line geometry, but no offset hit test for a
	// wrapped sub-row. Crossing wrapped lines consumes their measured rows.
	if wrapped {
		return vim.HalfPageTarget{}, vimError(vimViewportUnavailable)
	}
	if err := v.Select(target.Selection); err != nil {
		return vim.HalfPageTarget{}, err
	}
	st.SetScrollY(float64(target.TopRow) * rowHeight)
	v.visibleRows = viewport.VisibleRows
	return target, nil
}

func vimRowHeight(st *editor.State, text editor.Snapshot) float64 {
	if !st.SoftWrap {
		return st.LineTop(1) - st.LineTop(0)
	}
	// A trailing empty line stays one row even when the whole viewport wraps.
	end := text.LineCount() - 1
	if text.LineStart(end) == text.Len() {
		if height := st.LineTop(end+1) - st.LineTop(end); height > 0 {
			return height
		}
	}
	fontSize, lineHeight := st.Font.Size, st.LineHeight
	if fontSize <= 0 {
		fontSize = 13 // MyGo State's documented default font size.
	}
	if lineHeight <= 0 {
		lineHeight = 1.5 // MyGo State's documented line height multiplier.
	}
	nominal := float64(fontSize * lineHeight)
	first, last := st.VisibleLines()
	for line := max(0, first); line <= min(last, end); line++ {
		// MyGo rounds the configured height to the nearest device pixel.
		// Use the measured height of a single screen row, independent of
		// the number of bytes on that row.
		height := st.LineTop(line+1) - st.LineTop(line)
		if height > 0 && math.Abs(height-nominal) <= 0.5 {
			return height
		}
	}
	return 0
}
