//go:build darwin || linux

package fsutil

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type rootAtomicTarget struct {
	dir    *os.Root
	parent *os.File
	name   string
}

func writeRootAtomic(dir *os.Root, name string, data []byte, o AtomicWriteOptions) (_ fs.FileInfo, err error) {
	parent, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	return writeAtomic(rootAtomicTarget{dir, parent, name}, data, o)
}

func (t rootAtomicTarget) openRegular() (*os.File, error) {
	fd, err := unix.Openat(int(t.parent.Fd()), t.name, unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open original", Path: t.name, Err: err}
	}
	return os.NewFile(uintptr(fd), t.name), nil
}

func (t rootAtomicTarget) createStage(atomicOriginal, fs.FileMode) (*os.File, func() error, error) {
	name := ".fsutil-write-" + rand.Text()
	file, err := t.dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return prepareAtomicStage(file, func() error {
		if err := t.dir.Remove(name); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

func (t rootAtomicTarget) stageInfo(path string) (fs.FileInfo, error) {
	return t.dir.Lstat(filepath.Base(path))
}

func (t rootAtomicTarget) publish(path string, o AtomicWriteOptions) error {
	if err := o.BeforeCommit(); err != nil {
		return err
	}
	temp := filepath.Base(path)
	if o.NoReplace {
		if err := t.dir.Link(temp, t.name); err != nil {
			return err
		}
		if err := t.dir.Remove(temp); err != nil {
			return errors.Join(err, t.parent.Sync())
		}
	} else if err := t.dir.Rename(temp, t.name); err != nil {
		return err
	}
	if err := t.parent.Sync(); err != nil {
		return fmt.Errorf("sync parent after publishing %q: %w", t.name, err)
	}
	return nil
}
