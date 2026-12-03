package format

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEdits(t *testing.T) {
	for _, tt := range []struct {
		name, old, new string
		want           []Edit
	}{
		{name: "no change", old: "a\n", new: "a\n"},
		{name: "empty"},
		{name: "insert all", new: "你好\n", want: []Edit{{0, 0, "你好\n"}}},
		{name: "delete all", old: "你好\n", want: []Edit{{0, 7, ""}}},
		{name: "CRLF", old: "a\r\nb\r\n", new: "a\nb\n", want: []Edit{{1, 5, "\nb"}}},
		{name: "embedded CR", old: "a\rb\n", new: "ab\n", want: []Edit{{1, 2, ""}}},
		{name: "only CR", old: "\r", new: "\n", want: []Edit{{0, 1, "\n"}}},
		{name: "add final LF", old: "a", new: "a\n", want: []Edit{{1, 1, "\n"}}},
		{name: "delete final LF", old: "a\n", new: "a", want: []Edit{{1, 2, ""}}},
		{name: "add final line", old: "a", new: "a\nb", want: []Edit{{1, 1, "\nb"}}},
		{name: "insert line", old: "a\nc", new: "a\nb\nc", want: []Edit{{2, 2, "b\n"}}},
		{name: "delete line", old: "a\nb\nc", new: "a\nc", want: []Edit{{2, 4, ""}}},
		{name: "shared partial rune prefix", old: "aéb\n", new: "aêb\n", want: []Edit{{1, 3, "ê"}}},
		{name: "shared partial rune suffix", old: "aāb\n", new: "aŁb\n", want: []Edit{{1, 3, "Ł"}}},
		{name: "unchanged line between edits", old: "old\nkeep\nlong old!\n", new: "new\nkeep\nlong new!\n",
			want: []Edit{{0, 3, "new"}, {14, 17, "new"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Edits(tt.old, tt.new)
			if !slices.Equal(got, tt.want) || tt.old == tt.new && got != nil {
				t.Fatalf("Edits(%q, %q) = %+v, want %+v", tt.old, tt.new, got, tt.want)
			}
			checkEdits(t, tt.old, tt.new, got)
		})
	}
}

func FuzzEdits(f *testing.F) {
	f.Add("", "\r\n")
	f.Add("before\nkept\r\nold\n", "after\nkept\r\nnew")
	f.Add("你好\n🙂\n世界", "您好\n🙃\n世界")
	f.Add("a\na\nx\nb\na\ny\na", "a\nb\na\ny\nz")
	f.Add("\x80a\r\n", "\x80a\n\x80")
	f.Fuzz(func(t *testing.T, old, new string) {
		checkEdits(t, old, new, Edits(old, new))
	})
}

func checkEdits(t *testing.T, old, new string, edits []Edit) {
	t.Helper()
	if old == new && edits != nil {
		t.Fatalf("identical input produced edits: %+v", edits)
	}
	valid := utf8.ValidString(old) && utf8.ValidString(new)
	var result strings.Builder
	pos := 0
	for _, edit := range edits {
		if edit.Start < pos || edit.Start > edit.End || edit.End > len(old) {
			t.Fatalf("invalid edit %+v after offset %d in %q", edit, pos, old)
		}
		unchanged := old[pos:edit.Start]
		if valid && (!utf8.ValidString(unchanged) || !utf8.ValidString(old[edit.Start:edit.End]) || !utf8.ValidString(edit.Text)) {
			t.Fatalf("edit splits a UTF-8 rune: %+v in %q", edit, old)
		}
		result.WriteString(unchanged)
		result.WriteString(edit.Text)
		pos = edit.End
	}
	result.WriteString(old[pos:])
	if got := result.String(); got != new {
		t.Fatalf("edits applied to %q yielded %q, want %q", old, got, new)
	}
}

func BenchmarkEdits10000(b *testing.B) {
	var old, new strings.Builder
	for i := range 10_000 {
		line := "untouched content " + strconv.Itoa(i) + "\n"
		old.WriteString(line)
		if i%10 == 0 {
			new.WriteString("formatted content " + strconv.Itoa(i) + "\n")
		} else {
			new.WriteString(line)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := len(Edits(old.String(), new.String())); got != 1000 {
			b.Fatalf("produced %d edits, want 1000", got)
		}
	}
}
