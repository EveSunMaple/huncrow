package search

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/workspace"
)

type listOptions struct {
	exclude        globs
	useIgnoreFiles bool
	git            string
	gitBin         *gitx.Git
	trust          *gitx.WorkspaceIdentity
	workspaceOnly  bool
	workspace      *workspace.Workspace
	env            []string
}

func listFiles(ctx context.Context, root string, o listOptions, visit func(rel string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if (o.git != "" || o.gitBin != nil) && o.trust != nil {
		if o.trust.Workspace.Path != root {
			return gitx.ErrWorkspaceChanged
		}
		if o.trust.Worktree.Path != "" {
			gitBin := gitx.Git{Path: o.git, Env: o.env}
			if o.gitBin != nil {
				gitBin = *o.gitBin
			}
			output, err := gitBin.ListWorkspaceFiles(ctx, *o.trust)
			if err == nil {
				return visitGitPaths(ctx, root, string(output), o, visit)
			}
			if errors.Is(err, gitx.ErrWorkspaceChanged) || ctx.Err() != nil {
				return err
			}
		}
	} else if o.git != "" && !o.workspaceOnly {
		repo, err := findGitRoot(root)
		if err != nil {
			return err
		}
		if repo != "" {
			output, err := gitFiles(ctx, root, o)
			if err == nil {
				return visitGitPaths(ctx, root, string(output), o, visit)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
	return walkFiles(ctx, root, ".", o, visit)
}

func gitFiles(ctx context.Context, root string, o listOptions) ([]byte, error) {
	executable := o.git
	if !filepath.IsAbs(executable) {
		// Never resolve a bare name against the workspace: a file named git
		// in an untrusted folder must not run.
		found, err := shellenv.LookPath(o.env, executable)
		if err != nil {
			return nil, err
		}
		executable = found
	}
	cmd := exec.CommandContext(ctx, executable, "ls-files", "-co", "--exclude-standard", "-z")
	cmd.Dir = root
	cmd.Env = append(append([]string(nil), o.env...), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	hideConsole(cmd)
	return cmd.Output()
}

func visitGitPaths(ctx context.Context, root, output string, o listOptions, visit func(rel string) error) (err error) {
	listing, err := openFileListing(ctx, root, o, true, visit)
	if err != nil {
		return err
	}
	defer listing.close(&err)
	dirs := gitDirectories{listing: listing, cached: make(map[string]map[string]fs.FileMode)}
	for rel := range strings.SplitSeq(output, "\x00") {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validListedPath(rel) || o.exclude.matchesPath(rel, false) {
			continue
		}
		dir, name := path.Split(rel)
		entries, err := dirs.entries(path.Clean(dir))
		if err != nil {
			return err
		}
		mode, ok := entries[name]
		if !ok || !mode.IsRegular() {
			continue
		}
		delete(entries, name) // Unmerged index stages may repeat a path.
		if err := listing.visitFile(rel); err != nil {
			return err
		}
	}
	return nil
}

type gitDirectories struct {
	listing fileListing
	cached  map[string]map[string]fs.FileMode
}

func (d gitDirectories) entries(rel string) (map[string]fs.FileMode, error) {
	if entries, ok := d.cached[rel]; ok {
		return entries, nil
	}
	if rel != "." {
		parent, err := d.entries(path.Dir(rel))
		if err != nil {
			return nil, err
		}
		if !parent[path.Base(rel)].IsDir() {
			d.cached[rel] = nil
			return nil, nil
		}
	}
	if skip, err := d.listing.skipped(rel, true); skip || err != nil {
		d.cached[rel] = nil
		return nil, err
	}
	file, err := d.listing.files.Open(filepath.FromSlash(rel))
	if missingEntry(err) {
		d.cached[rel] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, readErr := file.ReadDir(-1)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, err
	}
	modes := make(map[string]fs.FileMode, len(entries))
	for _, entry := range entries {
		modes[entry.Name()] = entry.Type()
	}
	d.cached[rel] = modes
	return modes, nil
}

func validListedPath(rel string) bool {
	if rel == "." || path.Clean(rel) != rel || !filepath.IsLocal(filepath.FromSlash(rel)) || filepath.ToSlash(rel) != rel {
		return false
	}
	for component := range strings.SplitSeq(rel, "/") {
		if strings.EqualFold(component, ".git") {
			return false
		}
	}
	return true
}

type fileListing struct {
	ctx     context.Context
	files   *os.Root
	exclude globs
	ignore  *ignoreMatcher
	visit   func(string) error
}

func listingRoot(root string, ws *workspace.Workspace) (*os.Root, error) {
	if ws == nil {
		return os.OpenRoot(root)
	}
	files, _, err := ws.FileRoot(".")
	return files, err
}

func openFileListing(ctx context.Context, root string, o listOptions, gitOnly bool, visit func(string) error) (fileListing, error) {
	files, err := listingRoot(root, o.workspace)
	if err != nil {
		return fileListing{}, err
	}
	listing := fileListing{ctx: ctx, files: files, exclude: o.exclude, visit: visit}
	if o.useIgnoreFiles {
		if o.workspaceOnly || o.trust != nil {
			var ignoreFiles *os.Root
			ignoreFiles, err = files.OpenRoot(".")
			if err == nil {
				listing.ignore = workspaceIgnoreMatcher(ignoreFiles, gitOnly)
			}
		} else {
			listing.ignore, err = newIgnoreMatcher(root, gitOnly)
		}
		if err != nil {
			return fileListing{}, errors.Join(err, files.Close())
		}
	}
	return listing, nil
}

func (l fileListing) close(err *error) {
	closeErr := l.files.Close()
	if l.ignore != nil {
		closeErr = errors.Join(closeErr, l.ignore.close())
	}
	if *err == nil {
		*err = closeErr
	}
}

func walkFiles(ctx context.Context, root, start string, o listOptions, visit func(rel string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if start != "." && !validListedPath(start) {
		return nil
	}
	listing, err := openFileListing(ctx, root, o, false, visit)
	if err != nil {
		return err
	}
	defer listing.close(&err)
	if start != "." {
		dir, err := listing.existingDir(start)
		if err != nil || !dir {
			return err
		}
	}
	return listing.walkDir(start)
}

func (l fileListing) existingDir(rel string) (bool, error) {
	var name string
	for component := range strings.SplitSeq(rel, "/") {
		name = filepath.Join(name, component)
		info, err := l.files.Lstat(name)
		if missingEntry(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, nil
		}
	}
	return true, nil
}

func (l fileListing) walkDir(rel string) error {
	if err := l.ctx.Err(); err != nil {
		return err
	}
	if skip, err := l.skipped(rel, true); skip || err != nil {
		return err
	}
	dir, err := l.files.Open(filepath.FromSlash(rel))
	if rel != "." && missingEntry(err) {
		return nil
	}
	if err != nil {
		return err
	}
	err = l.walkChildren(rel, dir)
	closeErr := dir.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (l fileListing) walkChildren(parent string, dir *os.File) error {
	const batchSize = 128
	for {
		entries, err := dir.ReadDir(batchSize)
		for _, entry := range entries {
			if err := l.ctx.Err(); err != nil {
				return err
			}
			if strings.EqualFold(entry.Name(), ".git") {
				continue
			}
			if err := l.visitEntry(path.Join(parent, entry.Name()), entry); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return l.ctx.Err()
		}
		if err != nil {
			return err
		}
	}
}

func (l fileListing) visitEntry(rel string, entry fs.DirEntry) error {
	if entry.IsDir() {
		return l.walkDir(rel)
	}
	if entry.Type().IsRegular() && !l.exclude.matchesPath(rel, false) {
		return l.visitFile(rel)
	}
	return nil
}

func (l fileListing) visitFile(rel string) error {
	if l.ignore != nil {
		if skip, err := l.ignore.ignored(rel, false); skip || err != nil {
			return err
		}
	}
	return l.visit(rel)
}

func (l fileListing) skipped(rel string, isDir bool) (bool, error) {
	if l.exclude.matchesPath(rel, isDir) {
		return true, nil
	}
	if l.ignore != nil {
		return l.ignore.ignored(rel, isDir)
	}
	return false, nil
}
