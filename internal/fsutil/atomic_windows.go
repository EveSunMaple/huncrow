package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func (pathAtomicTarget) stageInfo(path string) (fs.FileInfo, error) {
	// The write handle is closed so the last write time is final. Stat a
	// metadata handle so SameFile can use the ID after the stage is renamed.
	name, err := windowsAtomicPath(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open staging file for stat", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), path)
	info, err := file.Stat()
	return info, errors.Join(err, file.Close())
}

func publishFile(source, destination string, o AtomicWriteOptions) error {
	const (
		retryWindow = 1500 * time.Millisecond
		retryDelay  = 50 * time.Millisecond
	)
	deadline := time.Now().Add(retryWindow)
	for {
		if o.BeforeCommit != nil {
			if err := o.BeforeCommit(); err != nil {
				return err
			}
		}
		err := moveFile(source, destination, !o.NoReplace)
		if !isRetryableWindowsRenameError(err) {
			return err
		}
		time.Sleep(min(retryDelay, time.Until(deadline)))
		if !time.Now().Before(deadline) {
			return err
		}
	}
}

func moveFile(source, destination string, replace bool) error {
	from, err := windowsAtomicPath(source)
	if err != nil {
		return err
	}
	to, err := windowsAtomicPath(destination)
	if err != nil {
		return err
	}
	// A standard user cannot portably fsync a directory on Windows.
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(from, to, flags); err != nil {
		return &os.LinkError{Op: "rename", Old: source, New: destination, Err: err}
	}
	return nil
}

func windowsAtomicPath(path string) (*uint16, error) {
	if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		full, err := syscall.FullPath(path)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(full, `\\`) {
			path = `\\?\UNC\` + full[2:]
		} else {
			path = `\\?\` + full
		}
	}
	return windows.UTF16PtrFromString(path)
}
