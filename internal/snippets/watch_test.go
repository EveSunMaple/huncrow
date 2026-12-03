package snippets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWatchDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	base, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	d := Dirs{User: filepath.Join("data", "snippets"), ProjectRoot: "project"}
	if path, ok, err := WatchDir(d, LevelUser); path != "" || ok || err != nil {
		t.Errorf("missing user WatchDir = (%q, %t, %v)", path, ok, err)
	}
	if path, ok, err := ProjectParent(d); path != "" || ok || err != nil {
		t.Errorf("missing ProjectParent = (%q, %t, %v)", path, ok, err)
	}
	parent := filepath.Dir(d.ProjectDir())
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if path, ok, err := ProjectParent(d); path != filepath.Join(base, parent) || !ok || err != nil {
		t.Errorf("existing ProjectParent = (%q, %t, %v)", path, ok, err)
	}
	if path, ok, err := WatchDir(d, LevelProject); path != "" || ok || err != nil {
		t.Errorf("missing project WatchDir = (%q, %t, %v)", path, ok, err)
	}
	for _, level := range []Level{LevelUser, LevelProject} {
		dir := d.LevelDir(level)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if path, ok, err := WatchDir(d, level); path != filepath.Join(base, dir) || !ok || err != nil {
			t.Errorf("existing WatchDir(%v) = (%q, %t, %v)", level, path, ok, err)
		}
	}
}

func TestWatchDirectoriesWithoutConfiguration(t *testing.T) {
	for _, level := range []Level{LevelBuiltin, LevelUser, LevelProject} {
		if path, ok, err := WatchDir(Dirs{}, level); path != "" || ok || err != nil {
			t.Errorf("WatchDir(%v) = (%q, %t, %v)", level, path, ok, err)
		}
	}
	if path, ok, err := WatchDir(Dirs{}, Level(-1)); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("unknown level WatchDir = (%q, %t, %v)", path, ok, err)
	}
	if path, ok, err := ProjectParent(Dirs{}); path != "" || ok || err != nil {
		t.Errorf("ProjectParent without workspace = (%q, %t, %v)", path, ok, err)
	}
}

func TestWatchDirectoriesRejectSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks require privileges on Windows")
	}
	out := t.TempDir()
	t.Run("project parent", func(t *testing.T) {
		d := Dirs{ProjectRoot: t.TempDir()}
		makeLibraryLink(t, out, filepath.Dir(d.ProjectDir()))
		if path, ok, err := ProjectParent(d); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("linked ProjectParent = (%q, %t, %v)", path, ok, err)
		}
		if path, ok, err := WatchDir(d, LevelProject); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("WatchDir through a linked parent = (%q, %t, %v)", path, ok, err)
		}
	})
	t.Run("project snippets", func(t *testing.T) {
		d := Dirs{ProjectRoot: t.TempDir()}
		parent := filepath.Dir(d.ProjectDir())
		if err := os.MkdirAll(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		makeLibraryLink(t, out, d.ProjectDir())
		if path, ok, err := WatchDir(d, LevelProject); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("linked project WatchDir = (%q, %t, %v)", path, ok, err)
		}
		if path, ok, err := ProjectParent(d); path != parent || !ok || err != nil {
			t.Errorf("ProjectParent with a linked child = (%q, %t, %v)", path, ok, err)
		}
	})
	t.Run("user snippets", func(t *testing.T) {
		d := Dirs{User: filepath.Join(t.TempDir(), "snippets")}
		makeLibraryLink(t, out, d.User)
		if path, ok, err := WatchDir(d, LevelUser); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("linked user WatchDir = (%q, %t, %v)", path, ok, err)
		}
	})
}

func TestWatchDirectoriesRejectRegularFiles(t *testing.T) {
	d := Dirs{User: filepath.Join(t.TempDir(), "snippets"), ProjectRoot: t.TempDir()}
	writeLibraryFixture(t, d.User, "not a directory")
	writeLibraryFixture(t, filepath.Dir(d.ProjectDir()), "not a directory")
	for _, level := range []Level{LevelUser, LevelProject} {
		if path, ok, err := WatchDir(d, level); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("WatchDir(%v) with a regular file = (%q, %t, %v)", level, path, ok, err)
		}
	}
	if path, ok, err := ProjectParent(d); path != "" || ok || !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("ProjectParent with a regular file = (%q, %t, %v)", path, ok, err)
	}
}
