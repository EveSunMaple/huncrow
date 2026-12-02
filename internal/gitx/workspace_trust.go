package gitx

import (
	"context"
	"errors"
	"fmt"
	"github.com/Licoy/huncrow/internal/fsutil"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var ErrWorkspaceChanged = errors.New("gitx: workspace or Git directories changed")

// DirectoryIdentity binds a resolved path to the directory currently there.
type DirectoryIdentity struct {
	Path string
	File [2]uint64
}

// WorkspaceIdentity captures the scope of an explicit workspace trust decision.
type WorkspaceIdentity struct {
	Workspace, Worktree, GitDir, CommonDir DirectoryIdentity
}

// InspectWorkspace finds the Git worktree and metadata without executing Git.
func InspectWorkspace(path string) (WorkspaceIdentity, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return WorkspaceIdentity{}, err
	}
	root, err := identifyDirectory(abs)
	if err != nil {
		return WorkspaceIdentity{}, err
	}
	id := WorkspaceIdentity{Workspace: root}
	for dir := root.Path; ; dir = filepath.Dir(dir) {
		gitPath := filepath.Join(dir, ".git")
		if _, err := os.Lstat(gitPath); err == nil {
			return inspectRepository(id, dir, gitPath)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return id, err
		}
		if filepath.Dir(dir) == dir {
			return id, nil
		}
	}
}

func inspectRepository(id WorkspaceIdentity, tree, gitPath string) (WorkspaceIdentity, error) {
	var err error
	id.Worktree, err = identifyDirectory(tree)
	if err != nil {
		return id, err
	}
	gitPath, err = filepath.EvalSymlinks(gitPath)
	if err != nil {
		return id, err
	}
	info, err := os.Stat(gitPath)
	if err != nil {
		return id, err
	}
	if !info.IsDir() {
		target, err := readGitPointer(gitPath, "gitdir: ")
		if err != nil {
			return id, err
		}
		gitPath = pointerPath(tree, target)
	}
	id.GitDir, err = identifyDirectory(gitPath)
	if err != nil {
		return id, err
	}
	id.CommonDir = id.GitDir
	common, err := readGitPointer(filepath.Join(id.GitDir.Path, "commondir"), "")
	if errors.Is(err, fs.ErrNotExist) {
		return id, nil
	}
	if err != nil {
		return id, err
	}
	id.CommonDir, err = identifyDirectory(pointerPath(id.GitDir.Path, common))
	return id, err
}

func identifyDirectory(path string) (DirectoryIdentity, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return DirectoryIdentity{}, err
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return DirectoryIdentity{}, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return DirectoryIdentity{}, err
	}
	defer dir.Close()
	file, err := directoryID(dir)
	return DirectoryIdentity{Path: real, File: file}, err
}

func readGitPointer(path, prefix string) (string, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	file, _, err := fsutil.OpenRegular(parent, filepath.Base(path))
	if err != nil {
		return "", err
	}
	defer file.Close()
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), prefix)
	if !ok || len(data) > limit || target == "" || strings.ContainsAny(target, "\r\n\x00") {
		return "", fmt.Errorf("gitx: invalid metadata pointer %q", path)
	}
	return target, nil
}

func pointerPath(dir, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	return dir + string(filepath.Separator) + target
}

// Validate rechecks the trusted scope immediately before using it.
func (id WorkspaceIdentity) Validate() error {
	if id.Workspace.Path == "" {
		return ErrWorkspaceChanged
	}
	got, err := InspectWorkspace(id.Workspace.Path)
	if got != id || err != nil {
		return errors.Join(ErrWorkspaceChanged, err)
	}
	return nil
}

// OpenTrusted uses only explicitly approved Git directories.
func (g Git) OpenTrusted(ctx context.Context, id WorkspaceIdentity) (*Repo, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	if id.Worktree.Path == "" {
		return nil, ErrNotRepo
	}
	r := &Repo{git: g, root: id.Worktree.Path, gitDir: id.GitDir.Path, commonDir: id.CommonDir.Path, trust: &id}
	if _, err := r.run(ctx, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, err
	}
	return r, nil
}

// InitTrusted initializes the approved non-repository workspace itself.
func (g Git) InitTrusted(ctx context.Context, id WorkspaceIdentity) (WorkspaceIdentity, error) {
	if err := id.Validate(); err != nil {
		return WorkspaceIdentity{}, err
	}
	if id.Worktree.Path != "" {
		return WorkspaceIdentity{}, ErrWorkspaceChanged
	}
	g = g.withoutRepoOverrides()
	if _, err := g.run(ctx, id.Workspace.Path, commandOptions{}, "init", "--", "."); err != nil {
		return WorkspaceIdentity{}, err
	}
	next, err := InspectWorkspace(id.Workspace.Path)
	expected := filepath.Join(id.Workspace.Path, ".git")
	if err != nil || next.Workspace != id.Workspace || next.Worktree != id.Workspace ||
		next.GitDir.Path != expected || next.CommonDir != next.GitDir {
		return WorkspaceIdentity{}, errors.Join(ErrWorkspaceChanged, err)
	}
	return next, nil
}

// ListWorkspaceFiles asks Git to list paths relative to the approved workspace.
func (g Git) ListWorkspaceFiles(ctx context.Context, id WorkspaceIdentity) ([]byte, error) {
	return g.runTrusted(ctx, id, id.Workspace.Path, commandOptions{env: []string{"GIT_OPTIONAL_LOCKS=0"}},
		"ls-files", "-co", "--exclude-standard", "-z")
}

func (g Git) runTrusted(ctx context.Context, id WorkspaceIdentity, dir string, o commandOptions, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := id.Validate(); err != nil {
		return nil, err
	}
	g = g.withoutRepoOverrides()
	if g.WSLDistro != "" {
		o.env = append(slices.Clone(o.env), "GIT_COMMON_DIR="+g.execPath(id.CommonDir.Path))
		args = append([]string{"--git-dir=" + g.execPath(id.GitDir.Path), "--work-tree=" + g.execPath(id.Worktree.Path)}, args...)
	} else {
		g.Env = append(g.Env, "GIT_COMMON_DIR="+id.CommonDir.Path)
		args = append([]string{"--git-dir=" + id.GitDir.Path, "--work-tree=" + id.Worktree.Path}, args...)
	}
	return g.run(ctx, dir, o, args...)
}

func (g Git) withoutRepoOverrides() Git {
	env := make([]string, 0, len(g.Env))
	for _, item := range g.Env {
		key, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
			"GIT_NAMESPACE", "GIT_IMPLICIT_WORK_TREE", "GIT_QUARANTINE_PATH", "GIT_GRAFT_FILE",
			"GIT_SHALLOW_FILE":
			continue
		}
		env = append(env, item)
	}
	g.Env = env
	return g
}
