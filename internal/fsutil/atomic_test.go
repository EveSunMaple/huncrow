package fsutil

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
)

func TestWriteFileAtomicPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	if err := WriteFileAtomic(path, []byte("first"), 0o640); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, "first", 0o640)
	if err := WriteFileAtomic(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, "second", 0o640)
}

func TestWriteFileAtomicReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "readonly")
	const mode = 0o400
	if err := WriteFileAtomic(path, []byte("data"), mode); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got := info.Mode().Perm()
	if runtime.GOOS == "windows" {
		if got&0o222 != 0 {
			t.Errorf("permissions = %o, want no write bits", got)
		}
		return
	}
	if got != mode {
		t.Errorf("permissions = %o, want %o", got, mode)
	}
}

func TestWriteFileAtomicCleanup(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing", "data")
	if err := WriteFileAtomic(missing, []byte("data"), 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("writing below missing directory: got %v, want fs.ErrNotExist", err)
	}
	assertEntries(t, dir, 0)

	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(target, []byte("data"), 0o600); err == nil {
		t.Fatal("replacing a directory succeeded")
	}
	assertEntries(t, dir, 1)
	assertEntries(t, target, 0)
}

func TestWriteFileAtomicConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data")
	writes := make([][]byte, 12)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range writes {
		writes[i] = bytes.Repeat([]byte{byte(i + 1)}, 32*1024)
		workers.Go(func() {
			<-start
			if err := WriteFileAtomic(path, writes[i], 0o600); err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		})
	}
	close(start)
	workers.Wait()
	assertEntries(t, dir, 1)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range writes {
		if bytes.Equal(got, data) {
			return
		}
	}
	t.Fatalf("final file has %d bytes and does not match any complete write", len(got))
}

func TestIsRetryableWindowsRenameError(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"success", nil, false},
		{"access denied", syscall.Errno(5), true},
		{"sharing violation", syscall.Errno(32), true},
		{"lock violation", syscall.Errno(33), true},
		{"missing source", syscall.Errno(2), false},
		{"generic permission error", os.ErrPermission, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := isRetryableWindowsRenameError(tt.err); got != tt.want {
				t.Errorf("isRetryableWindowsRenameError(%v) = %v, want %v", tt.err, got, tt.want)
			}
			if tt.err != nil {
				wrapped := &os.LinkError{Op: "rename", Err: tt.err}
				if got := isRetryableWindowsRenameError(wrapped); got != tt.want {
					t.Errorf("isRetryableWindowsRenameError(%v) = %v, want %v", wrapped, got, tt.want)
				}
			}
		})
	}
}

func assertFile(t *testing.T, path, contents string, mode fs.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != contents {
		t.Errorf("contents = %q, want %q", data, contents)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("permissions = %o, want %o", got, mode)
	}
}

func assertEntries(t *testing.T, dir string, count int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != count {
		t.Errorf("entries in %q = %v, want %d entries", dir, entries, count)
	}
}

func testWriteAtomic(t *testing.T, path string, data []byte, mode fs.FileMode, rooted bool) {
	t.Helper()
	if !rooted {
		if err := WriteFileAtomic(path, data, mode); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := WriteRootAtomic(dir, filepath.Base(path), data, AtomicWriteOptions{Perm: mode}); err != nil {
		t.Fatal(err)
	}
}

func TestWriteFileAtomicCheckedCommit(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { testAtomicCheckedCommit(t, false) })
	t.Run("rooted", func(t *testing.T) { testAtomicCheckedCommit(t, true) })
}

func TestAtomicWriteReturnsPublishedFileInfo(t *testing.T) {
	for _, mode := range []string{"ordinary", "rooted"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const name = "data"
			data := []byte("same contents")
			var staged, published [2]fs.FileInfo
			for i, create := range []bool{true, false} {
				opts := AtomicWriteOptions{Perm: 0o644, NoReplace: create}
				if mode == "rooted" {
					staged[i], err = WriteRootAtomic(root, name, data, opts)
				} else {
					staged[i], err = WriteFileAtomicChecked(filepath.Join(root.Name(), name), data, opts)
				}
				if err != nil {
					t.Fatal(err)
				}
				published[i], err = root.Lstat(name)
				if err != nil {
					t.Fatal(err)
				}
			}
			// Compare only after replacement to catch deferred lookups by either name.
			for i, actual := range published {
				if !os.SameFile(staged[i], actual) || !staged[i].ModTime().Equal(actual.ModTime()) {
					t.Fatalf("returned file info does not match publication %d", i+1)
				}
			}
			if os.SameFile(staged[0], published[1]) {
				t.Fatal("replacement with identical contents kept the old file identity")
			}
		})
	}
}

func testAtomicCheckedCommit(t *testing.T, rooted bool) {
	for _, create := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "data")
		conflict := errors.New("original file changed")
		write := WriteFileAtomicChecked
		if rooted {
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			write = func(path string, data []byte, opts AtomicWriteOptions) (fs.FileInfo, error) {
				return WriteRootAtomic(root, filepath.Base(path), data, opts)
			}
		}
		_, err := write(path, []byte("pending"), AtomicWriteOptions{
			Perm: 0o600, NoReplace: create,
			BeforeCommit: func() error {
				assertEntries(t, dir, 1)
				if err := os.WriteFile(path, []byte("editor update"), 0o600); err != nil {
					return err
				}
				if create {
					return nil
				}
				return conflict
			},
		})
		want := conflict
		if create {
			want = fs.ErrExist
		}
		if !errors.Is(err, want) {
			t.Fatalf("WriteFileAtomicChecked = %v, want %v", err, want)
		}
		assertFile(t, path, "editor update", 0o600)
		assertEntries(t, dir, 1)
	}
}

func TestWriteFileAtomicAbortsOnMetadataChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Error(err)
		}
	})
	_, err := WriteFileAtomicChecked(path, []byte("new"), AtomicWriteOptions{
		Perm: 0o644,
		BeforeCommit: func() error {
			return os.Chmod(path, 0o400)
		},
	})
	if !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("WriteFileAtomicChecked = %v, want ErrDestinationChanged", err)
	}
	assertFile(t, path, "original", 0o400)
	assertEntries(t, filepath.Dir(path), 1)
}
