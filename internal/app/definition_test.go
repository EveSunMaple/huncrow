package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/lsp"
)

func TestSameFileDefinition(t *testing.T) {
	keyword := func(word string) bool { return completion.IsKeyword("c", word) }
	for _, tc := range []struct {
		name, source, symbol string
	}{
		{"definition before use", "int @df() {\n}\nint main() { d^f(); }", "df"},
		{"definition after use", "int main() { ^df(); }\nint @df() {\n}", "df"},
		{"prototype before definition", "int df(); // declaration\nint main() { df^(); }\nint @df()\n{\n}", "df"},
		{"variable after use", "int main() { return len^gth; }\nint @length = 0;", "length"},
		{"typedef variable", "consume(va^lue);\nValue @value = 0;", "value"},
		{"pointer parameter", "consume(va^lue);\nvoid test(char const * @value) {}", "value"},
		{"tagged pointer", "consume(va^lue);\nstruct Value * @value = NULL;", "value"},
		{"array parameter", "int main(int argc, char * @argv[]) {\n    f(ar^gv);\n}", "argv"},
		{"ordinary calls", "return df()\nelse df()\n*p * df()\nint x = ns::df()\nobj.df()\nint @df() {\n}\n^df();", "df"},
		{"qualified definition", "return Foo::^df()\nx = ns::df()\nFoo::df()\nint Foo::@df() {\n}", "df"},
		{"nested qualified definition", "ns::Foo::^df();\nint ns::Foo :: @df() {\n}", "df"},
		{"whole word fallback", "_df df_helper df2 好df\n@df;\n^df;", "df"},
		{"keyword", "int a;\n^int b;", "int"},
		{"at definition", "int d^f() {\n}\nint main() { df(); }", "df"},
		{"at first fallback", "d^f;\ndf;", "df"},
		{"inside comment", "int df() {\n}\n/* ^df */", "df"},
		{"inside literal", `int df() {} puts("escaped \" ^df");`, "df"},
		{"comment and literal matches", "// int df() {}\r\n/*\nint df(){}\n*/\nputs(\"escaped \\\" df\");\n'df';\n@df;\n^df;", "df"},
		{"trailing comment", "int @df() { // ;\n}\n^df();", "df"},
		{"unicode offsets", "// 注释\nint @变量_2;   \n return 变^量_2;", "变量_2"},
		{"no symbol", "int df() {}\n  ^ ", "df"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.NewReplacer("@", "", "^", "").Replace(tc.source)
			cursor := strings.IndexByte(strings.ReplaceAll(tc.source, "@", ""), '^')
			want := strings.IndexByte(strings.ReplaceAll(tc.source, "^", ""), '@')
			start, end, ok := sameFileDefinition(source, cursor, keyword)
			if ok != (want >= 0) || ok && (start != want || end != want+len(tc.symbol)) {
				t.Fatalf("sameFileDefinition(%q, %d) = (%d, %d, %t), want start %d and symbol %q", source, cursor, start, end, ok, want, tc.symbol)
			}
		})
	}
}

func TestGoToDefinitionWithoutLanguageServer(t *testing.T) {
	for _, access := range []documentAccess{standaloneDocument, workspaceDocument} {
		name := "standalone"
		if access == workspaceDocument {
			name = "missing clangd"
		}
		t.Run(name, func(t *testing.T) {
			const text = "int df() {\n}\nint main() { df(); }"
			root := t.TempDir()
			w := New(Options{})
			tab := makeEditorTab(1, filepath.Join(root, "main.c"), text)
			tab.access = access
			w.tabs, w.active = []*docTab{tab}, tab.id
			if access == workspaceDocument {
				openWithMissingDefinitionServer(t, w, tab, root)
			}
			updates := make(chan func(), 1)
			w.updateFn = func(f func()) { updates <- f }
			offset := strings.LastIndex(text, "df")
			tab.st.Select(offset, offset)
			from := w.place()
			w.goToDefinition(tab, tab.st.Cursor())
			select {
			case update := <-updates:
				update()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for same-file definition")
			}
			selection := tab.st.Selection()
			if selection.Anchor != 4 || selection.Head != 6 {
				t.Fatalf("selection = %d..%d, want 4..6", selection.Anchor, selection.Head)
			}
			if back, ok := w.nav.Back(w.place()); !ok || back != from {
				t.Fatalf("navigation record = (%+v, %v), want %+v", back, ok, from)
			}
		})
	}
}

func openWithMissingDefinitionServer(t *testing.T, w *Workbench, tab *docTab, root string) {
	t.Helper()
	specs := []lsp.ServerSpec{{
		Name: "clangd", Command: []string{filepath.Join(root, "missing-clangd")},
		Languages: []string{"c"}, FileTypes: map[string]string{".c": "c"},
	}}
	mgr := lsp.NewManager(root, nil, specs)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	missing := make(chan struct{}, 1)
	mgr.OnStatus(func(statuses []lsp.ServerStatus) {
		if statuses[0].State == lsp.Missing {
			missing <- struct{}{}
		}
	})
	w.lsp.mgr, w.lsp.specs, w.lsp.settingsLoaded = mgr, specs, true
	w.lspOpenTab(tab)
	if !tab.lspOpen {
		t.Fatal("document was not registered with the language server manager")
	}
	select {
	case <-missing:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for missing server")
	}
}
