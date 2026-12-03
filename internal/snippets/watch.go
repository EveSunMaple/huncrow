package snippets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// WatchDir returns the absolute path of an existing snippet directory after
// applying the same checks as Load. A missing or unconfigured directory, or
// the built-in level, yields an empty path with false and no error.
func WatchDir(d Dirs, level Level) (string, bool, error) {
	switch level {
	case LevelBuiltin:
		return "", false, nil
	case LevelUser, LevelProject:
		if d.LevelDir(level) == "" {
			return "", false, nil
		}
	}
	return watchPath(openSnippetDir(d, level, false))
}

// ProjectParent returns the absolute path of an existing .huncrow directory
// after applying the same checks as Load. The snippets child need not exist.
// A missing workspace or .huncrow directory yields an empty path with false.
func ProjectParent(d Dirs) (string, bool, error) {
	if d.ProjectRoot == "" {
		return "", false, nil
	}
	dir, err := snippetDirectory(d, LevelProject)
	if err != nil {
		return "", false, err
	}
	return watchPath(openProjectSnippetParent(filepath.Dir(dir), false))
}

func watchPath(root *os.Root, err error) (string, bool, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if err := root.Close(); err != nil {
		return "", false, err
	}
	return root.Name(), true, nil
}
