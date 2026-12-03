package vim

import (
	"unicode"
	"unicode/utf8"
)

type wordClass uint8

const (
	wordSpace wordClass = iota
	wordText
	wordPunctuation
)

func (point targetPoint) class() wordClass {
	if point.index == point.line.count() {
		return wordSpace
	}
	base := wordBase(point.cluster())
	switch {
	case unicode.IsSpace(base):
		return wordSpace
	case base == '_' || unicode.IsLetter(base) || unicode.IsNumber(base):
		return wordText
	default:
		return wordPunctuation
	}
}

func wordBase(cluster string) rune {
	for _, r := range cluster {
		if !unicode.Is(unicode.Cf, r) && !unicode.IsMark(r) {
			return r
		}
	}
	base, _ := utf8.DecodeRuneInString(cluster)
	return base
}

func (point targetPoint) runStart() targetPoint {
	class := point.class()
	for point.index > 0 {
		before := targetPoint{point.line, point.index - 1}
		if before.class() != class {
			break
		}
		point = before
	}
	return point
}

func (point targetPoint) runEnd() targetPoint {
	class := point.class()
	for point.index < point.line.count() && point.class() == class {
		point.index++
	}
	return point
}

func (text *targetText) wordMotion(origin targetPoint, req Request, count int) (targetPoint, error) {
	point := origin
	changeWord := req.Motion == MotionWord && req.Operator == OperatorChange && origin.class() != wordSpace
	for step := range count {
		var next targetPoint
		var err error
		switch {
		case req.Motion == MotionBackWord:
			next, err = previousWord(text, point)
		case req.Motion == MotionEndWord || changeWord:
			next, err = endWord(text, point, changeWord && step == 0)
		default:
			next, err = nextWord(text, point, req.Operator != OperatorNone && step == count-1)
		}
		if err != nil {
			return targetPoint{}, err
		}
		if next.offset() == point.offset() && !(changeWord && step == 0) {
			break
		}
		point = next
	}
	return point, nil
}

func nextWord(text *targetText, point targetPoint, stopAtLineEnd bool) (targetPoint, error) {
	if point.class() != wordSpace {
		point = point.runEnd()
	}
	for {
		for point.index < point.line.count() && point.class() == wordSpace {
			point.index++
		}
		if point.index < point.line.count() || stopAtLineEnd || point.line.number == text.LineCount()-1 {
			return point, nil
		}
		line, err := text.line(point.line.number + 1)
		if err != nil {
			return targetPoint{}, err
		}
		point = targetPoint{line, 0}
		if line.count() == 0 {
			return point, nil
		}
	}
}

func previousWord(text *targetText, point targetPoint) (targetPoint, error) {
	for {
		for point.index > 0 {
			point.index--
			if point.class() != wordSpace {
				return point.runStart(), nil
			}
		}
		if point.line.number == 0 {
			return point, nil
		}
		line, err := text.line(point.line.number - 1)
		if err != nil {
			return targetPoint{}, err
		}
		point = line.end()
		if line.count() == 0 {
			return point, nil
		}
	}
}

func endWord(text *targetText, point targetPoint, includeCurrent bool) (targetPoint, error) {
	if !includeCurrent {
		point = point.after()
	}
	for {
		for point.index < point.line.count() && point.class() == wordSpace {
			point.index++
		}
		if point.index < point.line.count() {
			point = point.runEnd()
			point.index--
			return point, nil
		}
		if point.line.number == text.LineCount()-1 {
			return point.character(), nil
		}
		line, err := text.line(point.line.number + 1)
		if err != nil {
			return targetPoint{}, err
		}
		point = targetPoint{line, 0}
	}
}

func wordObject(origin targetPoint, object Object, count int) (Span, error) {
	start := origin.runStart()
	end := start
	switch object {
	case ObjectInnerWord:
		for ; count > 0 && end.index < end.line.count(); count-- {
			end = end.runEnd()
		}
	case ObjectAroundWord:
		start, end = aroundWord(start, count)
	default:
		return Span{}, commandError(UnknownCommand)
	}
	return Span{Start: start.offset(), End: end.offset()}, nil
}

func aroundWord(start targetPoint, count int) (targetPoint, targetPoint) {
	leadingBlank := start.class() == wordSpace
	end := start
	for remaining := count; remaining > 0 && end.index < end.line.count(); remaining-- {
		if end.class() == wordSpace {
			end = end.runEnd()
		}
		end = end.runEnd()
	}
	if leadingBlank {
		return start, end
	}
	tail := end
	for tail.index < tail.line.count() && tail.horizontalSpace() {
		tail.index++
	}
	if tail.index > end.index {
		return start, tail
	}
	for start.index > 0 {
		before := targetPoint{start.line, start.index - 1}
		if !before.horizontalSpace() {
			break
		}
		start = before
	}
	return start, end
}

func (point targetPoint) horizontalSpace() bool {
	base := wordBase(point.cluster())
	return base == '\t' || unicode.Is(unicode.Zs, base)
}
