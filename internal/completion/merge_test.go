package completion

import (
	"slices"
	"testing"
)

func TestMergeSourcePriority(t *testing.T) {
	lsp := []Item{
		{Label: "open", Detail: "server first", SortText: "z"},
		{Label: "open", Detail: "server second", SortText: "a"},
	}
	builtin := []Item{
		{Label: "open", Source: FromSnippet},
		{Label: "while", Source: FromWord},
		{Label: "while", Source: FromKeyword},
		{Label: "while", Source: FromSnippet, Detail: "snippet first", Snippet: true},
		{Label: "while", Source: FromSnippet, Detail: "snippet second"},
		{Label: "return", Source: FromWord},
		{Label: "return", Source: FromKeyword, Detail: "keyword first"},
		{Label: "return", Source: FromKeyword, Detail: "keyword second"},
		{Label: "token", Source: FromWord, Detail: "word first"},
		{Label: "token", Source: FromWord, Detail: "word second"},
	}
	originalLSP, originalBuiltin := slices.Clone(lsp), slices.Clone(builtin)
	want := []Item{lsp[0], builtin[8], builtin[3], builtin[6]}
	want[0].Source = FromLSP
	got := Merge("", lsp, builtin, 10)
	if !slices.Equal(got, want) {
		t.Fatalf("Merge = %#v, want %#v", got, want)
	}
	got[0].Label = "edited"
	got[1].Label = "edited"
	if !slices.Equal(lsp, originalLSP) || !slices.Equal(builtin, originalBuiltin) {
		t.Fatal("Merge modified an input or returned an alias of one")
	}
}

func TestMergeRanking(t *testing.T) {
	lsp := []Item{
		{Label: "goLast", SortText: "z"},
		{Label: "goStableB", SortText: "a"},
		{Label: "goStableA", SortText: "a"},
		{Label: "goDefault"},
		{Label: "GoFold"},
		{Label: "GiantOak"},
		{Label: "dog"},
	}
	builtin := []Item{
		{Label: "goé", Source: FromWord},
		{Label: "go漢", Source: FromSnippet},
		{Label: "goal", Source: FromKeyword},
		{Label: "goa", Source: FromWord},
		{Label: "Go", Source: FromKeyword},
		{Label: "gallop", Source: FromWord},
		{Label: "go", Source: FromKeyword},
	}
	want := []string{
		"goStableB", "goStableA", "goDefault", "goLast", "go", "goa", "goé", "go漢", "goal",
		"GoFold", "Go", "GiantOak", "gallop",
	}
	for _, n := range []int{len(want) + 10, 5, 0, -1} {
		got := itemLabels(Merge("go", lsp, builtin, n))
		expected := want[:min(max(n, 0), len(want))]
		if !slices.Equal(got, expected) {
			t.Fatalf("Merge with n=%d = %v, want %v", n, got, expected)
		}
	}
	if got := Merge("zzz", lsp, builtin, 10); len(got) != 0 {
		t.Fatalf("Merge with no match = %v", got)
	}
}

func TestMergeUserSnippetPriority(t *testing.T) {
	lsp := []Item{{Label: "fserver"}, {Label: "fshared", Detail: "server"}}
	items := []Item{
		{Label: "f", Source: FromKeyword},
		{Label: "fa", Source: FromSnippet},
		{Label: "ff", Source: FromWord},
		{Label: "fcustom", Source: FromSnippet},
		{Label: "fcustom", Source: FromUserSnippet, Detail: "project"},
		{Label: "fcustom", Source: FromUserSnippet, Detail: "user"},
		{Label: "fshared", Source: FromUserSnippet},
		{Label: "Ffolded", Source: FromUserSnippet},
	}
	got := Merge("f", lsp, items, 20)
	want := []string{"fserver", "fshared", "fcustom", "f", "fa", "ff", "Ffolded"}
	if !slices.Equal(itemLabels(got), want) {
		t.Fatalf("Merge = %v, want %v", itemLabels(got), want)
	}
	if got[1].Detail != "server" || got[2].Detail != "project" {
		t.Errorf("same-label winners = %v, %v", got[1], got[2])
	}
}

func TestMatchQuality(t *testing.T) {
	for _, tt := range []struct {
		label  string
		prefix string
		want   int
	}{
		{"κόσμος", "κό", exactPrefixMatch},
		{"Key", "ke", foldedPrefixMatch},
		{"Key", "KE", foldedPrefixMatch},
		{"Σίσυφος", "σίσ", foldedPrefixMatch},
		{"ſearch", "Se", foldedPrefixMatch},
		{"Maße", "mse", 0},
		{"ConfigureΣerver", "cςe", subsequenceMatch},
		{"GoTool", "gtol", subsequenceMatch},
		{"GoTool", "lg", 0},
		{"go", "goto", 0},
		{"", "go", 0},
		{"", "", exactPrefixMatch},
	} {
		if got := MatchQuality(tt.label, tt.prefix); got != tt.want {
			t.Errorf("MatchQuality(%q, %q) = %d, want %d", tt.label, tt.prefix, got, tt.want)
		}
	}
}

func itemLabels(items []Item) []string {
	labels := make([]string, len(items))
	for i := range items {
		labels[i] = items[i].Label
	}
	return labels
}
