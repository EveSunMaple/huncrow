package gitx

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testWSLRepo = `\\wsl.localhost\Ubuntu\home\user\repo`
const testWSLLinuxRepo = "/home/user/repo"
const testWSLOID = "aabbccddeeffaabbccddeeffaabbccddeeffaabb"
const testWSLScriptEnv = "HUNCROW_GITX_WSL_SCRIPT"

type wslTestCall struct {
	Args, Env []string
	Stdout    string
}

type wslTestScript struct {
	Dir   string
	Calls []wslTestCall
}

// runWSLTestHelper answers wrapped Git commands and checks their arguments.
func runWSLTestHelper() int {
	args := os.Args[1:]
	idx := slices.Index(args, "-e")
	if idx < 0 {
		return 2
	}
	wrapper, inner := args[:idx], args[idx+1:]
	if script := os.Getenv(testWSLScriptEnv); script != "" {
		return runScriptedWSLTestHelper(script, wrapper, inner)
	}
	if slices.Contains(inner, "--version") {
		fmt.Print("git version 2.43.0\n")
		return 0
	}
	if slices.Contains(inner, "--show-toplevel") {
		want := []string{"-d", "Ubuntu", "--cd", "/home/eazed/proj/sub"}
		if !slices.Equal(wrapper, want) {
			fmt.Fprintln(os.Stderr, "unexpected wsl wrapper:", strings.Join(wrapper, " "))
			return 3
		}
		if len(inner) == 0 || inner[0] != "env" || !slices.Contains(inner, "GIT_TERMINAL_PROMPT=0") {
			fmt.Fprintln(os.Stderr, "unexpected inner command:", strings.Join(inner, " "))
			return 4
		}
		fmt.Print("/home/eazed/proj\n")
		return 0
	}
	return 1
}

func runScriptedWSLTestHelper(raw string, wrapper, inner []string) int {
	var script wslTestScript
	if err := json.Unmarshal([]byte(raw), &script); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 5
	}
	wantWrapper := []string{"-d", "Ubuntu", "--cd", script.Dir}
	gitIndex := slices.Index(inner, "git")
	if !slices.Equal(wrapper, wantWrapper) || gitIndex < 1 || inner[0] != "env" {
		fmt.Fprintf(os.Stderr, "unexpected WSL invocation: %q -e %q\n", wrapper, inner)
		return 6
	}
	env, args := inner[1:gitIndex], inner[gitIndex+1:]
	for _, call := range script.Calls {
		if !slices.Equal(args, append([]string{"-c", "core.quotepath=false"}, call.Args...)) {
			continue
		}
		for _, entry := range call.Env {
			if !slices.Contains(env, entry) {
				fmt.Fprintf(os.Stderr, "missing %q in WSL Git environment %q\n", entry, env)
				return 7
			}
		}
		fmt.Print(call.Stdout)
		return 0
	}
	fmt.Fprintf(os.Stderr, "unexpected WSL Git arguments %q\n", args)
	return 8
}

func scriptedWSLGit(t *testing.T, linuxDir string, calls ...wslTestCall) Git {
	t.Helper()
	script, err := json.Marshal(wslTestScript{Dir: linuxDir, Calls: calls})
	if err != nil {
		t.Fatal(err)
	}
	helper := gitTestHelper(t, "wsl", testWSLScriptEnv+"="+string(script))
	return Git{Path: "git", Version: "2.43.0", Env: helper.Env, WSLDistro: "Ubuntu", WSLPath: helper.Path}
}

func TestGitWSLCommandAndRevParse(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "HUNCROW_GITX_TEST_HELPER=wsl")

	g, err := detectWSLWith(t.Context(), env, exe, "Ubuntu")
	if err != nil {
		t.Fatalf("detectWSLWith: %v", err)
	}
	if g.Version != "2.43.0" || g.WSLDistro != "Ubuntu" || g.Path != "git" {
		t.Fatalf("detected git = %+v", g)
	}

	got, err := g.revParsePath(`\\wsl.localhost\Ubuntu\home\eazed\proj\sub`, "--show-toplevel")
	if err != nil {
		t.Fatalf("revParsePath: %v", err)
	}
	if want := `\\wsl.localhost\Ubuntu\home\eazed\proj`; got != want {
		t.Fatalf("revParsePath = %q, want %q", got, want)
	}

	if got, want := g.execPath(`\\wsl.localhost\Ubuntu\home\eazed\proj`), "/home/eazed/proj"; got != want {
		t.Fatalf("execPath = %q, want %q", got, want)
	}
	if got, want := g.execPath(`C:\Users\eazed`), `C:\Users\eazed`; got != want {
		t.Fatalf("execPath(non-WSL) = %q, want %q", got, want)
	}
	if got, err := g.execHostPath(`\\?\UNC\wsl.localhost\Ubuntu\home\eazed\proj`); err != nil || got != "/home/eazed/proj" {
		t.Fatalf("execHostPath(extended UNC) = %q, %v", got, err)
	}
	if got, err := g.hostPath(testWSLRepo, `/home/user/repo/literal\backslash`); err == nil {
		t.Fatalf("hostPath accepted a POSIX path containing a literal backslash: %q", got)
	}
}

func TestGitWSLLineCommands(t *testing.T) {
	const scratch = `\\wsl.localhost\Ubuntu\home\user\repo\.git\line conversion`
	for _, objectDir := range []string{".git/objects", testWSLLinuxRepo + "/.git/objects"} {
		t.Run(objectDir, func(t *testing.T) {
			g := scriptedWSLGit(t, testWSLLinuxRepo,
				wslTestCall{Args: []string{"-c", "core.hooksPath=/dev/null", "-c", noFileMonitor,
					"update-index", "--force-remove", "--", "text.txt"}},
				wslTestCall{Args: []string{"-c", "core.hooksPath=/dev/null", "-c", noFileMonitor,
					"-c", "core.splitIndex=false", "-c", "core.sparseCheckout=false", "cat-file", "blob", ":0:text.txt"},
					Env: []string{
						"GIT_OBJECT_DIRECTORY=" + testWSLLinuxRepo + "/.git/line conversion/objects",
						"GIT_ALTERNATE_OBJECT_DIRECTORIES=\"" + testWSLLinuxRepo + "/.git/objects\"",
						"GIT_INDEX_FILE=" + testWSLLinuxRepo + "/.git/line conversion/index",
					}},
			)
			r := &Repo{git: g, root: testWSLRepo}
			if err := r.writeLineIndex(t.Context(), "text.txt", lineFile{}); err != nil {
				t.Fatal(err)
			}
			env, err := r.lineConversionEnv(scratch, objectDir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.runLineConversion(t.Context(), commandOptions{env: env}, "cat-file", "blob", ":0:text.txt"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGitWSLLineConversionScratch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a literal UNC-like directory name in a temporary local filesystem")
	}
	t.Chdir(t.TempDir())
	gitDir := testWSLRepo + `\.git`
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	g := scriptedWSLGit(t, testWSLLinuxRepo,
		wslTestCall{Args: []string{"rev-parse", "--git-path", "objects"}, Stdout: ".git/objects\n"},
		wslTestCall{Args: []string{"-c", noFileMonitor, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", "text.txt", ".gitattributes"}},
	)
	r := &Repo{git: g, root: testWSLRepo, gitDir: gitDir}
	_, err := r.withLineConversion(t.Context(), "text.txt", func(opts commandOptions) ([]byte, error) {
		entries, err := os.ReadDir(gitDir)
		if err != nil {
			return nil, err
		}
		if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "huncrow-line-conversion-") {
			return nil, fmt.Errorf("unexpected line conversion scratch entries: %v", entries)
		}
		dir := testWSLLinuxRepo + "/.git/" + entries[0].Name()
		if !slices.Contains(opts.env, "GIT_INDEX_FILE="+dir+"/index") {
			return nil, fmt.Errorf("unexpected line conversion environment: %q", opts.env)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(gitDir); err != nil || len(entries) != 0 {
		t.Fatalf("scratch directory remained after use: %v, %v", entries, err)
	}
}

func TestGitWSLInteractiveRebase(t *testing.T) {
	args := interactiveRebaseArgs("", nil, false)
	g := scriptedWSLGit(t, testWSLLinuxRepo, wslTestCall{Args: args, Env: []string{
		"HUNCROW_REBASE_TODO=" + testWSLLinuxRepo + "/.git/rebase input/todo",
		"HUNCROW_REBASE_FILES=" + testWSLLinuxRepo + "/.git/rebase input/messages",
	}})
	r := &Repo{git: g, root: testWSLRepo, gitDir: t.TempDir()}
	const input = testWSLRepo + `\.git\rebase input`
	if err := r.runInteractiveRebase(t.Context(), input+`\todo`, input+`\messages`, args); err != nil {
		t.Fatal(err)
	}
}

func TestGitWSLWorktrees(t *testing.T) {
	const linked = "/home/user/linked tree"
	const linkedUNC = `\\wsl.localhost\Ubuntu\home\user\linked tree`
	const porcelain = "worktree " + testWSLLinuxRepo + "\x00HEAD " + testWSLOID + "\x00branch refs/heads/main\x00\x00" +
		"worktree " + linked + "\x00HEAD " + testWSLOID + "\x00branch refs/heads/topic\x00\x00"
	g := scriptedWSLGit(t, testWSLLinuxRepo,
		wslTestCall{Args: []string{"worktree", "list", "--porcelain", "-z"}, Stdout: porcelain},
		wslTestCall{Args: []string{"show-ref", "--verify", "--quiet", "--", "refs/heads/topic"}},
		wslTestCall{Args: []string{"worktree", "add", "--", linked, "topic"}},
		wslTestCall{Args: []string{"worktree", "add", "-b", "topic", "--", linked, "HEAD"}},
		wslTestCall{Args: []string{"worktree", "lock", "--", linked}},
		wslTestCall{Args: []string{"worktree", "unlock", "--", linked}},
		wslTestCall{Args: []string{"worktree", "remove", "--force", "--", linked}},
	)
	r := &Repo{git: g, root: testWSLRepo, commonDir: testWSLRepo + `\.git`}
	ctx := t.Context()
	trees, err := r.Worktrees(ctx)
	want := []Worktree{{Path: testWSLRepo, Branch: "main", Head: testWSLOID, Main: true},
		{Path: linkedUNC, Branch: "topic", Head: testWSLOID}}
	if err != nil || !slices.Equal(trees, want) {
		t.Fatalf("Worktrees = %+v, %v, want %+v", trees, err, want)
	}
	if err := r.AddWorktree(ctx, linkedUNC, "topic", false, ""); err != nil {
		t.Fatalf("adding an existing branch: %v", err)
	}
	if err := r.AddWorktree(ctx, linkedUNC, "topic", true, ""); err != nil {
		t.Fatalf("creating a branch: %v", err)
	}
	for _, lock := range []bool{true, false} {
		if err := r.LockWorktree(ctx, trees[1].Path, lock); err != nil {
			t.Fatalf("LockWorktree(%v): %v", lock, err)
		}
	}
	if err := r.RemoveWorktree(ctx, trees[1].Path, true); err != nil {
		t.Fatal(err)
	}
}

func TestGitWSLSubmoduleHeadIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a local temporary filesystem with POSIX paths")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child, childGit := filepath.Join(dir, "child"), filepath.Join(dir, "child", ".git")
	if err := os.MkdirAll(childGit, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	g := scriptedWSLGit(t, child, wslTestCall{
		Args:   []string{"--git-dir=" + childGit, "--work-tree=" + child, "rev-parse", "--verify", "--quiet", "HEAD"},
		Env:    []string{"GIT_OPTIONAL_LOCKS=0", "GIT_COMMON_DIR=" + childGit},
		Stdout: testWSLOID + "\n",
	})
	r := &Repo{git: g, root: dir}
	if head, err := r.submoduleHead(t.Context(), root, "child"); err != nil || head != testWSLOID {
		t.Fatalf("submoduleHead = %q, %v, want %q", head, err, testWSLOID)
	}
}
