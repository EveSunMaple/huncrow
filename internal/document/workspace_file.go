package document

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// File encapsulates a path and its original access scope. A nil Workspace
// denotes a document the user explicitly opened outside workspace navigation.
type File struct {
	Path      string
	Workspace *workspace.Workspace
}

// Load identifies and decodes the file within its original access scope.
func (f File) Load(o LoadOptions) (*Doc, error) {
	if f.Workspace == nil {
		return Load(f.Path, o)
	}
	root, name, err := f.Workspace.FileRoot(f.Path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entry := rootFile{root, name}
	doc, err := loadFile(f.Path, o, func(_ int64) (*os.File, fs.FileInfo, error) { return entry.open() }, entry.readOnly)
	if err == nil {
		doc.Stamp.WorkspaceTarget = name
	}
	return doc, err
}

// Check compares scoped files without following a newly redirected link.
func (f File) Check(stamp Stamp) (State, error) {
	if f.Workspace == nil {
		return Check(f.Path, stamp)
	}
	if stamp.Sum == ([32]byte{}) {
		root, name, err := f.Workspace.FileRoot(f.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return Deleted, nil
		}
		if err != nil {
			return Modified, err
		}
		info, err := root.Lstat(name)
		err = errors.Join(err, root.Close())
		if errors.Is(err, fs.ErrNotExist) {
			return Deleted, nil
		}
		if err != nil {
			return Modified, err
		}
		if name == stamp.WorkspaceTarget && info.Mode().IsRegular() && metadataMatches(info, stamp) {
			return Unchanged, nil
		}
		return Modified, nil
	}
	current, err := f.Stat()
	if errors.Is(err, fs.ErrNotExist) {
		return Deleted, nil
	}
	if err != nil {
		return Modified, err
	}
	if current.WorkspaceTarget != stamp.WorkspaceTarget || current.Size != stamp.Size ||
		current.Sum != stamp.Sum {
		return Modified, nil
	}
	return Unchanged, nil
}

// Stat computes the current fingerprint using only the scoped file handle.
func (f File) Stat() (_ Stamp, err error) {
	if f.Workspace == nil {
		return Stat(f.Path)
	}
	root, name, err := f.Workspace.FileRoot(f.Path)
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	file, info, err := (rootFile{root, name}).open()
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	s, err := stampContents(file, info)
	s.WorkspaceTarget = name
	return s, err
}

// Save writes text atomically within the file's original access scope.
func (f File) Save(text string, enc Encoding, eol EOL, expect Stamp, o SaveOptions) (_ Stamp, err error) {
	if f.Workspace == nil {
		return Save(f.Path, text, enc, eol, expect, o)
	}
	data, err := prepareSaveBytes(text, enc, eol, expect, o)
	if err != nil {
		return Stamp{}, err
	}
	root, target, err := f.Workspace.FileRoot(f.Path)
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	create := o.createsFile(expect)
	if !f.matchesTarget(expect, target, create) {
		return Stamp{}, ErrConflict
	}
	parent, name := filepath.Dir(target), filepath.Base(target)
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	locked, err := dir.Open(".")
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, locked.Close()) }()
	unlock, err := lockSaveDirectory(locked)
	if err != nil {
		return Stamp{}, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	info, err := locked.Stat()
	if err != nil {
		return Stamp{}, err
	}
	written, err := fsutil.WriteRootAtomic(dir, name, data, fsutil.AtomicWriteOptions{
		Perm: newFileMode, NoReplace: create,
		BeforeCommit: func() error {
			if err := f.checkScopedSave(dir, name, target, info, expect, enc, o, create); err != nil {
				return err
			}
			if o.Context != nil {
				return o.Context.Err()
			}
			return nil
		},
	})
	if err != nil {
		return Stamp{}, saveCommitError(err)
	}
	return Stamp{Size: int64(len(data)), ModTime: written.ModTime(), Sum: sha256.Sum256(data), WorkspaceTarget: target}, nil
}

func (f File) matchesTarget(s Stamp, target string, create bool) bool {
	if s.WorkspaceTarget != "" {
		return s.WorkspaceTarget == target
	}
	// Older drafts have no recorded target. They may only save to their
	// original direct path, even when the user elects to keep their version.
	absolute := f.Path
	if !filepath.IsAbs(absolute) {
		absolute = filepath.Join(f.Workspace.Root(), absolute)
	}
	return filepath.Join(f.Workspace.Root(), target) == absolute && (create || s != (Stamp{}))
}

func (f File) checkScopedSave(dir *os.Root, name, target string, expectedParent fs.FileInfo, stamp Stamp, enc Encoding, o SaveOptions, create bool) (err error) {
	current, resolved, err := f.Workspace.FileRoot(f.Path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, current.Close()) }()
	if resolved != target {
		return ErrConflict
	}
	parent, err := current.Stat(filepath.Dir(target))
	if err != nil {
		return err
	}
	if !os.SameFile(parent, expectedParent) {
		return ErrConflict
	}
	if create {
		_, err := dir.Lstat(name)
		if err == nil {
			return fs.ErrExist
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	entry := rootFile{dir, name}
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if o.Force {
			return nil
		}
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrConflict
	}
	file, opened, err := entry.open()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if !os.SameFile(info, opened) {
		return ErrConflict
	}
	if err := checkSaveContents(file, opened, stamp, enc, o); err != nil {
		return err
	}
	readOnly, err := entry.readOnly(info.Mode())
	return checkWriteAccess(f.Path, readOnly, err)
}

type rootFile struct {
	root *os.Root
	name string
}

func (f rootFile) open() (*os.File, fs.FileInfo, error) {
	file, info, err := fsutil.OpenRegular(f.root, f.name)
	if errors.Is(err, fsutil.ErrNotRegular) {
		err = errors.Join(ErrNotText, err)
	}
	return file, info, err
}

func (f rootFile) readOnly(mode fs.FileMode) (bool, error) {
	if mode.Perm()&0o222 == 0 {
		return true, nil
	}
	file, _, err := fsutil.OpenRegularForWrite(f.root, f.name)
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, file.Close()
}
