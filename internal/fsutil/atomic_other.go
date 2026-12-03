//go:build !windows

package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func (pathAtomicTarget) stageInfo(path string) (fs.FileInfo, error) {
	return os.Stat(path)
}

func publishFile(source, destination string, o AtomicWriteOptions) (err error) {
	parent, _ := filepath.Split(destination)
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	if o.BeforeCommit != nil {
		if err := o.BeforeCommit(); err != nil {
			return err
		}
	}
	if o.NoReplace {
		// Linking publishes the fully synced inode without replacing any entry.
		if err := os.Link(source, destination); err != nil {
			return err
		}
		err = os.Remove(source)
	} else if err := os.Rename(source, destination); err != nil {
		return err
	}
	if syncErr := dir.Sync(); syncErr != nil {
		err = errors.Join(err, fmt.Errorf("sync parent after publishing %q: %w", destination, syncErr))
	}
	return err
}
