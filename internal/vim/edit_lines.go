package vim

import (
	"strings"
	"unicode/utf8"
)

func (text *targetText) planLineOperator(frame Frame, op EditRequest) (EditPlan, error) {
	_, last := text.coveredLines(op.Target)
	span := op.Target.Span
	reg := &Register{Kind: RegisterLinewise, Text: text.Slice(span.Start, text.LineEnd(last))}
	following := last+1 < text.LineCount()
	switch op.Operator {
	case OperatorChange:
		replacement := ""
		if following {
			replacement = "\n"
		}
		return text.editPlan(span, replacement, EditPlan{Register: reg, Selection: caret(span.Start), Mode: Insert}), nil
	case OperatorDelete:
		return text.planLineDelete(span, reg, following)
	case OperatorYank:
		at, err := text.lineYankCaret(frame, op)
		if err != nil {
			return EditPlan{}, err
		}
		return EditPlan{Register: reg, Selection: caret(at), Mode: Normal}, nil
	default:
		return EditPlan{}, commandError(UnknownCommand)
	}
}

func (text *targetText) planLineDelete(span Span, reg *Register, following bool) (EditPlan, error) {
	at := span.Start
	first := text.LineOf(span.Start)
	switch {
	case first > 0 && (!following || span.End == text.Len()):
		previous, err := text.line(first - 1)
		if err != nil {
			return EditPlan{}, err
		}
		at = previous.firstNonBlank().character().offset()
		if !following {
			span.Start = previous.end().offset()
		}
	case following:
		next, err := text.line(text.LineOf(span.End))
		if err != nil {
			return EditPlan{}, err
		}
		at += next.firstNonBlank().character().offset() - next.start
	}
	if span.Start == span.End {
		return EditPlan{Selection: caret(at), Mode: Normal}, nil
	}
	return text.editPlan(span, "", EditPlan{Register: reg, Selection: caret(at), Mode: Normal}), nil
}

func (text *targetText) lineYankCaret(frame Frame, op EditRequest) (int, error) {
	if isVisual(op.Mode) {
		point, err := text.pairEndpoint(visualStart(op.Target), true)
		return point.Start, err
	}
	if op.Motion == MotionUp {
		return op.Target.Cursor.Head, nil
	}
	origin, err := text.point(frame.Primary.Head)
	if err != nil {
		return 0, err
	}
	first := text.LineOf(op.Target.Span.Start)
	if first == origin.line.number {
		return origin.character().offset(), nil
	}
	line, err := text.line(first)
	if err != nil {
		return 0, err
	}
	return line.firstNonBlank().character().offset(), nil
}

func visualStart(target Target) int {
	if target.Kind == Linewise && target.Cursor.Head < target.Cursor.Anchor {
		return target.Cursor.Head
	}
	return target.Span.Start
}

func (text *targetText) planPut(op EditRequest, reg Register) (EditPlan, error) {
	if reg.Kind == RegisterEmpty || (reg.Kind == RegisterCharacterwise && reg.Text == "") {
		return EditPlan{}, commandError(NoRegister)
	}
	origin, err := text.point(op.Target.Span.Start)
	if err != nil {
		return EditPlan{}, err
	}
	switch reg.Kind {
	case RegisterLinewise:
		return text.planLinePut(origin, op, reg.Text)
	case RegisterCharacterwise:
		return text.planCharPut(origin, op, reg.Text)
	default:
		return EditPlan{}, commandError(InvalidRange)
	}
}

func (text *targetText) planCharPut(origin targetPoint, op EditRequest, value string) (EditPlan, error) {
	count := max(1, op.Count)
	if err := checkRepeatedEdit(count, len(value)); err != nil {
		return EditPlan{}, err
	}
	if !utf8.ValidString(value) {
		return EditPlan{}, commandError(InvalidRange)
	}
	at := origin.offset()
	if op.Edit == EditPutAfter {
		at = origin.after().offset()
	}
	span := Span{at, at}
	if err := text.checkEditLength(span, count*len(value)); err != nil {
		return EditPlan{}, err
	}
	replacement := strings.Repeat(value, count)
	head := 0
	// Vim leaves a multiline characterwise put at the first inserted line.
	if !strings.ContainsRune(value, '\n') {
		bounds, err := graphemeBoundaries(value)
		if err != nil {
			return EditPlan{}, err
		}
		head = len(replacement) - len(value) + bounds[len(bounds)-2]
	}
	return text.normalChange(span, replacement, head)
}

func (text *targetText) planLinePut(origin targetPoint, op EditRequest, value string) (EditPlan, error) {
	count := max(1, op.Count)
	if len(value) >= maxEditBytes {
		return EditPlan{}, commandError(EditTooLarge)
	}
	if err := checkRepeatedEdit(count, len(value)+1); err != nil {
		return EditPlan{}, err
	}
	if !utf8.ValidString(value) {
		return EditPlan{}, commandError(InvalidRange)
	}
	at := origin.line.start
	after := op.Edit == EditPutAfter
	atEOF := after && origin.line.number+1 == text.LineCount()
	if after {
		at = origin.line.end().offset()
		if !atEOF {
			at = text.LineStart(origin.line.number + 1)
		}
	}
	span := Span{at, at}
	if err := text.checkEditLength(span, count*(len(value)+1)); err != nil {
		return EditPlan{}, err
	}
	unit, head := value+"\n", 0
	if atEOF {
		unit, head = "\n"+value, 1
	}
	first, _, _ := strings.Cut(value, "\n")
	bounds, err := graphemeBoundaries(first)
	if err != nil {
		return EditPlan{}, err
	}
	line := targetLine{content: first, bounds: bounds}
	selection := caret(at + head + line.firstNonBlank().character().offset())
	return text.editPlan(span, strings.Repeat(unit, count), EditPlan{Selection: selection, Mode: Normal}), nil
}

func (text *targetText) planJoin(op EditRequest) (EditPlan, error) {
	first, last := text.coveredLines(op.Target)
	if !isVisual(op.Mode) {
		last = first + min(max(2, op.Count)-1, text.lastNormalEditLine(first)-first)
	} else if first == last && last+1 < text.LineCount() {
		last++
	}
	if first == last {
		return EditPlan{Selection: caret(op.Target.Cursor.Head), Mode: Normal}, nil
	}
	span := Span{text.LineStart(first), text.LineEnd(last)}
	var joined strings.Builder
	left := text.Slice(span.Start, text.LineEnd(first))
	joined.WriteString(left)
	seam := 0
	for line := first + 1; line <= last; line++ {
		right := strings.TrimLeft(text.Slice(text.LineStart(line), text.LineEnd(line)), " \t")
		seam = joined.Len()
		if needsJoinSpace(joined.String(), right) {
			joined.WriteByte(' ')
		}
		joined.WriteString(right)
	}
	return text.normalChange(span, joined.String(), seam)
}

func needsJoinSpace(left, right string) bool {
	if left == "" || right == "" || right[0] == ')' {
		return false
	}
	last := left[len(left)-1]
	return last != ' ' && last != '\t'
}
