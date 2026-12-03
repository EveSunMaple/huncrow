package vim

import (
	"context"
	"fmt"
	"sort"
	"unicode/utf8"
)

// targetText keeps only the most recently read line. Points retain the line
// they came from, so scanning across lines needs no whole-document copy.
type targetText struct {
	Text
	ctx  context.Context
	last *targetLine
}

func (text *targetText) line(number int) (*targetLine, error) {
	if err := text.ctx.Err(); err != nil {
		return nil, err
	}
	if text.last != nil && text.last.number == number {
		return text.last, nil
	}
	start, end := text.LineStart(number), text.LineEnd(number)
	content := text.Slice(start, end)
	if err := text.ctx.Err(); err != nil {
		return nil, err
	}
	bounds, err := graphemeBoundaries(content)
	if err != nil {
		return nil, fmt.Errorf("segment Vim line %d: %w", number, err)
	}
	if err := text.ctx.Err(); err != nil {
		return nil, err
	}
	line := &targetLine{number: number, start: start, content: content, bounds: bounds}
	text.last = line
	return line, nil
}

func (text *targetText) point(offset int) (targetPoint, error) {
	if err := text.ctx.Err(); err != nil {
		return targetPoint{}, err
	}
	offset = min(max(offset, 0), text.Len())
	line, err := text.line(text.LineOf(offset))
	if err != nil {
		return targetPoint{}, err
	}
	index := sort.Search(len(line.bounds), func(i int) bool {
		return line.start+line.bounds[i] > offset
	}) - 1
	return targetPoint{line, index}, nil
}

func (text *targetText) lineSpan(first, last int) Span {
	end := text.Len()
	if last+1 < text.LineCount() {
		end = text.LineStart(last + 1)
	}
	return Span{Start: text.LineStart(first), End: end}
}

type targetLine struct {
	number  int
	start   int
	content string
	bounds  []int
}

func (line *targetLine) count() int { return len(line.bounds) - 1 }

func (line *targetLine) end() targetPoint { return targetPoint{line, line.count()} }

func (line *targetLine) firstNonBlank() targetPoint {
	return (targetPoint{line, 0}).skipIndent()
}

func (point targetPoint) skipIndent() targetPoint {
	for point.index < point.line.count() {
		base := point.cluster()[0]
		if base != ' ' && base != '\t' {
			break
		}
		point.index++
	}
	return point
}

// A point can also represent the insertion boundary just after the last
// grapheme. An empty line has one point that serves as both cursor and boundary.
type targetPoint struct {
	line  *targetLine
	index int
}

func (point targetPoint) offset() int {
	return point.line.start + point.line.bounds[point.index]
}

func (point targetPoint) character() targetPoint {
	point.index = min(point.index, max(0, point.line.count()-1))
	return point
}

func (point targetPoint) after() targetPoint {
	point.index = min(point.index+1, point.line.count())
	return point
}

func (point targetPoint) cluster() string {
	return point.line.content[point.line.bounds[point.index]:point.line.bounds[point.index+1]]
}

// Pair motions only need the graphemes at their endpoints. Keep both snapshot
// reads and segmentation bounded, even when an endpoint is on a very long line.
func (text *targetText) pairEndpoint(offset int, normal bool) (rangeEndpoint, error) {
	if err := text.ctx.Err(); err != nil {
		return rangeEndpoint{}, err
	}
	offset = min(max(offset, 0), text.Len())
	line := text.LineOf(offset)
	limits := Span{text.LineStart(line), text.LineEnd(line)}
	if offset == limits.End {
		if !normal || limits.Start == limits.End {
			return rangeEndpoint{Span: Span{offset, offset}, line: line}, nil
		}
		offset--
	}
	span, err := text.pairGrapheme(limits, offset)
	if err != nil {
		return rangeEndpoint{}, fmt.Errorf("resolve Vim grapheme on line %d: %w", line, err)
	}
	return rangeEndpoint{Span: span, line: line}, nil
}

func (text *targetText) pairGrapheme(line Span, offset int) (Span, error) {
	start, err := text.graphemeCheckpoint(line.Start, offset)
	if err != nil {
		return Span{}, err
	}
	previous, prefix := start, ""
	for start < line.End {
		stop := start + min(pairScanChunk, line.End-start)
		block, err := text.pairSlice(start, stop)
		if err != nil {
			return Span{}, err
		}
		if stop < line.End {
			block = completeRunes(block)
		}
		window := prefix + block
		bounds, err := text.segmentWindow(window)
		if err != nil {
			return Span{}, err
		}
		next := start + len(block)
		for _, bound := range bounds[1:] {
			if bound < len(prefix) || (bound == len(window) && next != line.End) {
				continue
			}
			at := start + bound - len(prefix)
			if at > offset {
				return Span{previous, at}, nil
			}
			previous = at
		}
		prefix, err = text.graphemeResume(window)
		if err != nil {
			return Span{}, err
		}
		start = next
	}
	return Span{}, fmt.Errorf("missing grapheme at byte %d", offset)
}

func (text *targetText) graphemeCheckpoint(lineStart, offset int) (int, error) {
	start := max(lineStart, offset-pairScanChunk/2)
	if start == lineStart {
		return start, nil
	}
	block, err := text.pairSlice(start, offset+1)
	if err != nil {
		return 0, err
	}
	// Consecutive ASCII runes inside a logical line always break and
	// reset the grapheme context. The LF separator is outside this slice.
	for i := len(block) - 1; i > 0; i-- {
		if block[i] < utf8.RuneSelf && block[i-1] < utf8.RuneSelf {
			return start + i, nil
		}
	}
	return lineStart, nil
}

func completeRunes(block string) string {
	last := len(block) - 1
	for last > 0 && !utf8.RuneStart(block[last]) {
		last--
	}
	if !utf8.FullRuneInString(block[last:]) {
		return block[:last]
	}
	return block
}

func (text *targetText) pairSlice(start, end int) (string, error) {
	if err := text.ctx.Err(); err != nil {
		return "", err
	}
	block := text.Slice(start, end)
	return block, text.ctx.Err()
}

func (text *targetText) segmentWindow(window string) ([]int, error) {
	if err := text.ctx.Err(); err != nil {
		return nil, err
	}
	bounds, err := graphemeBoundaries(window)
	if err != nil {
		return nil, err
	}
	return bounds, text.ctx.Err()
}

// Keep the last actual rune for the pairwise rules. The probes recover the
// earlier context for the three rules that can look farther back: flags,
// emoji ZWJ sequences and Indic conjuncts (GB12/13, GB11, GB9c).
func (text *targetText) graphemeResume(window string) (string, error) {
	_, width := utf8.DecodeLastRuneInString(window)
	history := window[:len(window)-width]
	last := window[len(history):]
	r, _ := utf8.DecodeLastRuneInString(history)
	if history == "" || last[0] < utf8.RuneSelf || r < utf8.RuneSelf {
		return last, nil
	}
	switch {
	case r >= '🇦' && r <= '🇿':
		return text.probeGraphemeContext(history, last, graphemeProbe{next: "🇦", resume: "🇦"})
	case r == '\u200d':
		prefix, err := text.probeGraphemeContext(history, last, graphemeProbe{next: "👩", resume: "👩\u200d"})
		if err != nil || prefix != last {
			return prefix, err
		}
	}
	for _, probe := range []graphemeProbe{
		{"\u200d", "👩", "👩"},
		{"\u093c", "क", "क्"},
		{"\u094d", "क", "क"},
	} {
		prefix, err := text.probeGraphemeContext(history, last, probe)
		if err != nil || prefix != last {
			return prefix, err
		}
	}
	return last, nil
}

type graphemeProbe struct{ bridge, next, resume string }

func (text *targetText) probeGraphemeContext(history, last string, probe graphemeProbe) (string, error) {
	bounds, err := text.segmentWindow(history + probe.bridge + probe.next)
	if err != nil {
		return "", err
	}
	cut := len(history) + len(probe.bridge)
	if bounds[sort.SearchInts(bounds, cut)] != cut {
		return probe.resume + last, nil
	}
	return last, nil
}
