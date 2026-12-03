package vim

import (
	"context"
	"errors"
)

// TargetKind describes the span supplied to an operator.
type TargetKind uint8

const (
	Characterwise TargetKind = iota
	Linewise
)

// Target carries the logical cursor, the direction-preserving host selection,
// and the ordered span for editing. A movement's selection can differ from
// its operator span.
type Target struct {
	Cursor    CursorState
	Selection Selection
	Span      Span
	Kind      TargetKind
	// A span ending at EOF can cover the separator with or without including
	// the zero-byte logical line after it.
	includesFinalEmpty bool
}

// ResolveTarget computes a target without applying it. Frame.Primary.Head is
// the source in Normal and Insert. Visual uses the logical cursor and anchor
// supplied by the session because the host selection includes both endpoints.
func ResolveTarget(frame Frame, req Request, cursor CursorState) (Target, error) {
	return ResolveTargetContext(context.Background(), frame, req, cursor)
}

// ResolveTargetContext is ResolveTarget with cancellation for scans over the
// snapshot, such as matching a bracket across a large document.
func ResolveTargetContext(ctx context.Context, frame Frame, req Request, cursor CursorState) (Target, error) {
	if req.Motion == MotionMatchPair && (req.Kind == RequestMove || req.Kind == RequestEdit) {
		text, err := newTargetText(ctx, frame.Text)
		if err != nil {
			return Target{}, err
		}
		return text.pairTarget(req, cursor, activityOffset(frame, req.Mode, cursor))
	}
	text, origin, err := targetOrigin(ctx, frame, req.Mode, cursor)
	if err != nil {
		return Target{}, err
	}
	switch req.Kind {
	case RequestMode:
		return resolveMode(origin, req, min(frame.Primary.Head, text.Len()))
	case RequestSelect:
		if !isVisual(req.TargetMode) {
			return caretTarget(origin.character().offset()), nil
		}
		if !isVisual(req.Mode) {
			if cursor.Head != origin.offset() {
				cursor = CursorState{}
			}
			cursor.Anchor = origin.offset()
		}
		return visualTarget(text, req.TargetMode, cursor, origin)
	case RequestMove, RequestEdit:
		return resolveCommand(text, origin, req, cursor)
	default:
		return Target{}, commandError(UnknownCommand)
	}
}

func targetOrigin(ctx context.Context, frame Frame, mode Mode, cursor CursorState) (*targetText, targetPoint, error) {
	text, err := newTargetText(ctx, frame.Text)
	if err != nil {
		return nil, targetPoint{}, err
	}
	point, err := text.point(activityOffset(frame, mode, cursor))
	if err != nil {
		return nil, targetPoint{}, err
	}
	if mode == Normal {
		point = point.character()
	}
	return text, point, nil
}

// NormalCaret clamps a caret to the start of a Normal-mode grapheme.
func NormalCaret(text Text, offset int) int {
	offset = min(max(offset, 0), text.Len())
	_, point, err := targetOrigin(context.Background(), Frame{Text: text, Primary: caret(offset)}, Normal, CursorState{})
	if err != nil {
		// Native history may restore a line with invalid UTF-8 bytes. The
		// start remains a valid caret even when that line has no segmentation.
		return text.LineStart(text.LineOf(offset))
	}
	return point.offset()
}

func newTargetText(ctx context.Context, text Text) (*targetText, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if text == nil || text.LineCount() < 1 {
		return nil, errors.New("Vim target requires a text snapshot with at least one line")
	}
	return &targetText{Text: text, ctx: ctx}, nil
}

func activityOffset(frame Frame, mode Mode, cursor CursorState) int {
	if isVisual(mode) {
		return cursor.Head
	}
	return frame.Primary.Head
}

func resolveMode(origin targetPoint, req Request, caret int) (Target, error) {
	switch req.Motion {
	case MotionInsertBefore:
	case MotionInsertAfter:
		origin = origin.after()
	case MotionFirstNonBlank:
		origin = origin.line.firstNonBlank()
	case MotionInsertEnd:
		origin = origin.line.end()
	case MotionExitInsert:
		if caret == origin.offset() {
			origin.index = max(0, origin.index-1)
		}
	default:
		return Target{}, commandError(UnknownCommand)
	}
	return caretTarget(origin.offset()), nil
}

func resolveCommand(text *targetText, origin targetPoint, req Request, cursor CursorState) (Target, error) {
	if isVisual(req.Mode) && req.Motion == MotionNone {
		return visualTarget(text, req.Mode, cursor, origin)
	}
	req.Count = max(1, req.Count)
	if req.Object != ObjectNone {
		span, err := wordObject(origin, req.Object, req.Count)
		if err != nil {
			return Target{}, err
		}
		target := caretTarget(origin.offset())
		target.Span = span
		return target, nil
	}
	if req.Edit == EditDeleteChar {
		target := caretTarget(origin.offset())
		end := origin
		end.index += min(req.Count, origin.line.count()-origin.index)
		target.Span.End = end.offset()
		return target, nil
	}
	if req.Kind == RequestEdit && req.Edit != EditNone && req.Motion == MotionNone {
		return caretTarget(origin.offset()), nil
	}
	return text.resolveMotion(origin, req, cursor)
}

func caretTarget(offset int) Target {
	return Target{
		Cursor:    CursorState{Anchor: offset, Head: offset},
		Selection: Selection{Anchor: offset, Head: offset},
		Span:      Span{Start: offset, End: offset},
	}
}

func isVisual(mode Mode) bool { return mode == Visual || mode == VisualLine }

func visualTarget(text *targetText, mode Mode, cursor CursorState, head targetPoint) (Target, error) {
	anchor := head
	if cursor.Anchor != head.offset() {
		var err error
		anchor, err = text.point(cursor.Anchor)
		if err != nil {
			return Target{}, err
		}
	}
	return text.visualSelection(mode, cursor, endpointOf(anchor), endpointOf(head)), nil
}

type rangeEndpoint struct {
	Span
	line int
}

func endpointOf(point targetPoint) rangeEndpoint {
	return rangeEndpoint{Span: Span{point.offset(), point.after().offset()}, line: point.line.number}
}

func (text *targetText) visualSelection(mode Mode, cursor CursorState, start, end rangeEndpoint) Target {
	cursor.Anchor, cursor.Head = start.Start, end.Start
	backward := end.Start < start.Start
	if backward {
		start, end = end, start
	}
	span := Span{Start: start.Start, End: end.End}
	kind := Characterwise
	if mode == VisualLine {
		span = text.lineSpan(start.line, end.line)
		kind = Linewise
	} else if end.Start == end.End && end.End < text.Len() {
		span.End++
	}
	selection := Selection{Anchor: span.Start, Head: span.End}
	if backward {
		selection.Anchor, selection.Head = selection.Head, selection.Anchor
	}
	return Target{
		Cursor: cursor, Selection: selection, Span: span, Kind: kind,
		includesFinalEmpty: end.Start == text.Len() && text.LineStart(end.line) == text.Len(),
	}
}
