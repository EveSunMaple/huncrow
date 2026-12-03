package document

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestSaveConflictAndForce(t *testing.T) {
	path := writeFixture(t, "save.txt", "original")
	stamp := fixtureStamp(t, path)
	if _, err := Save(path, "new", UTF8, LF, Stamp{}, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with zero stamp on existing path = %v", err)
	}
	assertContents(t, path, "original")
	setFixtureTime(t, path, stamp.ModTime.Add(-time.Hour))
	saved, err := Save(path, "updated", UTF8, LF, stamp, SaveOptions{})
	if err != nil {
		t.Fatalf("Save after mtime-only change: %v", err)
	}
	assertSaved(t, path, saved, "updated")
	if _, err := Save(path, "other", UTF8, LF, stamp, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with different size on disk = %v", err)
	}
	if err := os.WriteFile(path, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, saved.ModTime)
	if _, err := Save(path, "other", UTF8, LF, saved, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with same-size, same-time disk edit = %v", err)
	}
	assertContents(t, path, "outside")
	saved, err = Save(path, "forced", UTF8, LF, saved, SaveOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	assertSaved(t, path, saved, "forced")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(path, "missing", UTF8, LF, saved, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with nonzero stamp on deleted file = %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("conflicted Save created a file: %v", err)
	}
	saved, err = Save(path, "created", UTF8, LF, Stamp{}, SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assertSaved(t, path, saved, "created")
}

func TestSaveRejectsInvalidEOL(t *testing.T) {
	path := writeFixture(t, "invalid.txt", "original")
	stamp := fixtureStamp(t, path)
	if _, err := Save(path, "new\n", UTF8, EOL("cr"), stamp, SaveOptions{}); err == nil {
		t.Fatal("Save accepted an unknown EOL")
	}
	assertSaved(t, path, stamp, "original")
}

func TestSaveRejectsMetadataOnlyStamp(t *testing.T) {
	path := writeFixture(t, "metadata.txt", "initial")
	doc, err := Load(path, LoadOptions{MaxSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Save(path, "new", UTF8, LF, doc.Stamp, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with metadata-only stamp = %v", err)
	}
	assertContents(t, path, "initial")
}

func TestSaveFollowsSymlinkChain(t *testing.T) {
	target := writeFixture(t, "target.txt", "original")
	dir := filepath.Dir(target)
	first := filepath.Join(dir, "first.txt")
	second := filepath.Join(dir, "second.txt")
	makeFixtureLink(t, "target.txt", first)
	makeFixtureLink(t, "first.txt", second)
	stamp := fixtureStamp(t, second)
	if _, err := Save(second, "new", UTF8, LF, Stamp{}, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with zero stamp on symlink = %v", err)
	}
	saved, err := Save(second, "updated", UTF8, LF, stamp, SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assertSaved(t, target, saved, "updated")
	assertSaved(t, second, saved, "updated")
	assertFixtureLink(t, first, "target.txt")
	assertFixtureLink(t, second, "first.txt")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("saved target mode = %o, want 600", info.Mode().Perm())
		}
	}
}

func TestSavePreservesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "target", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	makeFixtureLink(t, deep, filepath.Join(dir, "alias"))
	sep := string(filepath.Separator)
	linkTarget := "alias" + sep + ".." + sep + "created.txt"
	first := filepath.Join(dir, "first.txt")
	path := filepath.Join(dir, "dangling.txt")
	makeFixtureLink(t, linkTarget, first)
	makeFixtureLink(t, "first.txt", path)
	if _, err := Save(path, "new", UTF8, LF, Stamp{}, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with zero stamp on dangling symlink = %v", err)
	}
	stale := Stamp{Size: 1}
	if _, err := Save(path, "new", UTF8, LF, stale, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save with nonzero stamp on dangling symlink = %v", err)
	}
	saved, err := Save(path, "new", UTF8, LF, stale, SaveOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	assertSaved(t, filepath.Join(dir, "target", "created.txt"), saved, "new")
	assertFixtureLink(t, first, linkTarget)
	assertFixtureLink(t, path, "first.txt")
}

func TestSaveSymlinkResolutionErrors(t *testing.T) {
	t.Run("missing parent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "link.txt")
		target := filepath.Join("missing", "target.txt")
		makeFixtureLink(t, target, path)
		if _, err := Save(path, "new", UTF8, LF, Stamp{Size: 1}, SaveOptions{Force: true}); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("forced Save with missing parent = %v", err)
		}
		assertFixtureLink(t, path, target)
	})
	t.Run("loop", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "loop.txt")
		makeFixtureLink(t, "loop.txt", path)
		if _, err := Save(path, "new", UTF8, LF, Stamp{Size: 1}, SaveOptions{Force: true}); !errors.Is(err, syscall.ELOOP) {
			t.Fatalf("forced Save with loop = %v", err)
		}
		assertFixtureLink(t, path, "loop.txt")
	})
}

func TestSaveRelativePathFromSymlinkedWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX working-directory symlink traversal")
	}
	dir := t.TempDir()
	parent := filepath.Join(dir, "target")
	child := filepath.Join(parent, "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "alias")
	makeFixtureLink(t, child, link)
	t.Chdir(link)
	saved, err := Save(filepath.Join("..", "created.txt"), "new", UTF8, LF, Stamp{}, SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assertSaved(t, filepath.Join(parent, "created.txt"), saved, "new")
}

func TestSavePreservesFileOnAtomicWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.Chmod cannot remove directory write permissions on Windows")
	}
	path := writeFixture(t, "protected.txt", "original")
	dir := filepath.Dir(path)
	stamp := fixtureStamp(t, path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	probe, err := os.CreateTemp(dir, "probe-*")
	if err == nil {
		if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
			t.Fatal(err)
		}
		t.Skip("process can create files despite mode 500")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := Save(path, "new", UTF8, LF, stamp, SaveOptions{}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Save in directory without write permission = %v", err)
	}
	assertSaved(t, path, stamp, "original")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Errorf("entries after failed Save = %v", entries)
	}
}

func TestDocumentOperationsOnDistinctFiles(t *testing.T) {
	for _, name := range []string{"one", "two", "three", "four"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), name)
			stamp, err := Save(path, name, UTF8, LF, Stamp{}, SaveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			assertSaved(t, path, stamp, name)
			doc, err := Load(path, LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Text != name || doc.Stamp != stamp {
				t.Errorf("Load = %+v, want text %q and stamp %+v", doc, name, stamp)
			}
		})
	}
}

func assertSaved(t *testing.T, path string, saved Stamp, text string) {
	t.Helper()
	assertContents(t, path, text)
	if current := fixtureStamp(t, path); current != saved {
		t.Errorf("saved stamp = %+v, disk stamp = %+v", saved, current)
	}
	assertState(t, path, saved, Unchanged)
}

func assertContents(t *testing.T, path, text string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != text {
		t.Errorf("contents = %q, want %q", data, text)
	}
}

func makeFixtureLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func assertFixtureLink(t *testing.T, path, target string) {
	t.Helper()
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Errorf("Readlink = (%q, %v), want (%q, nil)", got, err, target)
	}
}

func TestSaveConcurrentWriters(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "create"
		if existing {
			name = "replace"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "text")
			var expected Stamp
			if existing {
				if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
				expected = fixtureStamp(t, path)
			}
			type result struct {
				stamp Stamp
				text  string
				err   error
			}
			results := make(chan result, 8)
			start := make(chan struct{})
			var workers sync.WaitGroup
			for _, value := range []string{"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight"} {
				workers.Go(func() {
					<-start
					stamp, err := Save(path, value, UTF8, LF, expected, SaveOptions{})
					results <- result{stamp, value, err}
				})
			}
			close(start)
			workers.Wait()
			close(results)
			successes := 0
			for r := range results {
				if r.err == nil {
					successes++
					assertSaved(t, path, r.stamp, r.text)
				} else if !errors.Is(r.err, ErrConflict) {
					t.Errorf("Save = %v, want ErrConflict", r.err)
				}
			}
			if successes != 1 {
				t.Fatalf("successful saves = %d, want 1", successes)
			}
		})
	}
}

func TestSaveHonorsReadOnly(t *testing.T) {
	path := writeFixture(t, "read-only.txt", "original")
	expect := fixtureStamp(t, path)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Error(err)
		}
	})
	for _, force := range []bool{false, true} {
		_, err := Save(path, "new", UTF8, LF, expect, SaveOptions{Force: force})
		if !errors.Is(err, ErrReadOnly) || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("read-only Save (Force %t) = %v", force, err)
		}
		assertContents(t, path, "original")
	}
}

func TestSaveHonorsReadOnlySize(t *testing.T) {
	path := writeFixture(t, "large.txt", "original")
	const size = defaultReadOnlyOver + 1
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	expect := fixtureStamp(t, path)
	for _, force := range []bool{false, true} {
		_, err := Save(path, "new", UTF8, LF, expect, SaveOptions{Force: force})
		if !errors.Is(err, ErrReadOnly) {
			t.Fatalf("oversize Save (Force %t) = %v", force, err)
		}
		if got := fixtureStamp(t, path); got != expect {
			t.Fatalf("oversize file changed: %+v", got)
		}
	}
}

func TestSaveRecreatesWithSharedPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows inherited DACL is checked in the fsutil metadata test")
	}
	for _, force := range []bool{false, true} {
		path := writeFixture(t, "recreated.txt", "previous")
		stamp := fixtureStamp(t, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if !force {
			stamp = Stamp{}
		}

		saved, err := Save(path, "replacement", UTF8, LF, stamp, SaveOptions{Force: force})
		if err != nil {
			t.Fatal(err)
		}
		assertSaved(t, path, saved, "replacement")
		if mode := mustFileMode(t, path); mode.Perm() != newFileMode {
			t.Errorf("mode after recreating file = %o, want %o", mode.Perm(), newFileMode)
		}
	}
}

func mustFileMode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}
