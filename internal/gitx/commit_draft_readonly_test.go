package gitx

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCommitDraftReadOnly(t *testing.T) {
	t.Run("trusted repository and concurrency", testDraftTrustedReadOnly)
	t.Run("WSL worktree paths and sizes", testDraftWSLWorktree)
}

func testDraftTrustedReadOnly(t *testing.T) {
	base := newTestRepo(t)
	putGitFile(t, base, "file", "base data\n")
	putGitFile(t, base, ".gitattributes", "file diff=draft-test\n")
	repoGit(t, base, "add", "--all")
	repoGit(t, base, "commit", "-m", "base")
	repoGit(t, base, "config", "diff.external", "missing-draft-external-program")
	repoGit(t, base, "config", "diff.draft-test.textconv", "missing-draft-textconv-program")
	putGitFile(t, base, "file", "index data\n")
	repoGit(t, base, "add", "file")
	putGitFile(t, base, "file", "worktree data\n")

	id, err := InspectWorkspace(base.Root())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := base.git.OpenTrusted(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(repo.gitDir, "HEAD"), filepath.Join(repo.gitDir, "index"), filepath.Join(repo.Root(), "file")}
	before := make([][]byte, len(paths))
	for i, name := range paths {
		before[i] = readDraftTestFile(t, name)
	}
	oid := repoGit(t, repo, "rev-parse", "HEAD")
	for _, all := range []bool{false, true} {
		options := CommitDraftOptions{Commit: CommitOptions{All: all}, MaxBytes: 8192, IncludeExamples: true}
		if err := repo.write(t.Context(), func() error {
			draft := draftForTest(t, repo, options)
			expected := "+index data"
			if all {
				expected = "+worktree data"
			}
			assertDraftText(t, draft.Patch, []string{expected}, nil)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("concurrent", func(t *testing.T) {
		options := CommitDraftOptions{Commit: CommitOptions{All: true}, MaxBytes: 8192, IncludeExamples: true}
		want := draftForTest(t, repo, options)
		for i := range 4 {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				if got := draftForTest(t, repo, options); !reflect.DeepEqual(got, want) {
					t.Error("concurrent draft differs from the reference snapshot")
				}
			})
		}
	})
	for i, name := range paths {
		if !bytes.Equal(before[i], readDraftTestFile(t, name)) {
			t.Errorf("draft changed %s", name)
		}
	}
	if !bytes.Equal(oid, repoGit(t, repo, "rev-parse", "HEAD")) {
		t.Error("draft changed HEAD commit")
	}
	testDraftInvalidOptions(t, repo)
}

func testDraftWSLWorktree(t *testing.T) {
	const path = `dir/a\b:c? `
	const tree = "1234567890123456789012345678901234567890"
	const indexBlob = "2222222222222222222222222222222222222222"
	zero := strings.Repeat("0", 40)
	baseArgs := []string{"-c", noFileMonitor, "-c", "diff.mnemonicPrefix=false", "-c", "diff.relative=false", "diff",
		"--no-ext-diff", "--no-textconv", "--no-color", "--submodule=short",
		"--ignore-submodules=dirty", "--no-abbrev", "--ita-invisible-in-index", "-O/dev/null"}
	diff := func(flags ...string) []string {
		return slices.Concat(baseArgs, flags, []string{tree, "--"})
	}
	patch := append(diff("--patch", "--numstat", "-z", "--unified=3", "--src-prefix=a/", "--dst-prefix=b/",
		"--diff-filter=A", "--no-renames"), ":(top,literal)"+path, ":(top,literal,exclude)"+path+"/")
	g := scriptedWSLGit(t, testWSLLinuxRepo,
		wslTestCall{Args: []string{"-c", noFileMonitor, "ls-files", "--unmerged", "-z", "--"}},
		wslTestCall{Args: []string{"rev-parse", "--verify", "--quiet", "HEAD"}, Stdout: testWSLOID + "\n"},
		wslTestCall{Args: []string{"rev-parse", "--verify", testWSLOID + "^{tree}", "--"}, Stdout: tree + "\n"},
		wslTestCall{Args: diff("--raw", "-z", "--find-renames"), Env: []string{"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1"},
			Stdout: ":000000 100644 " + zero + " " + zero + " A\x00" + path + "\x00" +
				":100644 100644 " + testWSLOID + " " + indexBlob + " M\x00sparse\x00"},
		wslTestCall{Args: []string{"cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)"},
			Stdout: testWSLOID + " blob 8\n" + indexBlob + " blob 1048577\n"},
		wslTestCall{Args: []string{"-c", "alias.huncrow-draft-size=!stat -c %s --", "huncrow-draft-size", "./" + path}, Stdout: "20\n"},
		wslTestCall{Args: patch, Stdout: "1\t0\t" + path + "\x00\x00diff --git a/file b/file\n@@ -0,0 +1 @@\n+patched from WSL\n"},
	)
	repo := &Repo{git: g, root: testWSLRepo}
	draft := draftForTest(t, repo, CommitDraftOptions{MaxBytes: 8192, Commit: CommitOptions{All: true}})
	assertDraftText(t, draft.Manifest, []string{strconv.Quote(path), `M "sparse" (100644 -> 100644) [summary: oversized file]`}, nil)
	assertDraftText(t, draft.Patch, []string{"+patched from WSL"}, nil)
	if draft.Files != 2 || draft.SummaryOnly != 1 {
		t.Fatalf("WSL counts: files=%d summaries=%d", draft.Files, draft.SummaryOnly)
	}
}

func testDraftInvalidOptions(t *testing.T, repo *Repo) {
	t.Helper()
	for _, options := range []CommitDraftOptions{
		{MaxBytes: 1023},
		{MaxBytes: 49153},
		{MaxBytes: 1024, Commit: CommitOptions{Amend: true, All: true}},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := repo.CommitDraftContext(ctx, options); err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("options %+v were not rejected before invoking Git: %v", options, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := repo.CommitDraftContext(ctx, CommitDraftOptions{MaxBytes: 1024}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled draft error = %v", err)
	}
}

func readDraftTestFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
