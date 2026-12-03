package vim

import (
	"strings"
	"unicode/utf8"
)

// NoMatch indicates that a motion could not reach an applicable target.
const NoMatch MessageCode = "NoMatch"

func findCharacter(origin targetPoint, req Request, count int) (targetPoint, error) {
	if req.Motion == MotionRepeatFind && req.CharArg == "" {
		return targetPoint{}, commandError(NoPreviousCharFind)
	}
	if req.CharArg == "" || (req.Direction != Forward && req.Direction != Backward) {
		return targetPoint{}, commandError(UnsupportedArgument)
	}
	step := 1
	if req.Direction == Backward {
		step = -1
	}
	for index := origin.index + step; index >= 0 && index < origin.line.count(); index += step {
		point := targetPoint{origin.line, index}
		if point.cluster() != req.CharArg {
			continue
		}
		if req.Till {
			point.index -= step
			if req.Motion == MotionRepeatFind && point.index == origin.index {
				continue
			}
		}
		count--
		if count == 0 {
			return point, nil
		}
	}
	return targetPoint{}, commandError(NoMatch)
}

const brackets = "()[]{}"

func (text *targetText) pairTarget(req Request, cursor CursorState, offset int) (Target, error) {
	origin, err := text.pairEndpoint(offset, req.Mode == Normal)
	if err != nil {
		return Target{}, err
	}
	match, err := text.matchPair(origin)
	if err != nil {
		return Target{}, err
	}
	dest, err := text.pairEndpoint(match, false)
	if err != nil {
		return Target{}, err
	}
	if isVisual(req.Mode) {
		anchor := origin
		if cursor.Anchor != origin.Start {
			anchor, err = text.pairEndpoint(cursor.Anchor, false)
			if err != nil {
				return Target{}, err
			}
		}
		return text.visualSelection(req.Mode, CursorState{}, anchor, dest), nil
	}
	target := caretTarget(dest.Start)
	if req.Operator != OperatorNone {
		target.Span, target.Kind, err = text.pairOperatorSpan(origin, dest, req.Operator)
		if err != nil {
			return Target{}, err
		}
	}
	return target, nil
}

func (text *targetText) pairOperatorSpan(first, last rangeEndpoint, operator Operator) (Span, TargetKind, error) {
	if last.Start < first.Start {
		first, last = last, first
	}
	span := Span{first.Start, last.End}
	if operator != OperatorDelete || first.line == last.line {
		return span, Characterwise, nil
	}
	// Check d-special without segmenting all the leading or trailing text.
	for _, edge := range []Span{{text.LineStart(first.line), first.Start}, {last.End, text.LineEnd(last.line)}} {
		indent, err := text.pairIndent(edge)
		if err != nil {
			return Span{}, Characterwise, err
		}
		if !indent {
			return span, Characterwise, nil
		}
	}
	return text.lineSpan(first.line, last.line), Linewise, nil
}

func (text *targetText) pairIndent(edge Span) (bool, error) {
	for edge.Start < edge.End {
		var first byte
		offset, err := text.scanPairBytes(edge, 1, func(b byte) bool {
			first = b
			return b != ' ' && b != '\t'
		})
		if err != nil || offset < 0 {
			return err == nil, err
		}
		if first < utf8.RuneSelf {
			return false, nil
		}
		// Non-ASCII bytes can extend a space or tab grapheme.
		point, err := text.pairEndpoint(offset, false)
		if err != nil {
			return false, err
		}
		if point.Start == offset {
			return false, nil
		}
		edge.Start = point.End
	}
	return true, nil
}

func (text *targetText) matchPair(point rangeEndpoint) (int, error) {
	var bracket int
	start, err := text.scanPairBytes(Span{point.Start, text.LineEnd(point.line)}, 1, func(b byte) bool {
		bracket = strings.IndexByte(brackets, b)
		return bracket >= 0
	})
	if err != nil {
		return 0, err
	}
	if start < 0 {
		return 0, commandError(NoMatch)
	}
	return scanPair(text, start, bracket)
}

func scanPair(text *targetText, offset, bracket int) (int, error) {
	if err := text.ctx.Err(); err != nil {
		return 0, err
	}
	step := 1
	if bracket%2 != 0 {
		step = -1
	}
	start, end := brackets[bracket], brackets[bracket^1]
	depth := 1
	origin, lineCount := text.LineOf(offset), text.LineCount()
	for line := origin; line >= 0 && line < lineCount; line += step {
		if err := text.ctx.Err(); err != nil {
			return 0, err
		}
		span := Span{text.LineStart(line), text.LineEnd(line)}
		if line == origin {
			if step > 0 {
				span.Start = offset + 1
			} else {
				span.End = offset
			}
		}
		match, err := text.scanPairBytes(span, step, func(b byte) bool {
			switch b {
			case start:
				depth++
			case end:
				depth--
			}
			return depth == 0
		})
		if err != nil {
			return 0, err
		}
		if match >= 0 {
			return match, nil
		}
	}
	return 0, commandError(NoMatch)
}

const pairScanChunk = 4096

// ASCII bracket bytes cannot be UTF-8 continuation bytes.
func (text *targetText) scanPairBytes(span Span, step int, accept func(byte) bool) (int, error) {
	for span.Start < span.End {
		size := min(pairScanChunk, span.End-span.Start)
		start, index := span.Start, 0
		if step > 0 {
			span.Start += size
		} else {
			span.End -= size
			start, index = span.End, size-1
		}
		block, err := text.pairSlice(start, start+size)
		if err != nil {
			return -1, err
		}
		for ; index >= 0 && index < size; index += step {
			if accept(block[index]) {
				return start + index, nil
			}
		}
	}
	return -1, text.ctx.Err()
}
