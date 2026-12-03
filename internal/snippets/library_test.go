package snippets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/completion"
)

func TestLoadFiltersSnippetsAndReportsProblems(t *testing.T) {
	d := Dirs{User: filepath.Join(t.TempDir(), "user"), ProjectRoot: t.TempDir()}
	projectFile := filepath.Join(d.ProjectDir(), "go.json")
	writeLibraryFixture(t, projectFile, `{
		// A language-specific file ignores scope.
		"Shared": {"prefix":"func", "body":"project $0", "scope":"rust"},
	}`)
	userFile := filepath.Join(d.User, "shared.code-snippets")
	writeLibraryFixture(t, userFile, `{
		"Shared": {"prefix":["func", "functionMore"], "body":["first", "$0"], "scope":" go, rust , ", "description":"user"},
		"Global": {"prefix":"global", "body":"text", "isFileTemplate":true},
		"Global": {"prefix":"duplicate", "body":"do not load"},
		"NoPrefix": {"body":"text"},
		"NoBody": {"prefix":"missing"},
		"BadBody": {"prefix":"bad", "body":["text", 2]},
		"BadScope": {"prefix":"bad-scoped", "body":"text", "scope":12},
	}`)
	badFile := filepath.Join(d.User, "rust.json")
	writeLibraryFixture(t, badFile, `{"broken":`)
	writeLibraryFixture(t, filepath.Join(d.User, "notes.txt"), `ignore`)
	writeLibraryFixture(t, filepath.Join(d.User, "nested.code-snippets", "go.json"), `ignore`)

	library, problems := Load(t.Context(), d)
	checkLibraryProblems(t, problems, badFile, userFile)
	goSnippets := library.For("go", true)
	if len(goSnippets) < 4 || goSnippets[0].Level != LevelProject || goSnippets[0].File != projectFile || !slices.Equal(goSnippets[0].Languages, []string{"go"}) {
		t.Fatalf("Go snippets = %+v", goSnippets)
	}
	if goSnippets[1].Level != LevelUser || goSnippets[1].File != userFile || goSnippets[1].Body != "first\n$0" ||
		!slices.Equal(goSnippets[1].Prefixes, []string{"func", "functionMore"}) || !slices.Equal(goSnippets[1].Languages, []string{"go", "rust"}) ||
		goSnippets[2].Name != "Global" || goSnippets[3].Level != LevelBuiltin || goSnippets[3].File != "" {
		t.Fatalf("Go snippets = %+v", goSnippets[:4])
	}
	for lang, want := range map[string][]string{"go": {"Shared", "Shared", "Global"}, "rust": {"Shared", "Global"}, "": {"Global"}, "custom": {"Global"}} {
		if got := libraryNames(library.For(lang, false)); !slices.Equal(got, want) {
			t.Errorf("For(%q, false) = %v, want %v", lang, got, want)
		}
	}
	if got := libraryNames(library.For("", true)); !slices.Equal(got, []string{"Global"}) {
		t.Errorf("For(empty, true) = %v", got)
	}
}

func checkLibraryProblems(t *testing.T, problems []Problem, badFile, userFile string) {
	t.Helper()
	want := map[string]string{"": badFile, "Global": userFile, "NoPrefix": userFile, "NoBody": userFile, "BadBody": userFile, "BadScope": userFile}
	if len(problems) != len(want) {
		t.Fatalf("problems = %+v", problems)
	}
	for _, problem := range problems {
		if problem.File != want[problem.Name] || problem.Err == nil {
			t.Errorf("unexpected problem = %+v", problem)
		}
		delete(want, problem.Name)
	}
}

func TestLibraryCompletionItems(t *testing.T) {
	d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
	writeLibraryFixture(t, filepath.Join(d.ProjectDir(), "go.json"), `{"Project": {"prefix":"func", "body":"project $0"}}`)
	writeLibraryFixture(t, filepath.Join(d.User, "go.json"), `{
		"User": {"prefix":["func", "functionMore", "skip"], "body":"user $0", "description":"for docs"}
	}`)
	library, problems := Load(t.Context(), d)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	items := library.Items("go", "fnc", true)
	wantCustom := []completion.Item{
		{Label: "func", Detail: "Project", Kind: completion.KindSnippet, Insert: "project $0", Snippet: true, Source: completion.FromUserSnippet},
		{Label: "func", Detail: "User", Documentation: "for docs", Kind: completion.KindSnippet, Insert: "user $0", Snippet: true, Source: completion.FromUserSnippet},
		{Label: "functionMore", Detail: "User", Documentation: "for docs", Kind: completion.KindSnippet, Insert: "user $0", Snippet: true, Source: completion.FromUserSnippet},
	}
	if len(items) <= len(wantCustom) || !slices.Equal(items[:len(wantCustom)], wantCustom) || items[len(wantCustom)].Source != completion.FromSnippet {
		t.Fatalf("Items = %+v", items)
	}
	for _, i := range items {
		if completion.MatchQuality(i.Label, "fnc") == 0 {
			t.Errorf("matched nonmatching label %q", i.Label)
		}
	}
	if got := library.Items("go", "FNC", false); !slices.Equal(got, wantCustom) {
		t.Errorf("Items without built-ins = %+v", got)
	}
	merged := completion.Merge("fnc", nil, items, 100)
	if merged[0] != wantCustom[0] {
		t.Errorf("Merge winner = %+v, want %+v", merged[0], wantCustom[0])
	}
}

func TestLibrarySnapshotAndVariables(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	writeLibraryFixture(t, filepath.Join(d.User, "go.json"), `{
		"Clipboard": {"prefix":"clip", "body":"${CLIPBOARD:copy}"},
		"Escaped": {"prefix":"escaped", "body":"\\$OTHER"}
	}`)
	library, problems := Load(t.Context(), d)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if !library.UsesVariable("go", "CLIPBOARD", false) || library.UsesVariable("rust", "CLIPBOARD", true) || library.UsesVariable("go", "OTHER", false) {
		t.Error("UsesVariable must respect language and escaped variable syntax")
	}
	all, goSnippets := library.All(), library.For("go", false)
	all[0].Languages[0] = "rust"
	goSnippets[0].Prefixes[0] = "changed"
	if got := library.For("go", false); len(got) != 2 || got[0].Prefixes[0] != "clip" {
		t.Errorf("mutation changed library: %+v", got)
	}
	var absent *Library
	if absent.For("go", true) != nil || absent.All() != nil || absent.Items("go", "", true) != nil || absent.UsesVariable("go", "CLIPBOARD", true) {
		t.Error("nil library must be empty")
	}
}

func TestLibraryShellScopes(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	writeLibraryFixture(t, filepath.Join(d.User, "shellscript.json"), `{"VS Code":{"prefix":"script","body":"$0"}}`)
	writeLibraryFixture(t, filepath.Join(d.User, "shell.json"), `{"Huncrow":{"prefix":"shell","body":"$0"}}`)
	library, problems := Load(t.Context(), d)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, language := range []string{"shell", "shellscript"} {
		if got := libraryNames(library.For(language, false)); !slices.Equal(got, []string{"Huncrow", "VS Code"}) {
			t.Errorf("shell snippets for %q = %v", language, got)
		}
	}
}

func TestLoadMissingAndCanceledDirectories(t *testing.T) {
	d := Dirs{User: filepath.Join(t.TempDir(), "missing"), ProjectRoot: t.TempDir()}
	library, problems := Load(t.Context(), d)
	if len(problems) != 0 || len(library.All()) == 0 || len(library.For("go", false)) != 0 {
		t.Fatalf("missing directories: %d built-ins, %+v", len(library.All()), problems)
	}
	for _, lang := range completion.Languages() {
		if got, want := len(library.For(lang, true)), len(completion.Snippets(lang)); got != want {
			t.Errorf("built-ins for %q = %d, want %d", lang, got, want)
		}
	}
	writeLibraryFixture(t, filepath.Join(d.User, "go.json"), `{"Not loaded": {"prefix":"never", "body":"canceled"}}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	library, problems = Load(ctx, d)
	if len(problems) != 1 || !errors.Is(problems[0].Err, context.Canceled) || len(library.For("go", true)) == 0 || len(library.For("go", false)) != 0 {
		t.Errorf("canceled Load = %+v, problems %+v", library.For("go", false), problems)
	}
}

func TestLoadRejectsProjectDirectoryAndSnippetSymlinks(t *testing.T) {
	d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
	outside := t.TempDir()
	outsideSnippet := filepath.Join(outside, "snippets", "go.json")
	writeLibraryFixture(t, outsideSnippet, `{"Outside": {"prefix":"outside", "body":"must stay outside"}}`)
	makeLibraryLink(t, outside, filepath.Join(d.ProjectRoot, ".huncrow"))
	makeLibraryLink(t, outsideSnippet, filepath.Join(d.User, "go.json"))
	library, problems := Load(t.Context(), d)
	if len(library.For("go", false)) != 0 || len(problems) != 2 {
		t.Errorf("symlinked snippets = %+v, problems %+v", library.For("go", false), problems)
	}
}

func libraryNames(entries []Snippet) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	return names
}

func makeLibraryLink(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Symlink(from, to); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func writeLibraryFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
