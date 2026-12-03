package vim

func (text *targetText) resolveMotion(origin targetPoint, req Request, cursor CursorState) (Target, error) {
	vertical := req.Motion == MotionUp || req.Motion == MotionDown
	distance := motionDistance{count: req.Count, column: origin.index}
	if vertical && cursor.Head == origin.offset() {
		distance.lineEnd = cursor.PreferLineEnd
		if cursor.HasPreferredColumn {
			distance.column = max(0, cursor.PreferredColumn)
		}
	}
	dest, err := text.motionPoint(origin, req, distance)
	if err != nil {
		return Target{}, err
	}
	head := dest.character()
	if req.Mode == Visual && (req.Motion == MotionRight || req.Motion == MotionLineEnd || distance.lineEnd) {
		head = dest
	}
	target := caretTarget(head.offset())
	target.Cursor.PreferLineEnd = req.Motion == MotionLineEnd || distance.lineEnd
	if vertical && !distance.lineEnd {
		target.Cursor.PreferredColumn = distance.column
		target.Cursor.HasPreferredColumn = true
	}
	if isVisual(req.Mode) {
		target.Cursor.Anchor = cursor.Anchor
		return visualTarget(text, req.Mode, target.Cursor, head)
	}
	if req.Operator != OperatorNone {
		target.Span, target.Kind, target.includesFinalEmpty = text.operatorSpan(origin, dest, req)
	}
	return target, nil
}

type motionDistance struct {
	count, column int
	lineEnd       bool
}

func (text *targetText) motionPoint(origin targetPoint, req Request, distance motionDistance) (targetPoint, error) {
	switch req.Motion {
	case MotionLeft:
		origin.index = max(0, origin.index-distance.count)
	case MotionRight:
		origin.index += min(distance.count, origin.line.count()-origin.index)
	case MotionLineStart:
		origin.index = 0
	case MotionFirstNonBlank:
		origin = origin.line.firstNonBlank().character()
	case MotionDown, MotionUp, MotionLineEnd, MotionFirstLine, MotionLastLine, MotionWholeLine:
		return text.lineMotion(origin, req, distance)
	case MotionWord, MotionBackWord, MotionEndWord:
		return text.wordMotion(origin, req, distance.count)
	case MotionFind, MotionRepeatFind:
		return findCharacter(origin, req, distance.count)
	default:
		return targetPoint{}, commandError(UnknownCommand)
	}
	return origin, nil
}

func (text *targetText) lineMotion(origin targetPoint, req Request, distance motionDistance) (targetPoint, error) {
	number := origin.line.number
	last := text.LineCount() - 1
	if req.Mode == Normal && req.Operator != OperatorNone {
		last = text.lastNormalEditLine(number)
	}
	switch req.Motion {
	case MotionDown:
		if number == last && req.Operator != OperatorNone {
			return targetPoint{}, commandError(NoMatch)
		}
		number += min(distance.count, last-number)
	case MotionUp:
		if number == 0 && req.Operator != OperatorNone {
			return targetPoint{}, commandError(NoMatch)
		}
		number = max(0, number-distance.count)
	case MotionLineEnd, MotionWholeLine:
		if number == last && distance.count > 1 {
			return targetPoint{}, commandError(NoMatch)
		}
		number += min(distance.count-1, last-number)
	case MotionFirstLine, MotionLastLine:
		number = 0
		if req.Motion == MotionLastLine {
			number = last
		}
		if req.HasCount {
			number = min(distance.count-1, last)
		}
	}
	line, err := text.line(number)
	if err != nil {
		return targetPoint{}, err
	}
	switch req.Motion {
	case MotionDown, MotionUp:
		if distance.lineEnd {
			if req.Mode == Visual {
				return line.end(), nil
			}
			return line.end().character(), nil
		}
		return targetPoint{line, min(distance.column, line.count())}.character(), nil
	case MotionLineEnd:
		if req.Mode == Visual {
			return line.end(), nil
		}
		return line.end().character(), nil
	default:
		return line.firstNonBlank().character(), nil
	}
}

// From a real line, a normal line edit stops before the zero-byte line after
// a terminal LF. The editor can still address that line explicitly.
func (text *targetText) lastNormalEditLine(origin int) int {
	last := text.LineCount() - 1
	if origin < last && text.LineStart(last) == text.Len() {
		return last - 1
	}
	return last
}

func (text *targetText) operatorSpan(origin, dest targetPoint, req Request) (Span, TargetKind, bool) {
	start, end := origin, dest
	if dest.offset() < origin.offset() {
		start, end = dest, origin
	}
	switch req.Motion {
	case MotionUp, MotionDown, MotionFirstLine, MotionLastLine, MotionWholeLine:
		return text.lineOperatorSpan(start.line.number, end.line.number)
	}
	inclusive := inclusiveMotion(origin, req)
	// A final w step from an empty line takes its separator only linewise.
	if req.Motion == MotionWord && !inclusive && end.line.count() == 0 {
		if start.index <= start.line.firstNonBlank().index {
			return text.lineOperatorSpan(start.line.number, end.line.number)
		}
		return Span{start.offset(), end.offset()}, Characterwise, false
	}
	if start.line.number != end.line.number && !inclusive && end.index == 0 {
		// Vim's exclusive motion ends on the previous line in this case.
		last := end.line.number - 1
		if start.index <= start.line.firstNonBlank().index {
			return text.lineOperatorSpan(start.line.number, last)
		}
		return Span{start.offset(), text.LineEnd(last)}, Characterwise, false
	}
	if inclusive {
		end = end.after()
	}
	// Vim's d-special absorbs the remaining blanks and separator for deletes.
	if req.Operator == OperatorDelete && start.line.number != end.line.number &&
		start.index <= start.line.firstNonBlank().index && end.skipIndent().index == end.line.count() {
		return text.lineOperatorSpan(start.line.number, end.line.number)
	}
	return Span{Start: start.offset(), End: end.offset()}, Characterwise, false
}

func (text *targetText) lineOperatorSpan(first, last int) (Span, TargetKind, bool) {
	return text.lineSpan(first, last), Linewise, text.LineStart(last) == text.Len()
}

func inclusiveMotion(origin targetPoint, req Request) bool {
	switch req.Motion {
	case MotionLineEnd, MotionEndWord:
		return true
	case MotionWord:
		return req.Operator == OperatorChange && origin.class() != wordSpace
	case MotionFind, MotionRepeatFind:
		return req.Direction == Forward
	}
	return false
}
