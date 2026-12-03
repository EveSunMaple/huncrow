package snippets

import (
	"cmp"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/lsp"
)

func TestLanguagesCoverCatalogs(t *testing.T) {
	languages := Languages()
	if !slices.IsSortedFunc(languages, func(a, b Language) int { return cmp.Compare(a.Name, b.Name) }) {
		t.Fatal("Languages must be sorted by name")
	}
	byID := make(map[string]string, len(languages))
	for _, language := range languages {
		if language.Name == "" || byID[language.ID] != "" {
			t.Errorf("missing or duplicate language: %+v", language)
		}
		byID[language.ID] = language.Name
	}
	known := completion.Languages()
	for _, server := range lsp.Builtin() {
		known = append(known, server.Languages...)
	}
	for _, preset := range lsp.Presets("") {
		known = append(known, preset.Languages...)
	}
	for _, id := range known {
		if byID[id] == "" {
			t.Errorf("missing language %q", id)
		}
	}
	first := languages[0]
	languages[0] = Language{}
	if Languages()[0] != first {
		t.Error("Languages returned mutable shared state")
	}
}

func TestSnippetLanguageForPath(t *testing.T) {
	for path, want := range map[string]string{
		"main.go": "go", "app.TSX": "typescriptreact", "app.jsx": "javascriptreact", "types.h": "c", "types.hpp": "cpp",
		"script.sh": "shellscript", ".bashrc": "shellscript", "theme.scss": "scss", "theme.less": "less",
		"Dockerfile": "dockerfile", "Containerfile": "dockerfile", "Makefile": "makefile", "GNUmakefile": "makefile",
		"entry.ets": "arkts", "page.astro": "astro", "Foo.m": "objective-c", "Foo.mm": "objective-cpp", "notes.txt": "plaintext",
		"view.xslt": "xsl", "my-template.code-snippets": "snippets",
		"Gemfile": "ruby", "analysis.R": "r", "file.unknown": "", "no-extension": "",
	} {
		if got := LanguageForPath(filepath.Join("test", "nested", path)); got != want {
			t.Errorf("LanguageForPath(%q) = %q, want %q", path, got, want)
		}
	}
}
