package app

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/icons"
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

func TestCompletionFollowAction(t *testing.T) {
	defaultWord := editorWordRuneFunc(nil)
	dollarWord := editorWordRuneFunc(&editor.Language{Name: "PHP", WordChars: "$"})

	tests := []struct {
		name       string
		text       string
		caret      int
		anchor     int
		wordStart  int // Defaults to anchor.
		menuPrefix string
		triggered  bool
		isWord     func(rune) bool
		wantAction completionFollow
		wantPrefix string
	}{
		{
			name:       "prefix deleted completely closes",
			text:       "",
			caret:      0,
			anchor:     0,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "prefix deleted completely after indent closes",
			text:       "  ",
			caret:      2,
			anchor:     2,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "one character deleted refreshes",
			text:       "d",
			caret:      1,
			anchor:     0,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followRefresh,
			wantPrefix: "d",
		},
		{
			name:       "prefix unchanged keeps",
			text:       "de",
			caret:      2,
			anchor:     0,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followKeep,
			wantPrefix: "de",
		},
		{
			name:       "dot trigger with empty prefix keeps",
			text:       "fmt.",
			caret:      4,
			anchor:     4,
			menuPrefix: "",
			triggered:  true,
			isWord:     defaultWord,
			wantAction: followKeep,
			wantPrefix: "",
		},
		{
			name:       "dot trigger after deleting typed suffix refreshes",
			text:       "fmt.",
			caret:      4,
			anchor:     4,
			menuPrefix: "Pr",
			triggered:  true,
			isWord:     defaultWord,
			wantAction: followRefresh,
			wantPrefix: "",
		},
		{
			name:       "dot deleted caret before anchor closes",
			text:       "fmt",
			caret:      3,
			anchor:     4,
			menuPrefix: "",
			triggered:  true,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "space in prefix closes",
			text:       "de f",
			caret:      4,
			anchor:     0,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "space in prefix closes even when menuPrefix matches",
			text:       "de f",
			caret:      4,
			anchor:     0,
			menuPrefix: "de f",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "dollar word char keeps unchanged",
			text:       "$foo",
			caret:      4,
			anchor:     0,
			menuPrefix: "$foo",
			triggered:  false,
			isWord:     dollarWord,
			wantAction: followKeep,
			wantPrefix: "$foo",
		},
		{
			name:       "dollar word char refreshes on backspace",
			text:       "$fo",
			caret:      3,
			anchor:     0,
			menuPrefix: "$foo",
			triggered:  false,
			isWord:     dollarWord,
			wantAction: followRefresh,
			wantPrefix: "$fo",
		},
		{
			name:       "dollar in language without dollar word char closes",
			text:       "$fo",
			caret:      3,
			anchor:     0,
			menuPrefix: "$foo",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "utf8 prefix before anchor refreshes cleanly",
			text:       "消息 := d",
			caret:      len("消息 := d"),
			anchor:     len("消息 := "),
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followRefresh,
			wantPrefix: "d",
		},
		{
			name:       "caret past text length closes safely",
			text:       "d",
			caret:      5,
			anchor:     0,
			menuPrefix: "de",
			triggered:  false,
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
		{
			name:       "server-pulled anchor before the word keeps",
			text:       "-web",
			caret:      4,
			anchor:     0,
			wordStart:  1,
			menuPrefix: "-web",
			isWord:     defaultWord,
			wantAction: followKeep,
			wantPrefix: "-web",
		},
		{
			name:       "server-pulled anchor refreshes with the word only",
			text:       "-w",
			caret:      2,
			anchor:     0,
			wordStart:  1,
			menuPrefix: "-web",
			isWord:     defaultWord,
			wantAction: followRefresh,
			wantPrefix: "w",
		},
		{
			name:       "server-pulled anchor closes when the word is gone",
			text:       "-",
			caret:      1,
			anchor:     0,
			wordStart:  1,
			menuPrefix: "-web",
			isWord:     defaultWord,
			wantAction: followClose,
			wantPrefix: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAction, gotPrefix := completionFollowAction(tc.text, tc.caret, tc.anchor, max(tc.anchor, tc.wordStart), tc.menuPrefix, tc.triggered, tc.isWord)
			if gotAction != tc.wantAction || gotPrefix != tc.wantPrefix {
				t.Errorf("completionFollowAction(%q, %d, %d, %q, %v) = (%v, %q), want (%v, %q)",
					tc.text, tc.caret, tc.anchor, tc.menuPrefix, tc.triggered, gotAction, gotPrefix, tc.wantAction, tc.wantPrefix)
			}
		})
	}
}

func TestCompletionMetaKeySeparatesLSPAndSnippets(t *testing.T) {
	const text = "func"
	req := editor.CompletionRequest{Offset: len(text), Prefix: "func", Explicit: true}

	lspRaw := []lsp.CompletionItem{
		{Label: "func", Detail: "", Kind: int(completion.KindKeyword), InsertText: "func"},
		{Label: "funcInterface", Detail: "interface", Kind: int(completion.KindInterface), InsertText: "funcInterface"},
	}
	builtin := []completion.Item{
		{
			Label:   "func",
			Detail:  "User Func",
			Kind:    completion.KindSnippet,
			Insert:  "func ${1:name}() {\n\t$0\n}",
			Snippet: true,
			Source:  completion.FromUserSnippet,
		},
		{
			Label:   "func",
			Detail:  "func declaration",
			Kind:    completion.KindSnippet,
			Insert:  "func ${1:name}($2) $3 {\n\t$0\n}",
			Snippet: true,
			Source:  completion.FromSnippet,
		},
	}

	_, items, meta := mergeCompletions("go", text, req, lspRaw, builtin, completionLimit)

	var foundLSP, foundUserSnip, foundBuiltinSnip, foundInterface bool
	for _, it := range items {
		m, ok := meta[completionMetaKeyFor(it)]
		if !ok {
			t.Fatalf("missing completion metadata for item %+v", it)
		}
		resolvedKind := resolveCompletionKind(it, meta)
		icon := completionKindIcon(resolvedKind)
		switch {
		case it.Label == "func" && m.source == completion.FromLSP:
			foundLSP = true
			if resolvedKind != completion.KindKeyword || icon != icons.KindKeyword {
				t.Fatalf("LSP 'func' kind=%v icon=%p, want KindKeyword / icons.KindKeyword", resolvedKind, icon)
			}
		case it.Label == "func" && m.source == completion.FromUserSnippet:
			foundUserSnip = true
			if it.Detail != "User Func" || resolvedKind != completion.KindSnippet || icon != icons.KindSnippet {
				t.Fatalf("user snippet 'func' detail=%q kind=%v icon=%p, want User Func / KindSnippet / icons.KindSnippet", it.Detail, resolvedKind, icon)
			}
		case it.Label == "func" && m.source == completion.FromSnippet:
			foundBuiltinSnip = true
			if it.Detail != "func declaration" || resolvedKind != completion.KindSnippet || icon != icons.KindSnippet {
				t.Fatalf("built-in snippet 'func' detail=%q kind=%v icon=%p, want func declaration / KindSnippet / icons.KindSnippet", it.Detail, resolvedKind, icon)
			}
		case it.Label == "funcInterface":
			foundInterface = true
			if resolvedKind != completion.KindInterface || icon != icons.KindInterface {
				t.Fatalf("LSP interface kind=%v icon=%p, want KindInterface / icons.KindInterface", resolvedKind, icon)
			}
		}
	}
	if !foundLSP || !foundUserSnip || !foundBuiltinSnip || !foundInterface {
		t.Fatalf("missing expected completion items: lsp=%t userSnip=%t builtinSnip=%t iface=%t (items=%+v)",
			foundLSP, foundUserSnip, foundBuiltinSnip, foundInterface, items)
	}

	// Even when an LSP keyword and a user snippet happen to share the exact same Label and Detail,
	// metadata keys still separate them by editor.CompletionKind so icons stay distinct.
	sameDetailLSP := []lsp.CompletionItem{
		{Label: "func", Detail: "func", Kind: int(completion.KindKeyword), InsertText: "func"},
	}
	sameDetailSnip := []completion.Item{
		{Label: "func", Detail: "func", Kind: completion.KindSnippet, Insert: "func $1() {}", Snippet: true, Source: completion.FromUserSnippet},
	}
	_, sameItems, sameMeta := mergeCompletions("go", text, req, sameDetailLSP, sameDetailSnip, completionLimit)
	if len(sameItems) != 2 {
		t.Fatalf("same Label+Detail LSP & user snippet items = %+v, want 2 items", sameItems)
	}
	if got := completionKindIcon(resolveCompletionKind(sameItems[0], sameMeta)); got != icons.KindKeyword {
		t.Fatalf("first item (LSP keyword) icon = %p, want icons.KindKeyword", got)
	}
	if got := completionKindIcon(resolveCompletionKind(sameItems[1], sameMeta)); got != icons.KindSnippet {
		t.Fatalf("second item (user snippet) icon = %p, want icons.KindSnippet", got)
	}
}
