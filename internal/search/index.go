package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

const defaultMaxFiles = 200_000

var errIndexFull = errors.New("search: file index is full")

type IndexOptions struct {
	Workspace      *workspace.Workspace
	Exclude        []string
	UseIgnoreFiles bool
	Git            string
	GitBin         *gitx.Git
	GitTrust       *gitx.WorkspaceIdentity
	WorkspaceOnly  bool // Read ignore rules only inside the workspace.
	Env            []string
	MaxFiles       int // Zero uses 200,000 files.
}

type FileMatch struct {
	Path      string // Slash-separated path relative to the root.
	Score     int
	Positions []int // Byte offsets of matched characters in Path.
}

// Index is a concurrent-safe workspace file index.
type Index struct {
	root    string
	list    listOptions
	max     int
	initErr error

	write    sync.Mutex // Serializes a refresh with workspace change batches.
	resolved string

	mu        sync.RWMutex
	files     map[string]int // Path to the byte offset of its basename.
	recent    map[string]int // Newest path has the largest rank.
	dirty     bool
	truncated bool
}

func NewIndex(root string, o IndexOptions) *Index {
	absolute, rootErr := filepath.Abs(root)
	exclude, globErr := compileGlobs(o.Exclude)
	maxFiles := o.MaxFiles
	var limitErr error
	if maxFiles < 0 {
		limitErr = fmt.Errorf("search: negative file index limit %d", maxFiles)
	}
	if maxFiles == 0 {
		maxFiles = defaultMaxFiles
	}
	return &Index{
		root: absolute, max: maxFiles, initErr: errors.Join(rootErr, globErr, limitErr),
		list:  listOptions{exclude: exclude, useIgnoreFiles: o.UseIgnoreFiles, git: o.Git, gitBin: o.GitBin, trust: o.GitTrust, workspaceOnly: o.WorkspaceOnly, workspace: o.Workspace, env: slices.Clone(o.Env)},
		files: make(map[string]int), dirty: true,
	}
}

// Refresh rebuilds the file index, keeping the previous snapshot on failure.
func (ix *Index) Refresh(ctx context.Context) error {
	ix.write.Lock()
	defer ix.write.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if ix.initErr != nil {
		return ix.initErr
	}
	ws, err := searchWorkspace(ix.root, ix.list.workspace)
	if err != nil {
		return err
	}
	root := ws.Root()
	opts := ix.list
	opts.workspace = ws
	files := make(map[string]int)
	err = listFiles(ctx, root, opts, func(rel string) error {
		return addIndexedFile(files, rel, ix.max)
	})
	truncated := errors.Is(err, errIndexFull)
	if err != nil && !truncated {
		return err
	}

	ix.mu.Lock()
	defer ix.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	ix.resolved = root
	ix.files, ix.dirty, ix.truncated = files, false, truncated
	return nil
}

func addIndexedFile(files map[string]int, rel string, limit int) error {
	if len(files) == limit {
		if _, found := files[rel]; !found {
			return errIndexFull
		}
	}
	files[rel] = strings.LastIndexByte(rel, '/') + 1
	return nil
}

func (ix *Index) NeedsRefresh() bool {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.dirty
}

func (ix *Index) Truncated() bool {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.truncated
}

func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.files)
}

// SetRecent records existing or future file paths in most-recently-used order.
func (ix *Index) SetRecent(paths []string) {
	recent := make(map[string]int, len(paths))
	for i, name := range paths {
		if _, present := recent[name]; !present {
			recent[name] = len(paths) - i
		}
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.recent = recent
}
