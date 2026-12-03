//go:build darwin || linux

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openAtomicRegular(path string) (*os.File, error) {
	return os.OpenFile(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}

func createAtomicStage(dir string, _ atomicOriginal, _ fs.FileMode) (*os.File, func() error, error) {
	file, err := os.CreateTemp(dir, ".fsutil-write-*")
	if err != nil {
		return nil, nil, err
	}
	return prepareAtomicStage(file, func() error { return removeAtomicStage(file.Name()) })
}

func prepareAtomicStage(file *os.File, cleanup func() error) (*os.File, func() error, error) {
	if err := clearStageACL(file); err != nil {
		return nil, nil, errors.Join(err, file.Close(), cleanup())
	}
	return file, cleanup, nil
}

func finishAtomicMetadata(file *os.File, source atomicOriginal, mode fs.FileMode) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if source.file != nil {
		original := source.info.Sys().(*syscall.Stat_t)
		stage := info.Sys().(*syscall.Stat_t)
		if original.Uid != stage.Uid || original.Gid != stage.Gid {
			if err := file.Chown(int(original.Uid), int(original.Gid)); err != nil {
				return err
			}
		}
		mode = source.info.Mode().Perm()
		if err := copyStageMetadata(file, source.file); err != nil {
			return err
		}
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	info, err = file.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm() != mode {
		return &fs.PathError{Op: "preserve mode", Path: file.Name(), Err: fs.ErrPermission}
	}
	return nil
}
