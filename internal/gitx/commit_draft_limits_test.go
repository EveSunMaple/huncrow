package gitx

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCommitDraftBudget(t *testing.T) {
	t.Run("omissions and patch caps", testDraftOmissions)
	t.Run("many paths and small budget", testDraftManifestBudget)
	t.Run("oversized skip-worktree index blob", testDraftSkipWorktreeSize)
}

func testDraftSkipWorktreeSize(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "sparse", "base\n")
	repoGit(t, repo, "add", "sparse")
	repoGit(t, repo, "commit", "-m", "base")
	putGitFile(t, repo, "sparse", "oversized body\n"+strings.Repeat("x", draftLargeBlob))
	repoGit(t, repo, "add", "sparse")
	putGitFile(t, repo, "sparse", "residual small worktree file\n")
	repoGit(t, repo, "update-index", "--skip-worktree", "sparse")
	draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 4096, Commit: CommitOptions{All: true}})
	assertDraftText(t, draft.Manifest, []string{"[summary: oversized file]"}, nil)
	if draft.Patch != "" || draft.SummaryOnly != 1 {
		t.Fatal("oversized skip-worktree blob leaked into the patch")
	}
}

func testDraftOmissions(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "huge-old", "old-large-secret\n"+strings.Repeat("x", draftLargeBlob))
	putGitFile(t, repo, "big-changed", "old-small\n")
	repoGit(t, repo, "add", "--all")
	repoGit(t, repo, "commit", "-m", "base")
	if err := os.Remove(filepath.Join(repo.Root(), "huge-old")); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		".gitattributes": "forced-text diff\n",
		"a-line":         "line-start" + strings.Repeat("繁", 9000) + "\nretained-after-long-line\n",
		"bin":            "binary-secret\x00suffix",
		"big-changed":    "new-large-secret\n" + strings.Repeat("x", draftLargeBlob),
		"forced-text":    strings.Repeat("a", 9000) + "\nforced-binary-secret\x00suffix\n",
		"go.sum":         "lock-secret\n",
		"model.pb.go":    "generated-secret\n",
		"patch-cap":      strings.Repeat("multibyte-多-byte patch line\n", 500),
	} {
		putGitFile(t, repo, path, contents)
	}
	repoGit(t, repo, "add", "--all")
	options := CommitDraftOptions{MaxBytes: 48 * 1024}
	draft := draftForTest(t, repo, options)
	assertDraftText(t, draft.Manifest, []string{
		`D "huge-old" (100644 -> 000000) [summary: oversized file]`,
		`M "big-changed" (100644 -> 100644) [summary: oversized file]`,
		`A "bin" (000000 -> 100644) [summary: binary file]`,
		`A "forced-text" (000000 -> 100644) [summary: binary file]`,
		`A "go.sum" (000000 -> 100644) [summary: lock file]`,
		`A "model.pb.go" (000000 -> 100644) [summary: generated artifact]`,
	}, nil)
	assertDraftText(t, draft.Patch, []string{"[line omitted]", "+retained-after-long-line", "[patch truncated]"},
		[]string{"large-secret", "line-start", "binary-secret", "lock-secret", "generated-secret", "\x00"})
	if draft.Files != 9 || draft.SummaryOnly != 6 || draft.Partial != 2 || draft.Unlisted != 0 {
		t.Fatalf("files=%d summary=%d partial=%d unlisted=%d", draft.Files, draft.SummaryOnly, draft.Partial, draft.Unlisted)
	}
	for _, patch := range strings.Split(draft.Patch, "diff --git ")[1:] {
		if len(patch)+len("diff --git ") > draftFilePatchLimit {
			t.Fatalf("per-file patch bytes = %d", len(patch)+len("diff --git "))
		}
	}
	options.Commit.All = true
	worktree := draftForTest(t, repo, options)
	if !reflect.DeepEqual(worktree, draft) {
		t.Fatal("staged and identical worktree material differ")
	}
}

func testDraftManifestBudget(t *testing.T) {
	repo := newTestRepo(t)
	for i := 299; i >= 0; i-- {
		name := fmt.Sprintf("path-%03d-%s", i, strings.Repeat("路", 52))
		putGitFile(t, repo, name, "contents\n")
	}
	putGitFile(t, repo, "short", "more\n")
	repoGit(t, repo, "add", "--all")
	options := CommitDraftOptions{MaxBytes: 1024}
	first := draftForTest(t, repo, options)
	second := draftForTest(t, repo, options)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("repeated draft order changed")
	}
	assertDraftBudget(t, first, options.MaxBytes)
	if first.Files != 301 || first.Unlisted == 0 || first.Manifest == "" {
		t.Fatalf("files=%d unlisted=%d manifest bytes=%d", first.Files, first.Unlisted, len(first.Manifest))
	}
	lines := strings.Split(strings.TrimSuffix(first.Manifest, "\n"), "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i-1] > lines[i] {
			t.Fatal("manifest is not sorted")
		}
	}
}

func assertDraftBudget(t *testing.T, draft CommitDraftContext, limit int) {
	t.Helper()
	sections := []string{draft.Manifest, draft.Patch, strings.Join(draft.RecentMessages, "\n\n")}
	for _, s := range sections {
		if !utf8.ValidString(s) {
			t.Fatal("draft contains invalid UTF-8")
		}
	}
	if len(strings.Join(sections, "\n\n")) > limit {
		t.Fatal("draft exceeds repository budget")
	}
	listed := strings.Count(draft.Manifest, "\n")
	if draft.Files != listed+draft.Unlisted || listed < draft.SummaryOnly+draft.Partial {
		t.Fatalf("inconsistent counts: files=%d listed=%d summary=%d partial=%d unlisted=%d",
			draft.Files, listed, draft.SummaryOnly, draft.Partial, draft.Unlisted)
	}
}

func TestCommitDraftExamples(t *testing.T) {
	t.Run("HEAD reachability and content", testDraftExampleHistory)
	t.Run("limits and whitespace", testDraftExampleLimits)
	t.Run("no history command when disabled", testDraftNoHistoryCommand)
}

func draftCommitExample(t *testing.T, repo *Repo, author, message string) {
	t.Helper()
	_, err := repo.runWith(t.Context(), commandOptions{stdin: strings.NewReader(message)}, "commit",
		"--allow-empty", "--allow-empty-message", "--cleanup=verbatim", "--author="+author, "-F", "-")
	if err != nil {
		t.Fatal(err)
	}
}

func testDraftExampleHistory(t *testing.T) {
	repo := newTestRepo(t)
	draftCommitExample(t, repo, "First <first@example.test>", "old history")
	repoGit(t, repo, "checkout", "-b", "unrelated")
	draftCommitExample(t, repo, "Off ref <unrelated@example.test>", "unreachable example")
	repoGit(t, repo, "checkout", "main")
	older := "fix: 修复读取\n\nOlder body"
	newer := "feat: add material\n\nFirst paragraph\n\nSecond paragraph\n\nReviewed-by: Example"
	draftCommitExample(t, repo, "Second <second@example.test>", older)
	draftCommitExample(t, repo, "Third <third@example.test>", "\r\n"+strings.ReplaceAll(newer, "\n", "\r\n")+"\r\n")
	putGitFile(t, repo, "draft", "staged data\n")
	repoGit(t, repo, "add", "draft")
	draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, IncludeExamples: true})
	if !reflect.DeepEqual(draft.RecentMessages, []string{newer, older}) {
		t.Errorf("expected complete, normalized HEAD messages, got %q", draft.RecentMessages)
	}
}

func testDraftExampleLimits(t *testing.T) {
	repo := newTestRepo(t)
	draftCommitExample(t, repo, "Author <author@example.test>", "older title\n\n"+strings.Repeat("older example row\n", 2000))
	draftCommitExample(t, repo, "Author <author@example.test>", "newer title\n\n"+strings.Repeat("超", 60000))
	putGitFile(t, repo, "draft", "staged data\n")
	repoGit(t, repo, "add", "draft")
	for _, budget := range []int{1024, 48 * 1024} {
		draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: budget, IncludeExamples: true})
		assertDraftBudget(t, draft, budget)
		if len(draft.RecentMessages) != 2 || len(strings.Join(draft.RecentMessages, "\n\n")) > min(4096, budget/4) {
			t.Fatalf("history count or budget incorrect: examples=%d", len(draft.RecentMessages))
		}
		for _, message := range draft.RecentMessages {
			if len(message) > 2048 || !strings.HasSuffix(message, draftMessageMarker) {
				t.Errorf("history length=%d or missing truncation marker", len(message))
			}
		}
		assertDraftText(t, draft.Patch, []string{"+staged data"}, nil)
	}
	draftCommitExample(t, repo, "Author <author@example.test>", strings.Repeat(" \r\n", 15000))
	putGitFile(t, repo, "draft", "new staged data\n")
	repoGit(t, repo, "add", "draft")
	draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 1024, IncludeExamples: true})
	if len(draft.RecentMessages) != 1 || !strings.HasPrefix(draft.RecentMessages[0], "newer title") {
		t.Fatal("blank history entry was retained or skipped past two commits")
	}
}

func testDraftNoHistoryCommand(t *testing.T) {
	repo := newTestRepo(t)
	repoGit(t, repo, "commit", "--allow-empty", "-m", "base")
	putGitFile(t, repo, "draft", "staged data\n")
	repoGit(t, repo, "add", "draft")
	trace := filepath.Join(t.TempDir(), "trace")
	repo.git.Env = append(repo.git.Env, "GIT_TRACE="+trace)
	if draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192}); len(draft.RecentMessages) != 0 {
		t.Fatal("history was returned with examples disabled")
	}
	output := readDraftTestFile(t, trace)
	assertDraftText(t, string(output), []string{"ls-files"}, []string{"built-in: git log "})
	draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, IncludeExamples: true})
	assertDraftText(t, string(readDraftTestFile(t, trace)), []string{"built-in: git log "}, nil)
}
