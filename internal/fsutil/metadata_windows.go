package fsutil

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var copyFileEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileExW")

func openAtomicRegular(path string) (*os.File, error) {
	name, err := windowsAtomicPath(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open original", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func createAtomicStage(dir string, source atomicOriginal, perm fs.FileMode) (*os.File, func() error, error) {
	return createWindowsAtomicStage(dir, source, perm, nil)
}

func createWindowsAtomicStage(dir string, source atomicOriginal, perm fs.FileMode, target *rootWindowsTarget) (*os.File, func() error, error) {
	if source.file == nil && perm&0o077 != 0 {
		return createInheritedStage(dir, target)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	sid := user.User.Sid.String()
	stage, removeDir, err := privateStageDirectory(dir, sid, target)
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(stage, "data")
	cleanup := func() error {
		return errors.Join(removeAtomicStage(path), removeDir())
	}
	file, err := openWindowsStage(path, source, sid)
	if err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	return file, cleanup, nil
}

// createInheritedStage stages a new shared file beside its destination with the
// default security descriptor, so it inherits the directory's ACL exactly as a
// file created in place would. MoveFileEx keeps a file's security descriptor,
// so a file staged in the private directory would publish an owner-only,
// protected DACL that other accounts and sandboxed programs cannot read.
func createInheritedStage(dir string, target *rootWindowsTarget) (*os.File, func() error, error) {
	leaf := ".fsutil-write-" + rand.Text()
	path := filepath.Join(dir, leaf)
	if target != nil {
		handle, err := openWindowsRelative(target.parent, leaf, windowsRelativeOpen{
			access: windows.GENERIC_READ | windows.GENERIC_WRITE, disposition: windows.FILE_CREATE,
			options: windows.FILE_NON_DIRECTORY_FILE,
		})
		if err != nil {
			return nil, nil, err
		}
		file := os.NewFile(uintptr(handle), path)
		cleanup := func() error {
			if err := target.dir.Remove(leaf); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		// Check the parent handle again before publishing by name, as for the
		// private staging directory.
		if err := requireWindowsEntry(windows.Handle(target.parent.Fd()), dir, true); err != nil {
			return nil, nil, errors.Join(err, file.Close(), cleanup())
		}
		return file, cleanup, nil
	}
	name, err := windowsAtomicPath(path)
	if err != nil {
		return nil, nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, nil, &fs.PathError{Op: "open staging file", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), func() error { return removeAtomicStage(path) }, nil
}

func privateStageDirectory(dir, sid string, target *rootWindowsTarget) (string, func() error, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return "", nil, err
	}
	leaf := ".fsutil-write-" + rand.Text()
	path := filepath.Join(dir, leaf)
	if target != nil {
		handle, err := openWindowsRelative(target.parent, leaf, windowsRelativeOpen{
			access: windows.FILE_LIST_DIRECTORY, disposition: windows.FILE_CREATE,
			options: windows.FILE_DIRECTORY_FILE, security: sd,
		})
		if err != nil {
			return "", nil, err
		}
		cleanup := func() error {
			return errors.Join(windows.CloseHandle(handle), target.dir.Remove(leaf))
		}
		// The parent now contains the private staging directory. Check the
		// parent handle again before using file names with Win32 APIs.
		if err := requireWindowsEntry(windows.Handle(target.parent.Fd()), dir, true); err != nil {
			return "", nil, errors.Join(err, cleanup())
		}
		return path, cleanup, nil
	}
	name, err := windowsAtomicPath(path)
	if err != nil {
		return "", nil, err
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: sd}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	if err := windows.CreateDirectory(name, attributes); err != nil {
		return "", nil, &fs.PathError{Op: "create private staging directory", Path: path, Err: err}
	}
	return path, func() error { return os.Remove(path) }, nil
}

func openWindowsStage(path string, source atomicOriginal, sid string) (*os.File, error) {
	name, err := windowsAtomicPath(path)
	if err != nil {
		return nil, err
	}
	disposition := uint32(windows.CREATE_NEW)
	access := uint32(windows.GENERIC_READ | windows.GENERIC_WRITE)
	var security *windows.SecurityAttributes
	if source.file != nil {
		if err := copyWindowsMetadata(source, name); err != nil {
			return nil, err
		}
		if source.info.Mode().Perm()&0o222 == 0 {
			// The original remains read-only. Only the staged copy needs write access.
			if err := os.Chmod(path, 0o600); err != nil {
				return nil, err
			}
		}
		acls, err := windowsVolumeACLs(windows.Handle(source.file.Fd()))
		if err != nil {
			return nil, err
		}
		if acls {
			access |= windows.WRITE_DAC | windows.WRITE_OWNER
		}
		disposition = windows.OPEN_EXISTING
	} else {
		sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + sid + ")")
		if err != nil {
			return nil, err
		}
		security = &windows.SecurityAttributes{SecurityDescriptor: sd}
		security.Length = uint32(unsafe.Sizeof(*security))
	}
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		security, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open staging file", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), path)
	if source.file != nil {
		// Change the unnamed data stream without superseding the copied file.
		if err := file.Truncate(0); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return file, nil
}

func copyWindowsMetadata(source atomicOriginal, to *uint16) error {
	from, err := windowsAtomicPath(source.file.Name())
	if err != nil {
		return err
	}
	const copyFailIfExists = 0x1
	const copySymlink = 0x800
	ok, _, err := copyFileEx.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 0, 0, 0, copyFailIfExists|copySymlink)
	if ok == 0 {
		return &fs.PathError{Op: "copy extended attributes and streams", Path: source.file.Name(), Err: err}
	}
	return nil
}

func finishAtomicMetadata(file *os.File, source atomicOriginal, mode fs.FileMode) error {
	stage := windows.Handle(file.Fd())
	acls, err := windowsVolumeACLs(stage)
	if err != nil {
		return err
	}
	if source.file == nil {
		if mode&0o077 == 0 && !acls {
			return &fs.PathError{Op: "restrict access to a new file", Path: file.Name(), Err: errors.ErrUnsupported}
		}
		return file.Chmod(mode)
	}
	if err := file.Chmod(source.info.Mode().Perm()); err != nil {
		return err
	}
	if !acls {
		return nil
	}
	return copyWindowsSecurity(stage, windows.Handle(source.file.Fd()))
}

func windowsVolumeACLs(handle windows.Handle) (bool, error) {
	var flags uint32
	err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0)
	return flags&windows.FILE_PERSISTENT_ACLS != 0, err
}

func copyWindowsSecurity(stage, original windows.Handle) error {
	const ids = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION
	sd, err := windows.GetSecurityInfo(original, windows.SE_FILE_OBJECT, ids|windows.DACL_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	stageSD, err := windows.GetSecurityInfo(stage, windows.SE_FILE_OBJECT, ids)
	if err != nil {
		return err
	}
	flags, err := windowsSecurityFlags(sd, stageSD)
	if err != nil {
		return err
	}
	// SetSecurityInfo applies the inheritance model: it turns the original's
	// inherited ACEs into explicit ones and keeps those the stage inherited from
	// the private staging directory. SetKernelObjectSecurity stores the DACL and
	// its protected/auto-inherited control bits verbatim, so the published file
	// still inherits from its directory exactly as the original did.
	if err := windows.SetKernelObjectSecurity(stage, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		return err
	}
	flags &^= windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	group, _, err := sd.Group()
	if err != nil {
		return err
	}
	label, _, err := sd.SACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return err
	}
	if label != nil {
		flags |= windows.LABEL_SECURITY_INFORMATION
	}
	return setWindowsSecurity(flags, func(flags windows.SECURITY_INFORMATION) error {
		return windows.SetSecurityInfo(stage, windows.SE_FILE_OBJECT, flags, owner, group, nil, label)
	})
}

// setWindowsSecurity applies flags with set. A token may only assign itself or
// an owner-capable group as owner, so a file created by another account or by
// an elevated process (owned by Administrators) cannot pass its owner on to a
// non-elevated replacement. When the owner or primary group is rejected, the
// staged file keeps the current identity and still receives the DACL and label.
func setWindowsSecurity(flags windows.SECURITY_INFORMATION, set func(windows.SECURITY_INFORMATION) error) error {
	for {
		if flags == 0 {
			return nil
		}
		err := set(flags)
		switch {
		case flags&windows.OWNER_SECURITY_INFORMATION != 0 && errors.Is(err, windows.ERROR_INVALID_OWNER):
			flags &^= windows.OWNER_SECURITY_INFORMATION
		case flags&windows.GROUP_SECURITY_INFORMATION != 0 && errors.Is(err, windows.ERROR_INVALID_PRIMARY_GROUP):
			flags &^= windows.GROUP_SECURITY_INFORMATION
		default:
			return err
		}
	}
}

func windowsSecurityFlags(source, stage *windows.SECURITY_DESCRIPTOR) (windows.SECURITY_INFORMATION, error) {
	control, _, err := source.Control()
	if err != nil {
		return 0, err
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	for _, id := range []struct {
		flag windows.SECURITY_INFORMATION
		get  func(*windows.SECURITY_DESCRIPTOR) (*windows.SID, bool, error)
	}{
		{windows.OWNER_SECURITY_INFORMATION, (*windows.SECURITY_DESCRIPTOR).Owner},
		{windows.GROUP_SECURITY_INFORMATION, (*windows.SECURITY_DESCRIPTOR).Group},
	} {
		original, _, err := id.get(source)
		if err != nil {
			return 0, err
		}
		staged, _, err := id.get(stage)
		if err != nil {
			return 0, err
		}
		if !original.Equals(staged) {
			flags |= id.flag
		}
	}
	return flags, nil
}

func atomicMetadataVersion(file *os.File, _ fs.FileInfo) ([2]int64, error) {
	var info struct {
		CreationTime, AccessTime, WriteTime, ChangeTime int64
		Attributes                                      uint32
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return [2]int64{info.ChangeTime, int64(info.Attributes)}, err
}
