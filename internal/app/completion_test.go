package app

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/lsp"
)

func TestMergeClangdFunctionCompletions(t *testing.T) {
	const indent = "    "
	for _, tc := range []struct {
		name, lang, prefix string
		suffix             string
		raw                lsp.CompletionItem
		want               string
		selStart, selEnd   int
		crowded            bool
	}{
		{
			name: "empty call with clangd text edit", lang: "c", prefix: "d",
			raw: lsp.CompletionItem{
				Label: " df()", FilterText: "df", Kind: int(completion.KindFunction),
				InsertText: "df()", Snippet: true, Replace: &lsp.Range{Start: 4, End: 5},
			},
			want: "df()", selStart: 3, selEnd: 3, crowded: true,
		},
		{
			name: "empty call without text edit", lang: "cpp", prefix: "d",
			raw: lsp.CompletionItem{
				Label: "df", Kind: int(completion.KindFunction), InsertText: "df()", Snippet: true,
			},
			want: "df()", selStart: 3, selEnd: 3,
		},
		{
			name: "first parameter with clangd text edit", lang: "c", prefix: "ad",
			raw: lsp.CompletionItem{
				Label: " add(int a, int b)", FilterText: "add", Kind: int(completion.KindFunction),
				InsertText: "add(${1:int a}, ${2:int b})", Snippet: true, Replace: &lsp.Range{Start: 4, End: 6},
			},
			want: "add(int a, int b)", selStart: 4, selEnd: 9,
		},
		{
			name: "explicit final stop", lang: "c", prefix: "d",
			raw: lsp.CompletionItem{
				Label: "df", Kind: int(completion.KindFunction), InsertText: "df()$0", Snippet: true,
			},
			want: "df()", selStart: 4, selEnd: 4,
		},
		{
			name: "empty call in another language", lang: "go", prefix: "d",
			raw: lsp.CompletionItem{
				Label: "df", Kind: int(completion.KindFunction), InsertText: "df()", Snippet: true,
			},
			want: "df()", selStart: 4, selEnd: 4,
		},
		{
			name: "cold clangd text completion", lang: "c", prefix: "d",
			raw:  lsp.CompletionItem{Label: " df", FilterText: "df", Kind: int(completion.KindText), InsertText: "df"},
			want: "df", selStart: 2, selEnd: 2,
		},
		{
			name: "existing parentheses", lang: "c", prefix: "d", suffix: "()",
			raw:  lsp.CompletionItem{Label: " df()", FilterText: "df", Kind: int(completion.KindFunction), InsertText: "df", Snippet: true},
			want: "df()", selStart: 2, selEnd: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := indent + tc.prefix + tc.suffix + "\n"
			req := editor.CompletionRequest{Offset: len(indent) + len(tc.prefix), Prefix: tc.prefix}
			var builtin []completion.Item
			if tc.crowded {
				builtin = buildBuiltinCompletions("c", tc.prefix, nil, "")
				for i := range completionLimit {
					label := "denseKeyword" + strconv.Itoa(i)
					builtin = append(builtin, completion.Item{Label: label, Kind: completion.KindKeyword, Source: completion.FromKeyword})
				}
			}
			start, items, _ := mergeCompletions(tc.lang, text, req, []lsp.CompletionItem{tc.raw}, builtin, completionLimit)
			if count := min(completionLimit, 1+len(builtin)); start != len(indent) || len(items) != count {
				t.Fatalf("replacement start=%d, item count=%d, want %d and %d", start, len(items), len(indent), count)
			}
			item := items[0]
			if item.Label != tc.raw.Label || (item.Snippet != nil) != tc.raw.Snippet || item.FilterText != tc.raw.FilterText {
				t.Fatalf("first item = %+v, want %q with snippet=%t and filterText=%q", item, tc.raw.Label, tc.raw.Snippet, tc.raw.FilterText)
			}
			st := &editor.State{Buffer: editor.NewBuffer(text)}
			st.Select(req.Offset, req.Offset)
			st.ShowCompletions(start, []editor.Completion{item})
			st.Run(editor.Tab)
			if got, want := st.Buffer.Snapshot().String(), indent+tc.want+"\n"; got != want {
				t.Fatalf("inserted text = %q, want %q", got, want)
			}
			if selection := st.Selection(); selection.Anchor != len(indent)+tc.selStart || selection.Head != len(indent)+tc.selEnd {
				t.Fatalf("selection = %+v, want [%d,%d]", selection, len(indent)+tc.selStart, len(indent)+tc.selEnd)
			}
		})
	}
}

func TestMergeCompletionFilterKeepsMatchingReplacement(t *testing.T) {
	const text = "p::nam"
	req := editor.CompletionRequest{Offset: len(text), Prefix: "nam"}
	raw := []lsp.CompletionItem{
		{Label: "name", FilterText: "else", InsertText: "else", Replace: &lsp.Range{Start: 0, End: 6}},
		{Label: "name", FilterText: "name", InsertText: "name", Replace: &lsp.Range{Start: 3, End: 6}},
	}
	start, items, _ := mergeCompletions("cpp", text, req, raw, nil, completionLimit)
	if start != 3 || len(items) != 1 || items[0].Insert != "name" {
		t.Fatalf("replacement start=%d, items=%+v, want name replacing the prefix", start, items)
	}
}
