package gitx

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/workspace"
)

// CloneOptions selects the initial branch, shallow history, and submodule checkout.
// CloneOptions values are safe to share.
type CloneOptions struct {
	Branch            string
	Depth             int
	RecurseSubmodules bool
}

// Clone clones url into a missing or empty directory. Clones to the same path
// are serialized. A progress callback must not start a clone to that path.
func (g Git) Clone(ctx context.Context, url, dir string, o CloneOptions, progress func(string)) error {
	if url == "" || strings.IndexByte(url, 0) >= 0 || dir == "" || strings.IndexByte(dir, 0) >= 0 {
		return errors.New("gitx: clone requires a valid source and destination")
	}
	if o.Branch != "" {
		if err := validateRefArgument(o.Branch); err != nil {
			return err
		}
	}
	url, err := g.cloneSource(url)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(dir)
	if err == nil {
		target, err = resolveRepoPath(target)
	}
	if err != nil {
		return err
	}
	if _, err := g.execHostPath(target); err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if target == parent {
		return fmt.Errorf("gitx: cannot clone into filesystem root %q", target)
	}
	// Before the repository exists, the destination path is the write key.
	lock := Repo{commonDir: target}
	return lock.write(ctx, func() error {
		return g.withoutRepoOverrides().clone(ctx, url, target, o, progress)
	})
}

func (g Git) cloneSource(url string) (string, error) {
	if g.WSLDistro != "" && (strings.HasPrefix(url, "/") || strings.HasPrefix(url, `\`)) {
		return g.execRemotePath(url)
	}
	source, err := absoluteCloneSource(url)
	if err != nil {
		return "", err
	}
	return g.execRemotePath(source)
}

func absoluteCloneSource(url string) (string, error) {
	if filepath.IsAbs(url) {
		return url, nil
	}
	if !strings.ContainsRune(url, ':') {
		return filepath.Abs(url)
	}
	// Git prefers a local repository over SCP syntax when both are possible.
	for _, candidate := range []string{url, url + ".git", url + ".bundle"} {
		if _, err := os.Stat(candidate); err == nil {
			return filepath.Abs(url)
		}
	}
	return url, nil
}

func (g Git) clone(ctx context.Context, url, target string, o CloneOptions, progress func(string)) error {
	dir, name := filepath.Dir(target), filepath.Base(target)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	original, err := emptyCloneDestination(parent, name)
	if err != nil {
		return err
	}
	root := parent
	if original != nil {
		root, err = parent.OpenRoot(name)
		if err != nil {
			return err
		}
		defer root.Close()
		if err := unchangedCloneDirectory(root, original); err != nil {
			return err
		}
	}
	work, err := workspace.Open(root.Name(), workspace.Options{})
	if err != nil {
		return err
	}
	return g.stageClone(ctx, cloneRequest{url, name, original, o, progress}, root, work)
}

type cloneRequest struct {
	url, name string
	original  fs.FileInfo
	options   CloneOptions
	progress  func(string)
}

func (g Git) stageClone(ctx context.Context, request cloneRequest, root *os.Root, work *workspace.Workspace) (err error) {
	stage := ".huncrow-clone-" + rand.Text()
	if err := root.Mkdir(stage, 0o700); err != nil {
		return err
	}
	checkout := filepath.Join(stage, "repo")
	preserve := false
	defer func() {
		if !preserve {
			// The held root still refers to the same directory if it was moved.
			err = errors.Join(err, root.RemoveAll(stage))
		}
	}()

	args := []string{"clone", "--progress"}
	if request.options.Branch != "" {
		args = append(args, "--branch="+request.options.Branch)
	}
	if request.options.Depth > 0 {
		// Git's local hardlink fast path ignores depth.
		args = append(args, "--no-local", "--depth="+strconv.Itoa(request.options.Depth))
	}
	if request.options.RecurseSubmodules {
		args = append(args, "--recurse-submodules")
		if request.options.Depth > 0 {
			args = append(args, "--shallow-submodules")
		}
	}
	// With the destination relative to the subprocess working directory,
	// Git's own cleanup cannot recreate a target that was renamed away.
	if err := root.Mkdir(checkout, 0o777); err != nil {
		return err
	}
	_, err = g.run(ctx, filepath.Join(root.Name(), checkout), commandOptions{progress: request.progress, network: true}, append(args, "--", request.url, ".")...)
	if request.original != nil {
		err = errors.Join(err, unchangedCloneDirectory(root, request.original))
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if request.original == nil {
		return work.Rename(checkout, request.name)
	}
	preserve, err = publishCloneEntries(root, work, checkout)
	return err
}

func unchangedCloneDirectory(root *os.Root, original fs.FileInfo) error {
	current, err := os.Stat(root.Name())
	if err != nil || !os.SameFile(original, current) {
		return errors.Join(ErrWorkspaceChanged, err)
	}
	held, err := root.Stat(".")
	if err != nil || !os.SameFile(original, held) {
		return errors.Join(ErrWorkspaceChanged, err)
	}
	return nil
}

func publishCloneEntries(root *os.Root, work *workspace.Workspace, checkout string) (preserve bool, err error) {
	destination, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false, err
	}
	if len(destination) != 1 || destination[0].Name() != filepath.Dir(checkout) {
		return false, fmt.Errorf("gitx: clone destination %q is not empty: %w", root.Name(), fs.ErrExist)
	}
	items, err := fs.ReadDir(root.FS(), filepath.ToSlash(checkout))
	if err != nil {
		return false, err
	}
	// Publish .git only once the entire working tree is in place.
	slices.SortStableFunc(items, func(a, b fs.DirEntry) int {
		switch {
		case a.Name() == ".git" && b.Name() != ".git":
			return 1
		case a.Name() != ".git" && b.Name() == ".git":
			return -1
		default:
			return 0
		}
	})
	for i, item := range items {
		if err := installCloneEntry(root, work, checkout, item); err != nil {
			if i > 0 {
				// Another process could already have changed a published entry.
				// Keep both locations available for recovery.
				return true, fmt.Errorf("gitx: partial clone publication in %q, remaining files at %q: %w",
					root.Name(), filepath.Join(root.Name(), checkout), err)
			}
			return false, err
		}
	}
	return false, nil
}

func installCloneEntry(root *os.Root, work *workspace.Workspace, checkout string, item fs.DirEntry) error {
	src := filepath.Join(checkout, item.Name())
	if item.Type()&fs.ModeSymlink == 0 {
		return work.Rename(src, item.Name())
	}
	// Workspace.Rename validates the link's target against the workspace.
	// Create the link verbatim and exclusively, including external links.
	target, err := root.Readlink(src)
	if err != nil {
		return err
	}
	return root.Symlink(target, item.Name())
}

func emptyCloneDestination(parent *os.Root, name string) (fs.FileInfo, error) {
	entry, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, fmt.Errorf("gitx: clone destination %q: %w", name, fs.ErrExist)
	}
	file, err := parent.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(entry, info) {
		return nil, ErrWorkspaceChanged
	}
	if _, err := file.Readdirnames(1); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("gitx: clone destination %q is not empty: %w", name, fs.ErrExist)
	}
	return info, nil
}
