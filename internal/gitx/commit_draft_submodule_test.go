package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitDraftSubmodule(t *testing.T) {
	t.Run("changed and reverted", testDraftSubmoduleReverted)
	t.Run("added and moved", testDraftSubmoduleAdded)
}

func testDraftSubmoduleReverted(t *testing.T) {
	source := newTestRepo(t)
	putGitFile(t, source, "nested.txt", "base\n")
	repoGit(t, source, "add", "nested.txt")
	repoGit(t, source, "commit", "-m", "initial submodule")

	parent := newTestRepo(t)
	repoGit(t, parent, "-c", "protocol.file.allow=always", "submodule", "add", source.Root(), "sub")
	repoGit(t, parent, "commit", "-m", "initial gitlink")
	sub, err := parent.git.Open(filepath.Join(parent.Root(), "sub"))
	if err != nil {
		t.Fatal(err)
	}
	old := strings.TrimSpace(string(repoGit(t, sub, "rev-parse", "HEAD")))
	putGitFile(t, sub, "nested.txt", "private-child-body\n")
	putGitFile(t, sub, "untracked", "private-untracked\n")
	assertEmptyDraft(t, parent, CommitOptions{All: true})
	repoGit(t, sub, "add", "nested.txt")
	assertEmptyDraft(t, parent, CommitOptions{All: true})

	options := CommitDraftOptions{MaxBytes: 4096}
	nested := draftForTest(t, sub, options)
	assertDraftText(t, nested.Patch, []string{"+private-child-body"}, []string{"private-untracked"})
	repoGit(t, sub, "-c", "user.name=Child", "-c", "user.email=child@example.test", "commit", "-m", "update sub")
	current := strings.TrimSpace(string(repoGit(t, sub, "rev-parse", "HEAD")))
	putGitFile(t, sub, "nested.txt", "dirty after commit\n")
	assertEmptyDraft(t, parent, CommitOptions{})
	options.Commit.All = true
	all := draftForTest(t, parent, options)
	assertDraftText(t, all.Manifest, []string{`M "sub" (160000 -> 160000)`, old + " -> " + current},
		[]string{"private-child-body", "private-untracked", "dirty"})
	if all.Patch != "" || all.Files != 1 || all.SummaryOnly != 1 {
		t.Fatal("gitlink contains patch material or incorrect counts")
	}
	repoGit(t, parent, "add", "sub")
	options.Commit.All = false
	if cached := draftForTest(t, parent, options); cached.Manifest != all.Manifest {
		t.Fatal("cached and worktree gitlink summaries differ")
	}
	repoGit(t, sub, "checkout", "--force", old)
	putGitFile(t, sub, "nested.txt", "dirty after rewind\n")
	assertEmptyDraft(t, parent, CommitOptions{All: true})
	if cached := draftForTest(t, parent, options); cached.Manifest != all.Manifest {
		t.Fatal("rewinding submodule changed the staged gitlink")
	}
	putGitFile(t, parent, "other", "independent staged change\n")
	repoGit(t, parent, "add", "other")
	options.Commit.All = true
	withOther := draftForTest(t, parent, options)
	assertDraftText(t, withOther.Manifest, []string{`A "other"`}, []string{"gitlink"})
	if withOther.Files != 1 {
		t.Fatalf("reverted gitlink counted with another file: %d files", withOther.Files)
	}
}

func testDraftSubmoduleAdded(t *testing.T) {
	source := newTestRepo(t)
	repoGit(t, source, "commit", "--allow-empty", "-m", "initial submodule")
	parent := newTestRepo(t)
	putGitFile(t, parent, "unrelated", "will be deleted\n")
	repoGit(t, parent, "add", "--all")
	repoGit(t, parent, "commit", "-m", "base")
	repoGit(t, parent, "-c", "protocol.file.allow=always", "submodule", "add", source.Root(), "sub")
	if err := os.Remove(filepath.Join(parent.Root(), "unrelated")); err != nil {
		t.Fatal(err)
	}
	options := CommitDraftOptions{MaxBytes: 4096, Commit: CommitOptions{All: true}}
	for _, name := range []string{"sub", "moved"} {
		if name == "moved" {
			repoGit(t, parent, "mv", "sub", name)
		}
		sub, err := parent.git.Open(filepath.Join(parent.Root(), name))
		if err != nil {
			t.Fatal(err)
		}
		repoGit(t, sub, "-c", "user.name=Child", "-c", "user.email=child@example.test", "commit", "--allow-empty", "-m", "advance submodule")
		oid := strings.TrimSpace(string(repoGit(t, sub, "rev-parse", "HEAD")))
		draft := draftForTest(t, parent, options)
		assertDraftText(t, draft.Manifest, []string{`"` + name + `" (000000 -> 160000) [gitlink: - -> ` + oid + "]"}, nil)
		repoGit(t, parent, "commit", "-a", "-m", "record gitlink")
	}
	oid := strings.Fields(string(repoGit(t, parent, "ls-tree", "HEAD", "moved")))[2]
	repoGit(t, parent, "rm", "moved")
	for _, all := range []bool{false, true} {
		options.Commit.All = all
		draft := draftForTest(t, parent, options)
		assertDraftText(t, draft.Manifest, []string{`D "moved" (160000 -> 000000) [gitlink: ` + oid + " -> -]"}, nil)
		assertDraftText(t, draft.Patch, nil, []string{"Subproject commit", oid})
		if draft.SummaryOnly != 1 {
			t.Fatalf("deleted gitlink summary count = %d", draft.SummaryOnly)
		}
	}
}
