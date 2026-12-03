package snippets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSaveCreatesSnippetDirectories(t *testing.T) {
	d := Dirs{User: filepath.Join(t.TempDir(), "data", "snippets"), ProjectRoot: t.TempDir()}
	for _, tc := range []struct {
		name     string
		level    Level
		fileMode fs.FileMode
		dirMode  fs.FileMode
	}{{"user", LevelUser, 0o600, 0o700}, {"project", LevelProject, 0o644, 0o755}} {
		t.Run(tc.name, func(t *testing.T) {
			s := Snippet{Name: `print "word"`, Prefixes: []string{"p", "pr"}, Body: "${1:word}\n$0", Description: "Print", Languages: []string{" go ", "", "rust"}, Level: tc.level}
			s.File = filepath.Join(t.TempDir(), "ignored.code-snippets")
			saved, err := Save(context.Background(), d, nil, s)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(d.LevelDir(tc.level), "default.code-snippets"); saved.File != want {
				t.Fatalf("saved.File = %q, want %q", saved.File, want)
			}
			if !slices.Equal(saved.Languages, []string{"go", "rust"}) || s.Languages[0] != " go " {
				t.Fatalf("scope: returned %v, input %v", saved.Languages, s.Languages)
			}
			want := `{
  "print \"word\"": {
    "prefix": [
      "p",
      "pr"
    ],
    "scope": "go,rust",
    "body": [
      "${1:word}",
      "$0"
    ],
    "description": "Print"
  }
}
`
			if got := readSavedText(t, saved.File); got != want {
				t.Fatalf("written file = %s, want %s", got, want)
			}
			if _, err := os.Stat(s.File); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("ignored next.File exists: %v", err)
			}
			if runtime.GOOS != "windows" {
				assertSnippetMode(t, saved.File, tc.fileMode)
				assertSnippetMode(t, filepath.Dir(saved.File), tc.dirMode)
			}
		})
	}
}

func TestSaveAndDeletePreserveJSONC(t *testing.T) {
	ctx := context.Background()
	d := Dirs{User: t.TempDir()}
	path := filepath.Join(d.User, "custom.code-snippets")
	const head = "\xef\xbb\xbf{\r\n  // preceding comment\r\n  "
	const tail = " /* after the value */ ,\r\n  // neighboring comment\r\n  \"other\": {\"prefix\": \"o\",/* inline */\"body\": \"// literal\\\" /* text */\",},\r\n}\r\n// end\r\n"
	const colon = " /* after the name */ :  "
	writeSnippetFixture(t, path, head+`"old"`+colon+`{"prefix":"p", "body":"old"}`+tail)
	prev := Snippet{Name: "old", Prefixes: []string{"p"}, Body: "old", Level: LevelUser, File: path}
	next := prev
	next.Body = "updated"
	updated, err := Save(ctx, d, &prev, next)
	if err != nil || updated.File != path {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	const wantValue = "{\r\n    \"prefix\": \"p\",\r\n    \"body\": \"updated\"\r\n  }"
	if got := readSavedText(t, path); got != head+`"old"`+colon+wantValue+tail {
		t.Fatalf("unexpected in-place edit: %q", got)
	}
	next.Name = `new "quoted"`
	renamed, err := Save(ctx, d, &updated, next)
	if err != nil {
		t.Fatal(err)
	}
	if got := readSavedText(t, path); got != head+`"new \"quoted\""`+colon+wantValue+tail {
		t.Fatalf("unexpected rename: %q", got)
	}
	if err := Delete(ctx, d, renamed); err != nil {
		t.Fatal(err)
	}
	if got := readSavedText(t, path); got != head+strings.Replace(tail, " */ ,", " */ ", 1) {
		t.Fatalf("unexpected delete: %q", got)
	}
	if runtime.GOOS != "windows" {
		assertSnippetMode(t, path, 0o640)
	}
}

func TestDeleteRemovesWholeLines(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, source, want string
		target             string
	}{
		{"first", "{\n  // keep\n  \"a\": {\"prefix\": \"a\", \"body\": \"a\"},\n  \"b\": {\"prefix\": \"b\", \"body\": \"b\"}\n}\n",
			"{\n  // keep\n  \"b\": {\"prefix\": \"b\", \"body\": \"b\"}\n}\n", "a"},
		{"last", "{\r\n  \"a\": {\"prefix\": \"a\", \"body\": \"a\"},\r\n  \"b\": {\r\n    \"prefix\": \"b\",\r\n    \"body\": \"b\"\r\n  }\r\n}\r\n",
			"{\r\n  \"a\": {\"prefix\": \"a\", \"body\": \"a\"}\r\n}\r\n", "b"},
		{"only", "{\n\"a\": {\"prefix\": \"a\", \"body\": \"a\"},\n}\n", "{\n}\n", "a"},
		{"shared line", "{ \"a\": {\"prefix\": \"a\", \"body\": \"a\"}, \"b\": {\"prefix\": \"b\", \"body\": \"b\"} }\n",
			"{ \"a\": {\"prefix\": \"a\", \"body\": \"a\"}  }\n", "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Dirs{User: t.TempDir()}
			path := filepath.Join(d.User, "custom.code-snippets")
			writeSnippetFixture(t, path, tc.source)
			lib, problems := Load(ctx, d)
			if len(problems) != 0 {
				t.Fatal(problems)
			}
			var target *Snippet
			for _, s := range lib.For("", false) {
				if s.Name == tc.target {
					target = &s
				}
			}
			if target == nil {
				t.Fatalf("snippet %q not loaded", tc.target)
			}
			if err := Delete(ctx, d, *target); err != nil {
				t.Fatal(err)
			}
			if got := readSavedText(t, path); got != tc.want {
				t.Fatalf("after delete = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSaveMovesLanguageAndLevel(t *testing.T) {
	ctx := context.Background()
	d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
	path := filepath.Join(d.User, "go.json")
	writeSnippetFixture(t, path, `{"unrelated":{"prefix":"u","body":"u"}, /* preserve */ "old":{"prefix":["p"],"scope":[],"body":["old"]}}`)
	prev := Snippet{Name: "old", Prefixes: []string{"p"}, Body: "old", Languages: []string{"go"}, Level: LevelUser, File: path}
	next := prev
	next.Body = "changed"
	updated, err := Save(ctx, d, &prev, next)
	if err != nil {
		t.Fatal(err)
	}
	if updated.File != path || strings.Contains(readSavedText(t, path), `"scope"`) {
		t.Fatalf("language file should be updated in place without scope: %+v", updated)
	}
	next.Languages = []string{"rust"}
	defaultPath := filepath.Join(d.User, "default.code-snippets")
	const userHead = "{\n  // existing entries\n  \"keep\": {\"prefix\":\"k\", \"body\":\"keep\"},\n"
	writeSnippetFixture(t, defaultPath, userHead+"}\n")
	multi, err := Save(ctx, d, &updated, next)
	if err != nil {
		t.Fatal(err)
	}
	if multi.File != defaultPath || !strings.HasPrefix(readSavedText(t, defaultPath), userHead) {
		t.Fatalf("unexpected destination after language change: %+v", multi)
	}
	if got := readSavedText(t, path); got != `{"unrelated":{"prefix":"u","body":"u"} /* preserve */ }` {
		t.Fatalf("unexpected language file after move: %s", got)
	}
	next.Level = LevelProject
	project, err := Save(ctx, d, &multi, next)
	if err != nil {
		t.Fatal(err)
	}
	if project.File != filepath.Join(d.ProjectDir(), "default.code-snippets") || !strings.Contains(readSavedText(t, project.File), `"scope": "rust"`) {
		t.Fatalf("unexpected destination after level change: %+v", project)
	}
	if got := readSavedText(t, defaultPath); !strings.HasPrefix(got, userHead) || strings.Contains(got, `"old"`) {
		t.Fatalf("unexpected user file after move: %s", got)
	}
}

func readSavedText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeSnippetFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

func assertSnippetMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}
