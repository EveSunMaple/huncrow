// Package gitx runs Git commands for local working trees.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/wsl"
)

var (
	ErrGitMissing   = errors.New("gitx: git is not installed")
	ErrGitTooOld    = errors.New("gitx: git 2.25 or newer is required")
	ErrNotRepo      = errors.New("gitx: not a git repository")
	ErrLocked       = errors.New("gitx: the repository is locked by another git process")
	ErrAuthRequired = errors.New("gitx: authentication required")
	ErrPushed       = errors.New("gitx: the last commit has been pushed")
	ErrNoCommits    = errors.New("gitx: the repository has no commits")
	// ErrPushRejected reports that a push was rejected and the remote should be fetched first.
	ErrPushRejected = errors.New("gitx: the push was rejected; update first")
	// ErrConflicts reports that an operation stopped with conflicts to resolve.
	ErrConflicts = errors.New("gitx: the operation stopped with conflicts")
	// ErrNotFastForward reports that an update could not fast-forward the branch.
	ErrNotFastForward = errors.New("gitx: the branch cannot be fast-forwarded")
)

// Git describes an executable and the environment in which it runs. Treat its
// fields as immutable while its methods are in use.
type Git struct {
	Path, Version string
	Env           []string
	WSLDistro     string
	WSLPath       string
	extraEnv      []string // Git-specific overrides, also passed to Git inside WSL.
}

// Detect finds Git and checks that it meets the minimum supported version.
func Detect(env []string, path string) (Git, error) {
	return DetectContext(context.Background(), env, path)
}

// DetectContext finds Git and checks its version within ctx.
func DetectContext(ctx context.Context, env []string, path string) (Git, error) {
	var err error
	if path == "" {
		path, err = shellenv.LookPath(env, "git")
		if err != nil {
			return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
		}
	} else if path, err = fsutil.Abs(path); err != nil {
		return Git{}, err
	}
	git := Git{Path: path, Env: slices.Clone(env)}
	out, err := git.run(ctx, "", commandOptions{}, "--version")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
	}
	if err != nil {
		return git, err
	}
	git.Version, err = parseVersion(string(out))
	return git, err
}

// DetectWSLContext locates Git inside a WSL distribution via wsl.exe and
// checks that it meets the minimum supported version.
func DetectWSLContext(ctx context.Context, env []string, distro string) (Git, error) {
	wslPath := wsl.FindExecutable(env)
	if wslPath == "" {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, wsl.ErrNotInstalled)
	}
	return detectWSLWith(ctx, env, wslPath, distro)
}

func detectWSLWith(ctx context.Context, env []string, wslPath, distro string) (Git, error) {
	git := Git{
		Path:      "git",
		Env:       slices.Clone(env),
		WSLDistro: distro,
		WSLPath:   wslPath,
	}
	out, err := git.run(ctx, "", commandOptions{}, "--version")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
	}
	if err != nil {
		return git, err
	}
	git.Version, err = parseVersion(string(out))
	return git, err
}

func parseVersion(output string) (string, error) {
	fields := strings.Fields(output)
	if len(fields) < 3 || fields[0] != "git" || fields[1] != "version" {
		return "", fmt.Errorf("gitx: unexpected version output %q", output)
	}
	version := fields[2]
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return "", fmt.Errorf("gitx: invalid Git version %q", version)
	}
	major, majorErr := strconv.ParseUint(parts[0], 10, 32)
	minor, minorErr := strconv.ParseUint(parts[1], 10, 32)
	if majorErr != nil || minorErr != nil {
		return "", fmt.Errorf("gitx: invalid Git version %q", version)
	}
	if major < 2 || major == 2 && minor < 25 {
		return version, ErrGitTooOld
	}
	return version, nil
}

// Trasher moves a local file to the platform's trash.
type Trasher interface {
	Trash(path string) error
}

// Repo represents a Git working tree and is safe for concurrent use.
type Repo struct {
	git       Git
	root      string
	gitDir    string
	commonDir string
	trust     *WorkspaceIdentity

	settingsMu sync.RWMutex
	trasher    Trasher
	quarantine recovery.QuarantineFunc
	backupDir  string
}

// Open finds the working tree containing dir.
func (g Git) Open(dir string) (*Repo, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	dir, err = fsutil.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := g.revParsePath(dir, "--show-toplevel")
	if err != nil {
		return nil, err
	}
	gitDir, err := g.revParsePath(dir, "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	commonDir, err := g.revParsePath(dir, "--git-common-dir")
	if err != nil {
		return nil, err
	}
	commonDir, err = filepath.EvalSymlinks(commonDir)
	if err != nil {
		return nil, err
	}
	g.Env = slices.Clone(g.Env)
	return &Repo{git: g, root: root, gitDir: gitDir, commonDir: commonDir}, nil
}

func (g Git) revParsePath(dir, arg string) (string, error) {
	out, err := g.run(context.Background(), dir, commandOptions{}, "rev-parse", arg)
	if err != nil {
		return "", err
	}
	raw := strings.TrimSuffix(string(out), "\n")
	if raw == "" {
		return "", fmt.Errorf("gitx: rev-parse %s returned an empty path", arg)
	}
	return g.hostPath(dir, raw)
}

// Init initializes a working tree at dir.
func (g Git) Init(dir string) error {
	target, err := g.execHostPath(dir)
	if err != nil {
		return err
	}
	_, err = g.run(context.Background(), "", commandOptions{}, "init", "--", target)
	return err
}

// Root returns the absolute working-tree path.
func (r *Repo) Root() string { return r.root }

// GitDir returns the absolute directory holding per-worktree metadata.
func (r *Repo) GitDir() string { return r.gitDir }

// CommonDir returns the absolute directory holding shared Git refs and objects.
func (r *Repo) CommonDir() string { return r.commonDir }

// Keys exist only while a writer owns a lock. Closing its channel wakes callers
// which have been waiting for the same repository's shared Git directory.
var repoWriters sync.Map // map[string]chan struct{}

func (r *Repo) write(ctx context.Context, fn func() error) error {
	key := r.commonDir
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	done := make(chan struct{})
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		previous, loaded := repoWriters.LoadOrStore(key, done)
		if !loaded {
			defer func() {
				repoWriters.Delete(key)
				close(done)
			}()
			return fn()
		}
		select {
		case <-previous.(chan struct{}):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type commandOptions struct {
	stdin    io.Reader
	progress func(string)
	env      []string
	isPush   bool
}

func (r *Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runWith(ctx, commandOptions{}, args...)
}

func (r *Repo) runWith(ctx context.Context, opts commandOptions, args ...string) ([]byte, error) {
	if r.trust != nil {
		return r.git.runTrusted(ctx, *r.trust, r.root, opts, args...)
	}
	return r.git.run(ctx, r.root, opts, args...)
}

func parseWSLHostPath(p string) (wsl.Target, bool) {
	const extendedUNC = "//?/UNC/"
	if len(p) > len(extendedUNC) && strings.EqualFold(strings.ReplaceAll(p[:len(extendedUNC)], `\`, "/"), extendedUNC) {
		p = "//" + p[len(extendedUNC):]
	}
	return wsl.ParsePath(p)
}

func (g Git) execPath(p string) string {
	if g.WSLDistro == "" {
		return p
	}
	if target, ok := parseWSLHostPath(p); ok && strings.EqualFold(target.Distro, g.WSLDistro) {
		return target.LinuxPath
	}
	return p
}

func (g Git) execHostPath(p string) (string, error) {
	if g.WSLDistro == "" {
		return p, nil
	}
	linuxPath := g.execPath(p)
	if strings.HasPrefix(linuxPath, "//") || strings.ContainsRune(linuxPath, '\\') ||
		len(linuxPath) > 1 && linuxPath[1] == ':' {
		return "", fmt.Errorf("gitx: path %q is not accessible in WSL distribution %q", p, g.WSLDistro)
	}
	return linuxPath, nil
}

func checkWSLHostPath(raw string) error {
	if strings.ContainsRune(raw, '\\') {
		return fmt.Errorf("gitx: Linux path %q cannot be represented as a Windows path", raw)
	}
	return nil
}

func (g Git) hostPath(dir, raw string) (string, error) {
	if g.WSLDistro != "" {
		if err := checkWSLHostPath(raw); err != nil {
			return "", err
		}
		if !path.IsAbs(raw) {
			raw = path.Join(g.execPath(dir), raw)
		}
		return wsl.WindowsPath(g.WSLDistro, raw), nil
	}
	name := filepath.FromSlash(raw)
	if !filepath.IsAbs(name) {
		name = filepath.Join(dir, name)
	}
	return name, nil
}

func (g Git) nullDevice() string {
	if g.WSLDistro != "" {
		return "/dev/null"
	}
	return os.DevNull
}

func (g Git) run(ctx context.Context, dir string, opts commandOptions, args ...string) ([]byte, error) {
	env := slices.Concat([]string{
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GCM_INTERACTIVE=never", "GIT_ASKPASS=",
	}, g.extraEnv, opts.env)
	args = append([]string{"-c", "core.quotepath=false"}, args...)
	var cmd *exec.Cmd
	if g.WSLDistro != "" {
		linuxDir, err := g.execHostPath(dir)
		if err != nil {
			return nil, err
		}
		if linuxDir != "" && !path.IsAbs(linuxDir) {
			return nil, fmt.Errorf("gitx: WSL working directory %q must be absolute", dir)
		}
		wslCmd := make([]string, 0, 2+len(env)+len(args))
		wslCmd = append(wslCmd, "env")
		wslCmd = append(wslCmd, env...)
		wslCmd = append(wslCmd, g.Path)
		wslCmd = append(wslCmd, args...)
		cmd = exec.CommandContext(ctx, g.WSLPath, wsl.CommandArgs(g.WSLDistro, linuxDir, wslCmd...)...)
		cmd.Env = slices.Clone(g.Env)
	} else {
		cmd = exec.CommandContext(ctx, g.Path, args...)
		cmd.Dir = dir
		cmd.Env = slices.Concat(g.Env, env)
	}
	cmd.Stdin = opts.stdin
	// Descendants may retain the Git process's stdout and stderr pipes.
	cmd.WaitDelay = 250 * time.Millisecond
	configureProcess(cmd)

	var stdout bytes.Buffer
	stderr := progressWriter{progress: opts.progress}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	stderr.emit()
	if err != nil {
		return stdout.Bytes(), commandFailure(ctx, err, stderr.buffer.String(), opts.isPush)
	}
	return stdout.Bytes(), nil
}

func commandFailure(ctx context.Context, err error, stderr string, isPush bool) error {
	if exit, ok := err.(*exec.ExitError); ok {
		exit.Stderr = []byte(stderr)
	}
	if kind := gitErrorKind(stderr, isPush); kind != nil {
		err = fmt.Errorf("%w: %w", kind, err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w: %w", ctxErr, err)
	}
	if message := strings.TrimSpace(stderr); message != "" {
		return fmt.Errorf("gitx: %s: %w", message, err)
	}
	return fmt.Errorf("gitx: %w", err)
}

func gitErrorKind(stderr string, isPush bool) error {
	if isPush {
		if err := submodulePushError(stderr); err != nil {
			return err
		}
	}
	message := strings.ToLower(stderr)
	switch {
	case strings.Contains(message, "fatal: not a git repository"),
		strings.Contains(message, "fatal: this operation must be run in a work tree"):
		return ErrNotRepo
	case strings.Contains(message, "index.lock"),
		strings.Contains(message, "unable to create ") && strings.Contains(message, ".lock"):
		return ErrLocked
	case strings.Contains(message, "could not read username"),
		strings.Contains(message, "authentication failed"),
		strings.Contains(message, "terminal prompts disabled"),
		strings.Contains(message, "permission denied (publickey"):
		return ErrAuthRequired
	case isPush && (strings.Contains(message, "[rejected]") ||
		strings.Contains(message, "non-fast-forward") || strings.Contains(message, "fetch first")):
		return ErrPushRejected
	case strings.HasPrefix(stderr, "CONFLICT"), strings.Contains(stderr, "\nCONFLICT"),
		strings.Contains(message, "conflict ("),
		strings.Contains(message, "automatic merge failed"), strings.Contains(message, "could not apply"):
		return ErrConflicts
	case strings.Contains(message, "not possible to fast-forward"):
		return ErrNotFastForward
	default:
		return nil
	}
}

type progressWriter struct {
	buffer   bytes.Buffer
	line     []byte
	progress func(string)
}

func (w *progressWriter) Write(data []byte) (int, error) {
	n, err := w.buffer.Write(data)
	if w.progress == nil {
		return n, err
	}
	for len(data) > 0 {
		end := bytes.IndexAny(data, "\r\n")
		if end < 0 {
			w.line = append(w.line, data...)
			break
		}
		w.line = append(w.line, data[:end]...)
		w.emit()
		data = data[end+1:]
	}
	return n, err
}

func (w *progressWriter) emit() {
	if len(w.line) > 0 {
		w.progress(string(w.line))
		w.line = w.line[:0]
	}
}
