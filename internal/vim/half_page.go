package vim

import (
	"context"
	"errors"
)

// Viewport describes zero-based screen rows for one text snapshot. RowCount
// includes soft wraps and padding and excludes folded rows. OffsetAt maps a
// screen row to its destination byte at the host's chosen column; it returns
// false for padding and separators. Retain PreviousVisibleRows with the
// view's scroll setting so a height change can reset an explicit step.
// Use Viewport only in the goroutine that owns the row mapping.
type Viewport struct {
	Frame               Frame
	Cursor              CursorState
	CursorRow, TopRow   int
	VisibleRows         int
	PreviousVisibleRows int
	RowCount            int
	OffsetAt            func(row int) (offset int, ok bool)
}

// HalfPageTarget contains the cursor/selection and viewport destinations.
// Step is the effective distance before clipping at the document boundaries.
// Persist ScrollLines in the session, where zero means half the current view.
type HalfPageTarget struct {
	Target
	Step, ScrollLines int
	CursorRow, TopRow int
}

// ResolveHalfPage clips the cursor and viewport at BOF and EOF. It prefers a
// mapped row in the scrolled viewport and adjusts the viewport if needed to
// keep the destination visible. Visual extensions use the usual Visual spans.
func ResolveHalfPage(viewport Viewport, req Request, scrollLines int) (HalfPageTarget, error) {
	step, scrollLines, err := halfPageStep(viewport, req, scrollLines)
	if err != nil {
		return HalfPageTarget{}, err
	}
	text, head, err := targetOrigin(context.Background(), viewport.Frame, req.Mode, viewport.Cursor)
	if err != nil {
		return HalfPageTarget{}, err
	}
	result := HalfPageTarget{Target: caretTarget(head.offset()), Step: step, ScrollLines: scrollLines}
	if viewport.RowCount > 0 {
		delta := step
		if req.Motion == MotionHalfUp {
			delta = -step
		}
		height := max(1, viewport.VisibleRows)
		top := shiftedRow(viewport.TopRow, delta, max(0, viewport.RowCount-height))
		window := screenRows{top, top + min(height, viewport.RowCount-top) - 1}
		result.CursorRow, head, err = viewport.moveCursor(text, head, delta, window)
		if err != nil {
			return HalfPageTarget{}, err
		}
		result.Target = caretTarget(head.offset())
		result.TopRow = min(max(top, result.CursorRow-height+1), result.CursorRow)
	}
	if isVisual(req.Mode) {
		cursor := CursorState{Anchor: viewport.Cursor.Anchor}
		result.Target, err = visualTarget(text, req.Mode, cursor, head)
		if err != nil {
			return HalfPageTarget{}, err
		}
	}
	return result, nil
}

func halfPageStep(viewport Viewport, req Request, scrollLines int) (step, stored int, err error) {
	if req.Motion != MotionHalfDown && req.Motion != MotionHalfUp {
		return 0, 0, commandError(UnknownCommand)
	}
	if viewport.PreviousVisibleRows > 0 && viewport.PreviousVisibleRows != viewport.VisibleRows {
		scrollLines = 0
	}
	height := max(1, viewport.VisibleRows)
	if req.HasCount {
		scrollLines = min(max(1, req.Count), height)
	}
	stored = min(scrollLines, height)
	if stored <= 0 {
		return max(1, height/2), 0, nil
	}
	return stored, stored, nil
}

type screenRows struct{ first, last int }

func (viewport Viewport) moveCursor(text *targetText, origin targetPoint, delta int, window screenRows) (int, targetPoint, error) {
	if viewport.OffsetAt == nil {
		return 0, targetPoint{}, errors.New("Vim viewport requires a screen row mapping")
	}
	last := viewport.RowCount - 1
	row := min(max(0, viewport.CursorRow), last)
	dest := shiftedRow(row, delta, last)
	if dest == row {
		return row, origin, nil
	}
	travel, direction := screenRows{row + 1, last}, 1
	if dest < row {
		travel, direction = screenRows{0, row - 1}, -1
	}
	visible := screenRows{max(travel.first, window.first), min(travel.last, window.last)}
	found, offset, ok := viewport.mappedRow(visible, dest, direction)
	if !ok {
		found, offset, ok = viewport.mappedRow(travel, dest, direction)
	}
	if !ok {
		return row, origin, nil
	}
	if offset < 0 || offset > text.Len() {
		return 0, targetPoint{}, errors.New("Vim viewport maps outside the text snapshot")
	}
	point, err := text.point(offset)
	if err != nil {
		return 0, targetPoint{}, err
	}
	return found, point.character(), nil
}

func (viewport Viewport) mappedRow(rows screenRows, dest, direction int) (row, offset int, ok bool) {
	if rows.first > rows.last {
		return 0, 0, false
	}
	dest = min(max(dest, rows.first), rows.last)
	if offset, ok := viewport.OffsetAt(dest); ok {
		return dest, offset, true
	}
	far, near := dest+direction, dest-direction
	contains := func(row int) bool { return rows.first <= row && row <= rows.last }
	for contains(far) || contains(near) {
		if contains(far) {
			if offset, ok := viewport.OffsetAt(far); ok {
				return far, offset, true
			}
			far += direction
		}
		if contains(near) {
			if offset, ok := viewport.OffsetAt(near); ok {
				return near, offset, true
			}
			near -= direction
		}
	}
	return 0, 0, false
}

func shiftedRow(row, delta, last int) int {
	row = min(max(0, row), last)
	return max(0, row+min(delta, last-row))
}
