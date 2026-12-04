package gitx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func draftForTest(t *testing.T, repo *Repo, options CommitDraftOptions) CommitDraftContext {
	t.Helper()
	draft, err := repo.CommitDraftContext(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func assertDraftText(t *testing.T, text string, contains, excludes []string) {
	t.Helper()
	for _, s := range contains {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q", s)
		}
	}
	for _, s := range excludes {
		if strings.Contains(text, s) {
			t.Errorf("unexpected %q", s)
		}
	}
}

func assertEmptyDraft(t *testing.T, repo *Repo, options CommitOptions) {
	t.Helper()
	_, err := repo.CommitDraftContext(t.Context(), CommitDraftOptions{Commit: options, MaxBytes: 4096})
	if !errors.Is(err, ErrNoCommitChanges) {
		t.Fatalf("empty draft error = %v", err)
	}
}

func TestCommitDraftScope(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "edit.txt", "first\n"+strings.Repeat("context\n", 10)+"last\n")
	putGitFile(t, repo, "remove.txt", "remove-me\n")
	repoGit(t, repo, "add", "--all")
	repoGit(t, repo, "commit", "-m", "base")
	putGitFile(t, repo, "untracked.txt", "untracked-message\n")
	assertEmptyDraft(t, repo, CommitOptions{})
	assertEmptyDraft(t, repo, CommitOptions{All: true})
	if err := os.Remove(filepath.Join(repo.Root(), "remove.txt")); err != nil {
		t.Fatal(err)
	}
	assertEmptyDraft(t, repo, CommitOptions{})
	deleted := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, Commit: CommitOptions{All: true}})
	assertDraftText(t, deleted.Manifest, []string{`D "remove.txt"`}, nil)
	assertDraftText(t, deleted.Patch, []string{"-remove-me"}, []string{"untracked-message"})
	putGitFile(t, repo, "remove.txt", "remove-me\n")

	putGitFile(t, repo, "edit.txt", "staged-A\n"+strings.Repeat("context\n", 10)+"last\n")
	putGitFile(t, repo, "new.txt", "index-version\n")
	repoGit(t, repo, "add", "edit.txt", "new.txt")
	putGitFile(t, repo, "edit.txt", "staged-A\n"+strings.Repeat("context\n", 10)+"worktree-B\n")
	putGitFile(t, repo, "new.txt", "worktree-version\n")
	putGitFile(t, repo, "intent.txt", "intent-to-add\n")
	repoGit(t, repo, "add", "-N", "intent.txt")
	repoGit(t, repo, "rm", "remove.txt")
	putGitFile(t, repo, "remove.txt", "untracked-replacement\n")

	options := CommitDraftOptions{MaxBytes: 8192}
	cached := draftForTest(t, repo, options)
	assertDraftText(t, cached.Patch, []string{"+staged-A", "+index-version", "-remove-me"},
		[]string{"worktree-B", "worktree-version", "intent-to-add", "untracked-message", "untracked-replacement"})
	options.Commit.All = true
	all := draftForTest(t, repo, options)
	assertDraftText(t, all.Patch, []string{"+staged-A", "+worktree-B", "+worktree-version", "+intent-to-add", "-remove-me"},
		[]string{"index-version", "untracked-message", "untracked-replacement"})
	repoGit(t, repo, "commit", "-a", "-m", "all")
	actual := repoGit(t, repo, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "HEAD^", "HEAD", "--")
	if all.Patch != string(actual) || all.Files != 4 || cached.Files != 3 {
		t.Fatalf("draft differs from commit -a: got %d files and %d patch bytes, want 4 files and %d patch bytes",
			all.Files, len(all.Patch), len(actual))
	}
	committed := string(repoGit(t, repo, "show", "HEAD:edit.txt"))
	putGitFile(t, repo, "edit.txt", "staged but reverted in worktree\n")
	repoGit(t, repo, "add", "edit.txt")
	putGitFile(t, repo, "edit.txt", committed)
	assertEmptyDraft(t, repo, CommitOptions{All: true})
}

func TestCommitDraftAmend(t *testing.T) {
	t.Run("root and first parent", testDraftAmendHistory)
	t.Run("cross-platform paths and modes", testDraftPathsAndModes)
	t.Run("Unix worktree path spellings", testDraftUnixPaths)
	t.Run("rename into directory replacing source", testDraftNestedRename)
	t.Run("unborn and unreadable HEAD", testDraftUnreadableHead)
	t.Run("unmerged index", testDraftConflict)
}

func testDraftNestedRename(t *testing.T) {
	repo := newTestRepo(t)
	before := draftRenameLines("context", "context", 0)
	child := draftRenameLines("childxx", "context", 5)
	sibling := draftRenameLines("sibling", "context", 15)
	putGitFile(t, repo, "tree", before)
	putGitFile(t, repo, "other", child)
	repoGit(t, repo, "add", "--all")
	repoGit(t, repo, "commit", "-m", "base")
	repoGit(t, repo, "rm", "tree", "other")
	if err := os.Mkdir(filepath.Join(repo.Root(), "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	putGitFile(t, repo, "tree/child", child)
	putGitFile(t, repo, "tree/sibling", sibling)
	repoGit(t, repo, "add", "tree")
	assertDraftRenames(t, repo, `"tree" -> "tree/sibling"`, `"other" -> "tree/child"`, "+sibling 000")
	repoGit(t, repo, "commit", "-m", "move into directory")
	repoGit(t, repo, "rm", "-r", "tree")
	putGitFile(t, repo, "tree", before)
	putGitFile(t, repo, "other", child)
	repoGit(t, repo, "add", "--all")
	assertDraftRenames(t, repo, `"tree/sibling" -> "tree"`, `"tree/child" -> "other"`, "-sibling 000")
}

func draftRenameLines(first, rest string, change int) string {
	var b strings.Builder
	for i := range 100 {
		word := rest
		if i < change {
			word = first
		}
		fmt.Fprintf(&b, "%s %03d\n", word, i)
	}
	return b.String()
}

func assertDraftRenames(t *testing.T, repo *Repo, rename, sibling, line string) {
	t.Helper()
	for _, all := range []bool{false, true} {
		draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, Commit: CommitOptions{All: all}})
		assertDraftText(t, draft.Manifest, []string{rename, sibling}, nil)
		assertDraftText(t, draft.Patch, []string{line}, []string{"childxx"})
		if draft.Files != 2 {
			t.Fatalf("rename count = %d", draft.Files)
		}
	}
}

func testDraftAmendHistory(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "root.txt", "root-data\n")
	repoGit(t, repo, "add", "--all")
	options := CommitDraftOptions{MaxBytes: 8192}
	first := draftForTest(t, repo, options)
	repoGit(t, repo, "commit", "-m", "root")
	options.Commit.Amend = true
	root := draftForTest(t, repo, options)
	if first.Patch != root.Patch || root.Files != 1 {
		t.Fatal("first commit and message-only root amend have different material")
	}
	putGitFile(t, repo, "second.txt", "original-second\n")
	repoGit(t, repo, "add", "--all")
	repoGit(t, repo, "commit", "-m", "second")
	putGitFile(t, repo, "second.txt", "worktree-only during amend\n")
	messageOnly := draftForTest(t, repo, options)
	assertDraftText(t, messageOnly.Patch, []string{"+original-second"}, []string{"root-data", "worktree-only"})
	putGitFile(t, repo, "second.txt", "amended-second\n")
	repoGit(t, repo, "add", "second.txt")
	amended := draftForTest(t, repo, options)
	assertDraftText(t, amended.Patch, []string{"+amended-second"}, []string{"original-second"})
	repoGit(t, repo, "rm", "-f", "second.txt")
	assertEmptyDraft(t, repo, options.Commit)

	shallow := filepath.Join(t.TempDir(), "shallow")
	repoGit(t, repo, "clone", "--no-local", "--depth=1", repo.Root(), shallow)
	clone, err := repo.git.Open(shallow)
	if err != nil {
		t.Fatal(err)
	}
	_, err = clone.CommitDraftContext(t.Context(), options)
	if err == nil || errors.Is(err, ErrNoCommitChanges) || !strings.Contains(err.Error(), "resolve amend first parent tree") {
		t.Fatalf("missing shallow parent error = %v", err)
	}
}

func testDraftPathsAndModes(t *testing.T) {
	repo := newTestRepo(t)
	repoGit(t, repo, "config", "core.fileMode", "false")
	putGitFile(t, repo, "original", strings.Repeat("rename data\n", 12))
	putGitFile(t, repo, "gone", "deleted-data\n")
	putGitFile(t, repo, "script", "script-content\n")
	repoGit(t, repo, "add", "--all")
	repoGit(t, repo, "commit", "-m", "base")

	destination := "名 space [brackets].txt"
	repoGit(t, repo, "mv", "original", destination)
	repoGit(t, repo, "rm", "gone")
	repoGit(t, repo, "update-index", "--chmod=+x", "script")
	for _, all := range []bool{false, true} {
		draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, Commit: CommitOptions{All: all}})
		assertDraftText(t, draft.Manifest, []string{`R100 "original" -> "名 space [brackets].txt"`, `D "gone"`,
			`M "script" (100644 -> 100755)`}, nil)
		assertDraftText(t, draft.Patch, []string{"-deleted-data"}, []string{"script-content"})
		if draft.Files != 3 || draft.SummaryOnly != 2 {
			t.Fatalf("all=%t files=%d summary=%d", all, draft.Files, draft.SummaryOnly)
		}
	}
}

func testDraftUnixPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix filename spellings")
	}
	for _, name := range []string{`a\b`, "a:b", "question?", "trailing ", ":(glob)*.txt", "名 space\t\n[?]"} {
		t.Run(name, func(t *testing.T) {
			repo := newTestRepo(t)
			putGitFile(t, repo, name, "index contents\n")
			repoGit(t, repo, "add", "--all")
			putGitFile(t, repo, name, "worktree contents\n")
			options := CommitDraftOptions{MaxBytes: 8192}
			assertDraftText(t, draftForTest(t, repo, options).Patch, []string{"+index contents"}, nil)
			options.Commit.All = true
			assertDraftText(t, draftForTest(t, repo, options).Patch, []string{"+worktree contents"}, nil)
		})
	}
	t.Run("symlink", testDraftSymlink)
}

func testDraftSymlink(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "target", "target body must stay out\n")
	if err := os.Symlink("target", filepath.Join(repo.Root(), "link")); err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "add", "link")
	for _, all := range []bool{false, true} {
		draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, Commit: CommitOptions{All: all}})
		assertDraftText(t, draft.Manifest, []string{`A "link" (000000 -> 120000)`}, nil)
		assertDraftText(t, draft.Patch, []string{"+target"}, []string{"target body must stay out"})
	}
}

func testDraftUnreadableHead(t *testing.T) {
	repo := newTestRepo(t)
	options := CommitDraftOptions{MaxBytes: 1024, IncludeExamples: true}
	assertEmptyDraft(t, repo, CommitOptions{})
	if _, err := repo.CommitDraftContext(t.Context(), CommitDraftOptions{MaxBytes: 1024, Commit: CommitOptions{Amend: true}}); !errors.Is(err, ErrNoCommits) {
		t.Fatalf("empty repository amend error = %v", err)
	}
	putGitFile(t, repo, "staged", "first\n")
	repoGit(t, repo, "add", "staged")
	if got := draftForTest(t, repo, options); got.Files != 1 || len(got.RecentMessages) != 0 {
		t.Fatalf("unborn draft files=%d examples=%d", got.Files, len(got.RecentMessages))
	}
	options.Commit.All = true
	putGitFile(t, repo, "staged", "unborn working tree\n")
	assertDraftText(t, draftForTest(t, repo, options).Patch, []string{"+unborn working tree"}, []string{"+first"})
	ref := filepath.Join(repo.gitDir, "refs", "heads", "main")
	for _, value := range []string{"broken", strings.Repeat("f", 40)} {
		if err := os.WriteFile(ref, []byte(value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.CommitDraftContext(t.Context(), options); err == nil || errors.Is(err, ErrNoCommitChanges) {
			t.Fatalf("invalid HEAD %q yielded %v", value, err)
		}
	}
}

func testDraftConflict(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "conflict", "base\n")
	repoGit(t, repo, "add", "conflict")
	repoGit(t, repo, "commit", "-m", "base")
	repoGit(t, repo, "checkout", "-b", "side")
	putGitFile(t, repo, "conflict", "side\n")
	repoGit(t, repo, "commit", "-a", "-m", "side")
	repoGit(t, repo, "checkout", "main")
	putGitFile(t, repo, "conflict", "main\n")
	repoGit(t, repo, "commit", "-a", "-m", "main")
	if _, err := repo.run(t.Context(), "merge", "side"); !hasExitCode(err, 1) {
		t.Fatalf("expected test conflict, got %v", err)
	}
	if _, err := repo.CommitDraftContext(t.Context(), CommitDraftOptions{MaxBytes: 8192}); !errors.Is(err, ErrConflicts) {
		t.Fatalf("conflict error = %v", err)
	}
}
