package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newTestGit(t *testing.T) Git {
	t.Helper()
	home := t.TempDir()
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "GIT_") || key == "HOME" || key == "XDG_CONFIG_HOME" || key == "USERPROFILE" {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(home, "absent-global-config"))
	git, err := Detect(env, "")
	if errors.Is(err, ErrGitMissing) || errors.Is(err, ErrGitTooOld) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return git
}

func newTestRepo(t *testing.T) *Repo {
	t.Helper()
	git := newTestGit(t)
	dir := filepath.Join(t.TempDir(), "repo")
	if err := git.Init(dir); err != nil {
		t.Fatal(err)
	}
	repo, err := git.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/main")
	repoGit(t, repo, "config", "user.name", "Gitx Author")
	repoGit(t, repo, "config", "user.email", "gitx@example.test")
	repoGit(t, repo, "config", "commit.gpgSign", "false")
	return repo
}

func repoGit(t *testing.T, repo *Repo, args ...string) []byte {
	t.Helper()
	out, err := repo.run(t.Context(), args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func putGitFile(t *testing.T, repo *Repo, path, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo.Root(), path), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if mode := os.Getenv("HUNCROW_GITX_TEST_HELPER"); mode != "" {
		os.Exit(runGitTestHelper(mode))
	}
	os.Exit(m.Run())
}

func runGitTestHelper(mode string) int {
	switch mode {
	case "version":
		fmt.Print(os.Getenv("HUNCROW_GITX_TEST_VERSION"))
	case "env":
		if !reflect.DeepEqual(os.Args[1:], []string{"-c", "core.quotepath=false", "sample"}) {
			fmt.Fprintln(os.Stderr, os.Args)
			return 1
		}
		for _, key := range []string{"GIT_TERMINAL_PROMPT", "LC_ALL", "GCM_INTERACTIVE", "GIT_ASKPASS", "GITX_VALUE"} {
			fmt.Println(os.Getenv(key))
		}
	case "status":
		if os.Getenv("GIT_OPTIONAL_LOCKS") != "0" {
			fmt.Fprintln(os.Stderr, "status may update the index")
			return 1
		}
		fmt.Print("# branch.oid (initial)\x00# branch.head main\x00")
	case "progress":
		fmt.Fprint(os.Stderr, "first\rsecond\r\n")
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Fprint(os.Stdout, string(data))
		fmt.Fprint(os.Stderr, "third\nlast")
		return 7
	case "error":
		fmt.Fprint(os.Stderr, os.Getenv("HUNCROW_GITX_TEST_ERROR"))
		return 13
	case "wait":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "HUNCROW_GITX_TEST_HELPER=hold-pipes")
		// The child outlives a cancelled parent on Windows; keep it out of the
		// test's TempDir so cleanup can remove the directory.
		child.Dir = os.TempDir()
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Fprintln(os.Stderr, "ready")
		time.Sleep(4 * time.Second)
		if err := child.Wait(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	case "hold-pipes":
		time.Sleep(4 * time.Second)
	case "wsl":
		return runWSLTestHelper()
	case "proxy-env":
		return runProxyGitTestHelper()
	case "proxy-diagnostic":
		return runGitProxyDiagnosticTestHelper()
	default:
		return 1
	}
	return 0
}

func gitTestHelper(t *testing.T, mode string, env ...string) Git {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Git{Path: path, Env: append([]string{"HUNCROW_GITX_TEST_HELPER=" + mode, "GORACE=atexit_sleep_ms=0"}, env...)}
}

func TestDetect(t *testing.T) {
	for _, test := range []struct {
		output, version string
		wantErr         error
	}{
		{output: "git version 2.24.9\n", version: "2.24.9", wantErr: ErrGitTooOld},
		{output: "git version 2.25.0.windows.1\n", version: "2.25.0.windows.1"},
		{output: "git version 2.50.1 (Apple Git-155)\n", version: "2.50.1"},
	} {
		t.Run(test.version, func(t *testing.T) {
			helper := gitTestHelper(t, "version", "HUNCROW_GITX_TEST_VERSION="+test.output)
			git, err := Detect(helper.Env, helper.Path)
			if !errors.Is(err, test.wantErr) || git.Path != helper.Path || git.Version != test.version {
				t.Fatalf("Detect = %+v, %v", git, err)
			}
			helper.Env[0] = "changed"
			if git.Env[0] == helper.Env[0] {
				t.Fatal("Git.Env aliases the caller's environment")
			}
		})
	}
	if _, err := Detect(nil, ""); !errors.Is(err, ErrGitMissing) {
		t.Fatalf("Detect without PATH: %v", err)
	}
	if _, err := Detect(nil, filepath.Join(t.TempDir(), "missing-executable")); !errors.Is(err, ErrGitMissing) {
		t.Fatalf("Detect explicit missing path: %v", err)
	}
}

func TestGitRunnerEnvironment(t *testing.T) {
	helper := gitTestHelper(t, "env", "GIT_TERMINAL_PROMPT=1", "LC_ALL=other",
		"GCM_INTERACTIVE=always", "GIT_ASKPASS=helper", "GITX_VALUE=first")
	out, err := helper.run(t.Context(), "", commandOptions{env: []string{"GITX_VALUE=last"}}, "sample")
	if err != nil || string(out) != "0\nC\nnever\n\nlast\n" {
		t.Fatalf("run = %q, %v", out, err)
	}
	repo := &Repo{git: gitTestHelper(t, "status", "GIT_OPTIONAL_LOCKS=1"), gitDir: t.TempDir()}
	if status, err := repo.Status(t.Context()); err != nil || status.Branch != "main" {
		t.Fatalf("Status = %+v, %v", status, err)
	}
}

func TestGitRunnerProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	first := make(chan struct{}, 1)
	inputDone := make(chan error, 1)
	go func() {
		defer writer.Close()
		select {
		case <-first:
			_, err := io.WriteString(writer, "stdin payload")
			inputDone <- err
		case <-ctx.Done():
			inputDone <- ctx.Err()
		}
	}()
	var progress []string
	options := commandOptions{stdin: reader, progress: func(line string) {
		progress = append(progress, line)
		if line == "first" {
			first <- struct{}{}
		}
	}}
	out, err := gitTestHelper(t, "progress").run(ctx, "", options, "clone")
	if inputErr := <-inputDone; inputErr != nil {
		t.Fatal(inputErr)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || string(exit.Stderr) != "first\rsecond\r\nthird\nlast" || string(out) != "stdin payload" {
		t.Fatalf("run = %q, %v", out, err)
	}
	if want := []string{"first", "second", "third", "last"}; !reflect.DeepEqual(progress, want) {
		t.Fatalf("progress = %#v, want %#v", progress, want)
	}
}

func TestGitRunnerErrors(t *testing.T) {
	for _, test := range []struct {
		message string
		wantErr error
	}{
		{"fatal: Unable to create '/repo/index.lock': File exists.", ErrLocked},
		{"error: Unable to create '/repo/refs/heads/main.lock': File exists.", ErrLocked},
		{"fatal: could not read Username for 'https://example.test': terminal prompts disabled", ErrAuthRequired},
		{"fatal: Authentication failed for 'https://example.test/'", ErrAuthRequired},
		{"git@example.test: Permission denied (publickey).", ErrAuthRequired},
	} {
		helper := gitTestHelper(t, "error", "HUNCROW_GITX_TEST_ERROR="+test.message)
		_, err := helper.run(t.Context(), "", commandOptions{}, "sample")
		if !hasExitCode(err, 13) || !errors.Is(err, test.wantErr) || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%s: %v", test.message, err)
		}
	}
}

func TestGitRunnerCancellationClosesInheritedPipes(t *testing.T) {
	ctx, timeout := context.WithTimeout(t.Context(), 2*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	options := commandOptions{progress: func(line string) {
		if line == "ready" {
			cancel()
		}
	}}
	started := time.Now()
	_, err := gitTestHelper(t, "wait").run(ctx, "", options, "sample")
	if !errors.Is(err, context.Canceled) || time.Since(started) >= 2*time.Second {
		t.Fatalf("cancelled run took %s: %v", time.Since(started), err)
	}
}

func TestOpenGitRepository(t *testing.T) {
	repo := newTestRepo(t)
	if repo.CommonDir() != repo.GitDir() {
		t.Fatalf("CommonDir = %q, want GitDir %q", repo.CommonDir(), repo.GitDir())
	}
	dir := filepath.Join(repo.Root(), "nested")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	opened, err := repo.git.Open(dir)
	if err != nil || opened.Root() != repo.Root() || opened.GitDir() != repo.GitDir() || opened.CommonDir() != repo.CommonDir() {
		t.Fatalf("Open = %+v, %v", opened, err)
	}
	if _, err := repo.git.Open(t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("Open outside working tree: %v", err)
	}
	_, err = repo.git.run(t.Context(), dir, commandOptions{}, "init", "--bare", "other.git")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.git.Open(filepath.Join(dir, "other.git")); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("Open bare repository: %v", err)
	}
}

func TestWriterSerializesLinkedWorktrees(t *testing.T) {
	repo := newTestRepo(t)
	if err := repo.Commit(t.Context(), "root", CommitOptions{AllowEmpty: true}); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(t.TempDir(), "linked")
	repoGit(t, repo, "worktree", "add", "-b", "linked", linkedDir)
	linked, err := repo.git.Open(linkedDir)
	if err != nil {
		t.Fatalf("Open linked working tree = %+v, %v", linked, err)
	}
	if want := filepath.Join(repo.GitDir(), "worktrees", "linked"); linked.GitDir() != want {
		t.Fatalf("linked GitDir = %q, want %q", linked.GitDir(), want)
	}
	if linked.CommonDir() != repo.GitDir() {
		t.Fatalf("linked CommonDir = %q, want main GitDir %q", linked.CommonDir(), repo.GitDir())
	}
	putGitFile(t, linked, "example", "content")
	err = repo.write(t.Context(), func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		return linked.Stage(ctx, "example")
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stage while the shared repository is locked = %v", err)
	}
	if err := linked.Stage(t.Context(), "example"); err != nil {
		t.Fatal(err)
	}
}
