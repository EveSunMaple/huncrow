package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

type rootWindowsTarget struct {
	pathAtomicTarget
	dir    *os.Root
	parent *os.File
}

func writeRootAtomic(dir *os.Root, name string, data []byte, o AtomicWriteOptions) (_ fs.FileInfo, err error) {
	parent, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	path, err := filepath.Abs(dir.Name())
	if err != nil {
		return nil, err
	}
	release, err := pinWindowsDirectoryPath(path, parent)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, release()) }()
	return writeAtomic(rootWindowsTarget{pathAtomicTarget(filepath.Join(path, name)), dir, parent}, data, o)
}

func (t rootWindowsTarget) openRegular() (*os.File, error) {
	path := string(t.pathAtomicTarget)
	handle, err := openWindowsRelative(t.parent, filepath.Base(path), windowsRelativeOpen{
		access: windows.GENERIC_READ, disposition: windows.FILE_OPEN, options: windows.FILE_NON_DIRECTORY_FILE,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if err := requireWindowsEntry(handle, path, false); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func (t rootWindowsTarget) createStage(source atomicOriginal, perm fs.FileMode) (*os.File, func() error, error) {
	return createWindowsAtomicStage(filepath.Dir(string(t.pathAtomicTarget)), source, perm, &t)
}

type windowsRelativeOpen struct {
	access, disposition, options uint32
	security                     *windows.SECURITY_DESCRIPTOR
}

func openWindowsRelative(parent *os.File, leaf string, o windowsRelativeOpen) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(leaf)
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()), ObjectName: name,
		Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: o.security,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, o.access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{},
		nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, o.disposition,
		o.options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if status, ok := err.(windows.NTStatus); ok {
		err = status.Errno()
	}
	if err != nil {
		return 0, &fs.PathError{Op: "open relative entry", Path: leaf, Err: err}
	}
	return handle, nil
}

// CopyFileEx and MoveFileEx take paths. Keep each directory open without
// FILE_SHARE_DELETE and check the final directory against the rooted handle
// before letting either API use those names.
func pinWindowsDirectoryPath(path string, parent *os.File) (_ func() error, err error) {
	want, err := parent.Stat()
	if err != nil {
		return nil, err
	}
	var directories []string
	for p := path; ; p = filepath.Dir(p) {
		directories = append(directories, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	slices.Reverse(directories)
	var pins []*os.File
	release := func() (err error) {
		for i := len(pins) - 1; i >= 0; i-- {
			err = errors.Join(err, pins[i].Close())
		}
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, release())
		}
	}()
	for _, p := range directories {
		file, err := pinWindowsDirectory(p)
		if err != nil {
			return nil, err
		}
		pins = append(pins, file)
	}
	info, err := pins[len(pins)-1].Stat()
	if err == nil && !os.SameFile(want, info) {
		err = ErrDestinationChanged
	}
	return release, err
}

func pinWindowsDirectory(path string) (*os.File, error) {
	name, err := windowsAtomicPath(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "pin directory", Path: path, Err: err}
	}
	if err := requireWindowsEntry(handle, path, true); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(handle))
	}
	return os.NewFile(uintptr(handle), path), nil
}

func requireWindowsEntry(handle windows.Handle, path string, directory bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return &fs.PathError{Op: "inspect entry", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return &fs.PathError{Op: "inspect entry", Path: path, Err: ErrDestinationChanged}
	}
	return nil
}
