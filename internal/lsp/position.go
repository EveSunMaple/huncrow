package lsp

import (
	"strings"
	"unicode/utf8"
)

// Position is a zero-based LSP line and character offset.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// PosEncoding determines the units of Position.Character. The default is UTF-16.
type PosEncoding string

const (
	PositionUTF8  PosEncoding = "utf-8"
	PositionUTF16 PosEncoding = "utf-16"
	PositionUTF32 PosEncoding = "utf-32"
)

// OffsetToPosition converts a byte offset to an LSP position, rounding down
// within a rune or CRLF and clamping to the document bounds.
func OffsetToPosition(text string, offset int, enc PosEncoding) Position {
	offset = max(0, min(offset, len(text)))
	var position Position
	for i := 0; i < offset; {
		if text[i] == '\r' || text[i] == '\n' {
			end := lineBreakEnd(text, i)
			if end > offset {
				break
			}
			position = Position{Line: position.Line + 1}
			i = end
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if i+size > offset {
			break
		}
		position.Character += positionUnits(r, size, enc)
		i += size
	}
	return position
}

// PositionToOffset converts an LSP position to a byte offset, rounding down
// within a rune and clamping the character to the line bounds.
func PositionToOffset(text string, p Position, enc PosEncoding) int {
	offset, _ := positionToOffset(text, p, enc)
	return offset
}

// positionToOffset also reports whether the position is usable: it is not
// negative and does not split a character. As the LSP specification asks, a
// character past the end of its line means the line end, and a line past
// the last one means the end of the text; both are clamped and still valid.
func positionToOffset(text string, p Position, enc PosEncoding) (int, bool) {
	valid := p.Line >= 0 && p.Character >= 0
	start := 0
	for line := 0; line < p.Line; line++ {
		index := strings.IndexAny(text[start:], "\r\n")
		if index < 0 {
			return len(text), valid
		}
		start = lineBreakEnd(text, start+index)
	}
	remaining := p.Character
	for start < len(text) && remaining > 0 && text[start] != '\r' && text[start] != '\n' {
		r, size := utf8.DecodeRuneInString(text[start:])
		remaining -= positionUnits(r, size, enc)
		if remaining < 0 {
			break
		}
		start += size
	}
	return start, valid && remaining >= 0
}

func lineBreakEnd(text string, start int) int {
	if text[start] == '\r' && start+1 < len(text) && text[start+1] == '\n' {
		return start + 2
	}
	return start + 1
}

func positionUnits(r rune, size int, enc PosEncoding) int {
	switch enc {
	case PositionUTF8:
		return size
	case PositionUTF32:
		return 1
	default:
		if r > '\uFFFF' {
			return 2
		}
		return 1
	}
}

type protocolRange struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

func (r protocolRange) offsets(text string, enc PosEncoding) Range {
	start := PositionToOffset(text, r.Start, enc)
	end := PositionToOffset(text, r.End, enc)
	return Range{Start: start, End: max(start, end)}
}
