package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const openWindowsVersion = 1

// openWindows is the record of the workspace windows left open at quit.
type openWindows struct {
	Version int      `json:"version"`
	Folders []string `json:"folders"` // From the least to the most recently active.
}

// OpenWindows returns the workspace roots of the windows left open at the
// last quit, from the least to the most recently active. Relative, duplicate
// and vanished roots are skipped, and at most [RecentLimit] are returned. A
// missing or invalid record yields none.
func OpenWindows(dir string) []string {
	data, err := os.ReadFile(openWindowsPath(dir))
	if err != nil {
		return nil
	}
	var rec openWindows
	if json.Unmarshal(data, &rec) != nil || rec.Version != openWindowsVersion {
		return nil
	}
	roots := make([]string, 0, min(len(rec.Folders), RecentLimit))
	for _, root := range rec.Folders {
		if len(roots) == RecentLimit {
			break
		}
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		root = filepath.Clean(root)
		if slices.ContainsFunc(roots, func(r string) bool { return fsutil.EqualPath(r, root) }) {
			continue
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		roots = append(roots, root)
	}
	return roots
}

// SaveOpenWindows records the workspace roots of the open windows, from the
// least to the most recently active, for [OpenWindows]. No roots removes the
// record.
func SaveOpenWindows(dir string, roots []string) error {
	if len(roots) == 0 {
		return removeFile(openWindowsPath(dir))
	}
	return writeJSON(openWindowsPath(dir), openWindows{Version: openWindowsVersion, Folders: roots})
}

func openWindowsPath(dir string) string {
	return filepath.Join(dir, "open-windows.json")
}
