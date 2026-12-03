package snippets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestSaveAndDeleteReportConflictsBeforeWriting(t *testing.T) {
	ctx := context.Background()
	d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
	source := filepath.Join(d.User, "source.code-snippets")
	prev := Snippet{Name: "entry", Prefixes: []string{"p", "q"}, Body: "body", Description: "description", Languages: []string{"go"}, Level: LevelUser, File: source}
	next := prev
	next.Level = LevelProject
	for name, content := range map[string]string{
		"modified prefix":      `{"entry":{"prefix":"z","body":"body","description":"description","scope":"go"}}`,
		"modified body":        `{"entry":{"prefix":["p","q"],"body":"changed","description":"description","scope":"go"}}`,
		"modified description": `{"entry":{"prefix":["p","q"],"body":"body","description":"changed","scope":"go"}}`,
		"modified scope":       `{"entry":{"prefix":["p","q"],"body":"body","description":"description","scope":"rust"}}`,
		"removed":              `{}`,
		"malformed entry":      `{"entry":{"prefix":[],"body":"body"}}`,
		"malformed file":       `{"entry":`,
		"duplicate name":       `{"entry":{"prefix":["p","q"],"body":"body","description":"description","scope":"go"}, "entry":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			writeSnippetFixture(t, source, content)
			if _, err := Save(ctx, d, &prev, next); !errors.Is(err, ErrConflict) {
				t.Fatalf("Save error = %v, want ErrConflict", err)
			}
			if err := Delete(ctx, d, prev); !errors.Is(err, ErrConflict) {
				t.Fatalf("Delete error = %v, want ErrConflict", err)
			}
			if got := readSavedText(t, source); got != content {
				t.Fatalf("source was modified: %q", got)
			}
			if _, err := os.Stat(d.ProjectDir()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("project snippet dir was created: %v", err)
			}
		})
	}
}

func TestSaveRejectsDuplicateAndReadOnlyLevels(t *testing.T) {
	ctx := context.Background()
	d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
	prev, err := Save(ctx, d, nil, Snippet{Name: "entry", Prefixes: []string{"p"}, Body: "source", Level: LevelUser})
	if err != nil {
		t.Fatal(err)
	}
	next := prev
	next.Body, next.Level = "target", LevelProject
	target, err := Save(ctx, d, nil, next)
	if err != nil {
		t.Fatal(err)
	}
	oldSource, oldTarget := readSavedText(t, prev.File), readSavedText(t, target.File)
	if _, err := Save(ctx, d, &prev, next); !errors.Is(err, ErrNameExists) {
		t.Fatalf("move error = %v, want ErrNameExists", err)
	}
	if _, err := Save(ctx, d, nil, next); !errors.Is(err, ErrNameExists) {
		t.Fatalf("new error = %v, want ErrNameExists", err)
	}
	if got := readSavedText(t, prev.File); got != oldSource {
		t.Fatalf("source was modified: %q", got)
	}
	if got := readSavedText(t, target.File); got != oldTarget {
		t.Fatalf("target was modified: %q", got)
	}
	if _, err := Save(ctx, Dirs{User: d.User}, nil, next); !errors.Is(err, ErrNoProject) {
		t.Fatalf("project error = %v, want ErrNoProject", err)
	}
	builtin := Snippet{Name: "entry", Prefixes: []string{"p"}, Level: LevelBuiltin}
	if _, err := Save(ctx, d, &builtin, next); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("copy with prev error = %v, want ErrReadOnly", err)
	}
	if _, err := Save(ctx, d, nil, builtin); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("builtin write error = %v, want ErrReadOnly", err)
	}
	if err := Delete(ctx, d, builtin); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("builtin delete error = %v, want ErrReadOnly", err)
	}
}

func TestSaveRollsBackWhenSourceCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX directory permissions")
	}
	for _, tc := range []struct {
		name     string
		existing bool
	}{{"existing target", true}, {"new target", false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
			source, err := Save(ctx, d, nil, Snippet{Name: "move", Prefixes: []string{"m"}, Body: "source", Level: LevelUser})
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(d.ProjectDir(), defaultSnippetFile)
			oldSource := readSavedText(t, source.File)
			const oldTarget = "{\n  // keep exact\n  \"unrelated\": {\"prefix\": \"u\", \"body\": \"u\"},\n}\n"
			if tc.existing {
				if err := os.MkdirAll(d.ProjectDir(), 0o755); err != nil {
					t.Fatal(err)
				}
				writeSnippetFixture(t, target, oldTarget)
			}
			makeSnippetDirReadOnly(t, d.User)
			next := source
			next.Level = LevelProject
			if _, err := Save(ctx, d, &source, next); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("move error = %v, want fs.ErrPermission", err)
			}
			if got := readSavedText(t, source.File); got != oldSource {
				t.Fatalf("source was modified: %q", got)
			}
			if tc.existing {
				if got := readSavedText(t, target); got != oldTarget {
					t.Fatalf("original destination was not restored: %q", got)
				}
				assertSnippetMode(t, target, 0o640)
			} else if got := readSavedText(t, target); got != "{\n}\n" {
				t.Fatalf("new destination was not restored to an empty document: %q", got)
			}
		})
	}
}

func makeSnippetDirReadOnly(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	file, err := os.CreateTemp(dir, "verify-permissions-*")
	if err == nil {
		if closeErr := errors.Join(file.Close(), os.Remove(file.Name())); closeErr != nil {
			t.Fatal(closeErr)
		}
		t.Skip("test process can write to a read-only directory")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
}

func TestSaveAndDeleteSerializeWrites(t *testing.T) {
	ctx := context.Background()
	d := Dirs{User: filepath.Join(t.TempDir(), "snippets")}
	var workers sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		workers.Go(func() {
			if _, err := Save(ctx, d, nil, Snippet{Name: name, Prefixes: []string{name}, Body: name, Level: LevelUser}); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	path := filepath.Join(d.User, defaultSnippetFile)
	if got := readSavedText(t, path); !strings.Contains(got, `"a":`) || !strings.Contains(got, `"b":`) {
		t.Fatalf("a concurrent creation was lost: %s", got)
	}
	prev := Snippet{Name: "a", Prefixes: []string{"a"}, Body: "a", Level: LevelUser, File: path}
	next := prev
	next.Body = "updated"
	var saveErr, deleteErr error
	workers.Go(func() { _, saveErr = Save(ctx, d, &prev, next) })
	workers.Go(func() { deleteErr = Delete(ctx, d, prev) })
	workers.Wait()
	if !(saveErr == nil && errors.Is(deleteErr, ErrConflict) || deleteErr == nil && errors.Is(saveErr, ErrConflict)) {
		t.Fatalf("expected one success and one conflict: save=%v delete=%v", saveErr, deleteErr)
	}
}

func TestDeleteRejectsAPathOutsideTheSnippetDirectory(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	path := filepath.Join(t.TempDir(), "outside.code-snippets")
	const original = `{"test":{"prefix":"t","body":"original"}}`
	writeSnippetFixture(t, path, original)
	s := Snippet{Name: "test", Prefixes: []string{"t"}, Body: "original", Level: LevelUser, File: path}
	if err := Delete(context.Background(), d, s); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Delete error = %v, want fs.ErrInvalid", err)
	}
	if got := readSavedText(t, path); got != original {
		t.Fatalf("file outside snippet dir changed: %q", got)
	}
}

func TestSaveChecksTheOnDiskSnapshotBeforePublishing(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	path := filepath.Join(d.User, defaultSnippetFile)
	for _, startsPresent := range []bool{false, true} {
		if startsPresent {
			writeSnippetFixture(t, path, "{}\n")
		}
		file, err := openSnippetFile(d, LevelUser, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := file.close(); err != nil {
				t.Error(err)
			}
		})
		const external = `{ "external": {"prefix":"e","body":"e"} }`
		writeSnippetFixture(t, path, external)
		if _, err := file.write(context.Background(), []byte("{}\n"), nil); !errors.Is(err, ErrConflict) {
			t.Fatalf("write = %v, want ErrConflict (startsPresent=%t)", err, startsPresent)
		}
		if got := readSavedText(t, path); got != external {
			t.Fatalf("external edit was overwritten: %q", got)
		}
	}
}

func TestSaveRollbackRechecksTheOriginalSnippet(t *testing.T) {
	const original = `{"move":{"prefix":"m","body":"source"}`
	for _, tc := range []struct {
		name          string
		currentSource string
		restoreTarget bool
		editTarget    bool
	}{
		{"unrelated edit", original + `,"extra":{"prefix":"e","body":"external"}}`, true, false},
		{"changed snippet", `{"move":{"prefix":"m","body":"external"}}`, false, false},
		{"duplicate snippet", original + `,"move":{"prefix":"m","body":"source"}}`, false, false},
		{"edited target", original + "}", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			d := Dirs{User: t.TempDir(), ProjectRoot: t.TempDir()}
			sourcePath := filepath.Join(d.User, defaultSnippetFile)
			targetPath := filepath.Join(d.ProjectDir(), defaultSnippetFile)
			if err := os.MkdirAll(d.ProjectDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			writeSnippetFixture(t, sourcePath, original+"}")
			source, err := openSnippetFile(d, LevelUser, sourcePath)
			if err != nil {
				t.Fatal(err)
			}
			defer source.close()
			target, err := openSnippetFile(d, LevelProject, targetPath)
			if err != nil {
				t.Fatal(err)
			}
			defer target.close()
			added := []byte(original + "}")
			staged, err := target.write(ctx, added, source.check)
			if err != nil {
				t.Fatal(err)
			}
			writeSnippetFixture(t, sourcePath, tc.currentSource)
			wantTarget := string(added)
			if tc.editTarget {
				wantTarget = original + `,"extra":{"prefix":"e","body":"external"}}`
				writeSnippetFixture(t, targetPath, wantTarget)
			}
			err = target.rollback(ctx, source, 0, staged, added)
			if tc.restoreTarget {
				if err != nil {
					t.Fatalf("rollback failed after an unrelated edit: %v", err)
				}
				wantTarget = "{\n}\n"
			} else if !errors.Is(err, ErrConflict) {
				t.Fatalf("rollback error = %v, want ErrConflict", err)
			}
			if got := readSavedText(t, targetPath); got != wantTarget {
				t.Fatalf("target = %q, want %q", got, wantTarget)
			}
			if got := readSavedText(t, sourcePath); got != tc.currentSource {
				t.Fatalf("source changed during rollback: %q", got)
			}
		})
	}
}
