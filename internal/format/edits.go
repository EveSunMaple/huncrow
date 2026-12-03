package format

import (
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/gitx"
)

// Edit replaces the UTF-8 byte range [Start, End) in the original text.
type Edit struct {
	Start, End int
	Text       string
}

// Edits returns ascending, non-overlapping edits that turn old into new,
// preserving unchanged lines when possible. Identical input produces nil.
func Edits(old, new string) []Edit {
	if old == new {
		return nil
	}
	hunks := gitx.LineChanges(old, new)
	if len(hunks) > 0 {
		oldOffsets, newOffsets := lineOffsets(old), lineOffsets(new)
		edits := make([]Edit, 0, len(hunks))
		for _, h := range hunks {
			start, end := oldOffsets[h.BaseStart], oldOffsets[h.BaseStart+h.BaseCount]
			replacement := new[newOffsets[h.Start]:newOffsets[h.Start+h.Count]]
			edits = append(edits, narrowEdit(old[start:end], replacement, start))
		}
		if editsMatch(old, new, edits) {
			return edits
		}
	}
	// LineChanges ignores CR characters and the final line terminator.
	return []Edit{narrowEdit(old, new, 0)}
}

func lineOffsets(text string) []int {
	offsets := make([]int, 1, strings.Count(text, "\n")+2)
	for i := 0; i+1 < len(text); i++ {
		if text[i] == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	if text != "" {
		offsets = append(offsets, len(text))
	}
	return offsets
}

// narrowEdit keeps the common prefix and suffix at UTF-8 boundaries.
func narrowEdit(old, new string, offset int) Edit {
	start := 0
	for start < min(len(old), len(new)) && old[start] == new[start] {
		start++
	}
	for start > 0 && (!runeBoundary(old, start) || !runeBoundary(new, start)) {
		start--
	}
	oldEnd, newEnd := len(old), len(new)
	for oldEnd > start && newEnd > start && old[oldEnd-1] == new[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for !runeBoundary(old, oldEnd) || !runeBoundary(new, newEnd) {
		oldEnd++
		newEnd++
	}
	return Edit{Start: offset + start, End: offset + oldEnd, Text: new[start:newEnd]}
}

func runeBoundary(text string, i int) bool {
	return i == 0 || i == len(text) || utf8.RuneStart(text[i])
}

func editsMatch(old, new string, edits []Edit) bool {
	pos := 0
	for _, edit := range edits {
		var ok bool
		if new, ok = strings.CutPrefix(new, old[pos:edit.Start]); !ok {
			return false
		}
		if new, ok = strings.CutPrefix(new, edit.Text); !ok {
			return false
		}
		pos = edit.End
	}
	return old[pos:] == new
}
