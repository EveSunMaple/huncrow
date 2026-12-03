package snippets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func snippetDirectory(d Dirs, level Level) (string, error) {
	dir := d.LevelDir(level)
	if dir != "" {
		return filepath.Abs(dir)
	}
	switch level {
	case LevelBuiltin:
		return "", ErrReadOnly
	case LevelProject:
		return "", ErrNoProject
	default:
		return "", fmt.Errorf("snippet directory unavailable for level %d: %w", level, fs.ErrInvalid)
	}
}

func openSnippetDir(d Dirs, level Level, create bool) (*os.Root, error) {
	dir, err := snippetDirectory(d, level)
	if err != nil {
		return nil, err
	}
	if level == LevelUser {
		return openUserSnippetDir(dir, create)
	}
	parent, err := openProjectSnippetParent(filepath.Dir(dir), create)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return openProjectSnippetComponent(parent, filepath.Base(dir), create)
}

func openProjectSnippetParent(dir string, create bool) (*os.Root, error) {
	workspace := filepath.Dir(dir)
	if create {
		if err := os.MkdirAll(workspace, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openProjectSnippetComponent(root, filepath.Base(dir), create)
}

func openUserSnippetDir(path string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open snippets directory", Path: path, Err: fs.ErrInvalid}
	}
	return checkOpenDir(info, func() (*os.Root, error) { return os.OpenRoot(path) })
}

func openProjectSnippetComponent(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open snippets directory", Path: filepath.Join(parent.Name(), name), Err: fs.ErrInvalid}
	}
	return checkOpenDir(info, func() (*os.Root, error) { return parent.OpenRoot(name) })
}

func checkOpenDir(want fs.FileInfo, open func() (*os.Root, error)) (*os.Root, error) {
	root, err := open()
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err == nil && !os.SameFile(want, info) {
		err = fsutil.ErrDestinationChanged
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

func readSnippetFile(root *os.Root, name string) ([]byte, fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, &fs.PathError{Op: "read snippet file", Path: name, Err: fsutil.ErrNotRegular}
	}
	file, opened, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, nil, errors.Join(fsutil.ErrDestinationChanged, file.Close())
	}
	data, err := io.ReadAll(file)
	return data, info, errors.Join(err, file.Close())
}

type snippetFile struct {
	path  string
	level Level
	root  *os.Root
	info  fs.FileInfo // nil when the file doesn't exist
	doc   document
}

var errInvalidSnippetDocument = errors.New("invalid snippets file")

func openSnippetFile(d Dirs, level Level, path string) (snippetFile, error) {
	file := snippetFile{path: path, level: level}
	root, err := openSnippetDir(d, level, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return snippetFile{}, err
	}
	source := []byte("{\n}\n")
	if root != nil {
		file.root = root
		data, info, err := readSnippetFile(root, filepath.Base(path))
		switch {
		case err == nil:
			source, file.info = data, info
		case !errors.Is(err, fs.ErrNotExist):
			return snippetFile{}, errors.Join(err, root.Close())
		}
	}
	file.doc, err = parseDocument(source)
	if err != nil {
		return snippetFile{}, errors.Join(fmt.Errorf("%w: %w", errInvalidSnippetDocument, err), file.close())
	}
	return file, nil
}

func (f snippetFile) close() error {
	if f.root != nil {
		return f.root.Close()
	}
	return nil
}

func (f snippetFile) check() error {
	current, info, err := readSnippetFile(f.root, filepath.Base(f.path))
	if errors.Is(err, fs.ErrNotExist) {
		if f.info == nil {
			return nil
		}
		return ErrConflict
	}
	if errors.Is(err, fsutil.ErrNotRegular) || errors.Is(err, fsutil.ErrDestinationChanged) {
		return errors.Join(ErrConflict, err)
	}
	if err != nil {
		return err
	}
	if f.info == nil || !os.SameFile(f.info, info) || !bytes.Equal(f.doc.source, current) {
		return ErrConflict
	}
	return nil
}

func (f snippetFile) write(ctx context.Context, data []byte, alsoCheck func() error) (fs.FileInfo, error) {
	mode := fs.FileMode(0o600)
	if f.level == LevelProject {
		mode = 0o644
	}
	info, err := fsutil.WriteRootAtomic(f.root, filepath.Base(f.path), data, fsutil.AtomicWriteOptions{
		Perm:      mode,
		NoReplace: f.info == nil,
		BeforeCommit: func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := f.check(); err != nil {
				return err
			}
			if alsoCheck != nil {
				return alsoCheck()
			}
			return nil
		},
	})
	if errors.Is(err, fsutil.ErrDestinationChanged) || f.info == nil && errors.Is(err, fs.ErrExist) {
		return info, errors.Join(ErrConflict, err)
	}
	return info, err
}

func (target snippetFile) moveFrom(ctx context.Context, source snippetFile, index int, added, removed []byte) error {
	info, err := target.write(ctx, added, source.check)
	if err != nil {
		return errors.Join(err, target.rollback(ctx, source, index, info, added))
	}
	published := target
	published.info, published.doc.source = info, added
	if _, err := source.write(ctx, removed, published.check); err != nil {
		return errors.Join(err, target.rollback(ctx, source, index, info, added))
	}
	return nil
}

// Atomic writes can report errors after publication. Revert only the exact
// staged file while the source still contains the original snippet.
func (target snippetFile) rollback(ctx context.Context, source snippetFile, index int, staged fs.FileInfo, added []byte) error {
	if staged == nil {
		return nil
	}
	name := filepath.Base(target.path)
	current, info, err := readSnippetFile(target.root, name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(info, staged) {
		return nil
	}
	if err == nil && !bytes.Equal(current, added) {
		err = ErrConflict
	}
	if err != nil {
		return fmt.Errorf("verify rollback of %q: %w", target.path, err)
	}
	// An initially missing target uses the empty document as its original.
	// Publishing it with the same checks avoids deleting a concurrent edit.
	original := target.doc.source
	target.doc.source, target.info = current, info
	if _, err := target.write(context.WithoutCancel(ctx), original, func() error {
		return source.checkSnippet(index)
	}); err != nil {
		return fmt.Errorf("restore %q: %w", target.path, err)
	}
	return nil
}

func (f snippetFile) checkSnippet(index int) error {
	property := f.doc.properties[index]
	original, err := decodeSnippet(property.name, property.value, f.level, f.path)
	if err != nil {
		return err
	}
	current, _, err := readSnippetFile(f.root, filepath.Base(f.path))
	if err == nil {
		f.doc, err = parseDocument(current)
	}
	if err == nil {
		_, err = f.previous(original)
	}
	if err != nil {
		return fmt.Errorf("cannot confirm original snippet in %q: %w", f.path, err)
	}
	return nil
}
