package vim

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

type memoryText string

var _ Text = memoryText("")

func (m memoryText) Version() uint64             { return 9 }
func (m memoryText) Len() int                    { return len(m) }
func (m memoryText) LineCount() int              { return m.LineOf(len(m)) + 1 }
func (m memoryText) LineOf(offset int) int       { return strings.Count(string(m[:offset]), "\n") }
func (m memoryText) Slice(start, end int) string { return string(m[start:end]) }
func (m memoryText) LineStart(line int) int {
	start := 0
	for range line {
		start += strings.IndexByte(string(m[start:]), '\n') + 1
	}
	return start
}

func (m memoryText) LineEnd(line int) int {
	start := m.LineStart(line)
	end := strings.IndexByte(string(m[start:]), '\n')
	if end < 0 {
		return len(m)
	}
	return start + end
}

func TestVimTextBoundaries(t *testing.T) {
	frame := Frame{
		Text:           memoryText("ae\u0301界한日👨‍👩‍👧‍👦z\n\nASCII"),
		Primary:        Selection{Anchor: 7, Head: 1},
		SelectionCount: 1,
		ReadOnly:       true,
	}
	if frame.Text.Version() != 9 || frame.Text.Len() != 46 || frame.Text.LineCount() != 3 || frame.Primary.Anchor <= frame.Primary.Head {
		t.Fatalf("text frame = %+v", frame)
	}
	for line, tc := range []struct {
		span       Span
		boundaries []int
	}{
		{Span{0, 39}, []int{0, 1, 4, 7, 10, 13, 38, 39}},
		{Span{40, 40}, []int{0}},
		{Span{41, 46}, []int{0, 1, 2, 3, 4, 5}},
	} {
		start, end := frame.Text.LineStart(line), frame.Text.LineEnd(line)
		if (Span{start, end}) != tc.span || frame.Text.LineOf(end) != line {
			t.Fatalf("line %d: [%d, %d), end maps to %d, want %+v", line, start, end, frame.Text.LineOf(end), tc.span)
		}
		text := frame.Text.Slice(start, end)
		got, err := graphemeBoundaries(text)
		if err != nil || !slices.Equal(got, tc.boundaries) {
			t.Fatalf("line %q = %v, %v, want %v", text, got, err, tc.boundaries)
		}
		for i := 1; i < len(got); i++ {
			if !utf8.ValidString(frame.Text.Slice(start+got[i-1], start+got[i])) {
				t.Errorf("line %d has invalid UTF-8 between offsets %d and %d", line, got[i-1], got[i])
			}
		}
	}
	if _, err := graphemeBoundaries("a\xff"); err == nil {
		t.Error("invalid UTF-8 was accepted")
	}
}
