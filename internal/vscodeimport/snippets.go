package vscodeimport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func readSnippets(ctx context.Context, s *Source, userDir string) {
	if ctx.Err() != nil {
		return
	}
	dir, err := filepath.Abs(filepath.Join(userDir, "snippets"))
	if err != nil {
		s.addProblem("snippets", err)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.addProblem("snippets", err)
		}
		return
	}
	s.snippetsDir = dir
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if entry.Type().IsRegular() {
			switch filepath.Ext(entry.Name()) {
			case ".json", ".code-snippets":
				s.snippets = append(s.snippets, entry.Name())
			}
		}
	}
}

func (result *Result) importSnippets(ctx context.Context, src *Source, destination string) {
	if len(src.snippets) == 0 {
		return
	}
	if destination == "" {
		result.addError(PartSnippets, errors.New("snippets directory is empty"))
		return
	}
	from, err := os.OpenRoot(src.snippetsDir)
	if err != nil {
		result.addError(PartSnippets, err)
		return
	}
	defer func() { result.addError(PartSnippets, from.Close()) }()
	if err := os.MkdirAll(destination, 0o700); err != nil {
		result.addError(PartSnippets, err)
		return
	}
	to, err := os.OpenRoot(destination)
	if err != nil {
		result.addError(PartSnippets, err)
		return
	}
	defer func() { result.addError(PartSnippets, to.Close()) }()
	for _, name := range src.snippets {
		if ctx.Err() != nil {
			return
		}
		switch err := copySnippet(ctx, from, to, name); {
		case err == nil:
			result.SnippetsAdded++
		case errors.Is(err, fs.ErrExist):
			result.SnippetsSkipped++
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return
		default:
			result.addError(PartSnippets, fmt.Errorf("%s: %w", name, err))
		}
	}
}

func copySnippet(ctx context.Context, from, to *os.Root, name string) error {
	if _, err := to.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return fs.ErrExist
		}
		return err
	}
	data, err := readSnippet(from, name)
	if err != nil {
		return err
	}
	_, err = fsutil.WriteRootAtomic(to, name, data, fsutil.AtomicWriteOptions{
		Perm: 0o600, NoReplace: true, BeforeCommit: ctx.Err,
	})
	return err
}

func readSnippet(root *os.Root, name string) (_ []byte, err error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fsutil.ErrNotRegular
	}
	file, opened, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if !os.SameFile(info, opened) {
		return nil, errors.New("snippet source changed while opening")
	}
	return io.ReadAll(file)
}
