package vscodeimport

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestImportSnippetsCopiesRawFilesAndSkipsExisting(t *testing.T) {
	userDir := t.TempDir()
	source := filepath.Join(userDir, "snippets")
	const global = "{\n  // preserve JSONC\n  \"Template\": { \"prefix\": \"t\", \"body\": \"$0\" },\n}\n"
	writeSourceFixture(t, filepath.Join(source, "global.code-snippets"), global)
	writeSourceFixture(t, filepath.Join(source, "go.json"), `{}`)
	writeSourceFixture(t, filepath.Join(source, "readme.md"), `ignore`)
	writeSourceFixture(t, filepath.Join(source, "nested.json", "rust.json"), `{}`)
	destination := filepath.Join(t.TempDir(), "snippets")
	writeSourceFixture(t, filepath.Join(destination, "go.json"), `keep existing`)

	src, err := Read(t.Context(), Install{UserDir: userDir}, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	if preview := src.Preview(); preview.Snippets != 2 || len(preview.Problems) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	parts, dst := Parts{Snippets: true}, Targets{SnippetsDir: destination}
	if result := Import(t.Context(), src, parts, dst, runtime.GOOS); result.SnippetsAdded != 1 || result.SnippetsSkipped != 1 || len(result.Errors) != 0 {
		t.Fatalf("import = %+v", result)
	}
	if got := readImportFile(t, filepath.Join(destination, "global.code-snippets")); got != global {
		t.Errorf("imported JSONC = %q, want %q", got, global)
	}
	if got := readImportFile(t, filepath.Join(destination, "go.json")); got != `keep existing` {
		t.Errorf("existing snippet = %q", got)
	}
	if result := Import(t.Context(), src, parts, dst, runtime.GOOS); result.SnippetsAdded != 0 || result.SnippetsSkipped != 2 || len(result.Errors) != 0 {
		t.Errorf("repeat import = %+v", result)
	}
}

func TestImportSnippetsFileFailureKeepsOtherImports(t *testing.T) {
	userDir := t.TempDir()
	source := filepath.Join(userDir, "snippets")
	removed := filepath.Join(source, "a-removed.json")
	writeSourceFixture(t, removed, `{}`)
	writeSourceFixture(t, filepath.Join(source, "z-available.json"), `{}`)
	writeSourceFixture(t, filepath.Join(userDir, "settings.json"), `{"editor.fontSize": 20}`)
	src, err := Read(t.Context(), Install{UserDir: userDir}, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	dst := Targets{SnippetsDir: filepath.Join(target, "new", "snippets"), SettingsPath: filepath.Join(target, "settings.json")}
	result := Import(t.Context(), src, Parts{Snippets: true, Settings: true}, dst, runtime.GOOS)
	if result.SnippetsAdded != 1 || result.SnippetsSkipped != 0 || !slices.Equal(result.SettingsKeys, []string{"editor.fontSize"}) {
		t.Errorf("import = %+v", result)
	}
	if len(result.Errors) != 1 || result.Errors[0].Part != PartSnippets || !errors.Is(result.Errors[0].Err, fs.ErrNotExist) || !strings.Contains(result.Errors[0].Err.Error(), "a-removed.json") {
		t.Errorf("import errors = %+v", result.Errors)
	}
	if got := readImportFile(t, filepath.Join(dst.SnippetsDir, "z-available.json")); got != `{}` {
		t.Errorf("available snippet = %q", got)
	}
}
