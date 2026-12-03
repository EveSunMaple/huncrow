package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorktreeManagement(t *testing.T) {
	repo := newTestRepo(t)
	ctx := t.Context()
	repoGit(t, repo, "commit", "--allow-empty", "-m", "initial")
	repoGit(t, repo, "branch", "topic")
	repoGit(t, repo, "tag", "topic")
	repoGit(t, repo, "tag", "tag-only")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	topic := filepath.Join(dir, "with space")
	temporary := filepath.Join(dir, "removable")
	stale := filepath.Join(dir, "stale")
	if err := repo.AddWorktree(ctx, topic, "refs/heads/topic", false, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(ctx, temporary, "tag-only", false, ""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("AddWorktree accepted a tag in place of a local branch: %v", err)
	}
	if err := repo.AddWorktree(ctx, temporary, "remove", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(ctx, stale, "stale", true, "refs/heads/topic"); err != nil {
		t.Fatal(err)
	}
	if err := repo.LockWorktree(ctx, topic, true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(repoGit(t, repo, "rev-parse", "HEAD")))
	trees := listWorktreesByPath(t, repo)
	for _, want := range []Worktree{
		{Path: repo.Root(), Branch: "main", Head: head, Main: true},
		{Path: topic, Branch: "topic", Head: head, Locked: true},
		{Path: temporary, Branch: "remove", Head: head},
		{Path: stale, Branch: "stale", Head: head, Prunable: true},
	} {
		if got := trees[want.Path]; got != want {
			t.Errorf("Worktree %s: got %+v, want %+v", want.Path, got, want)
		}
	}
	if err := repo.LockWorktree(ctx, topic, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(temporary, "local.txt"), []byte("untracked"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repo.RemoveWorktree(ctx, temporary, false); err == nil {
		t.Fatal("RemoveWorktree accepted a dirty worktree without force")
	}
	if err := repo.RemoveWorktree(ctx, temporary, true); err != nil {
		t.Fatal(err)
	}
	if err := repo.PruneWorktrees(ctx); err != nil {
		t.Fatal(err)
	}
	trees = listWorktreesByPath(t, repo)
	if len(trees) != 2 || trees[topic].Locked || trees[topic].Branch != "topic" {
		t.Fatalf("unexpected worktrees after remove, prune and unlock: %+v", trees)
	}
}

func listWorktreesByPath(t *testing.T, repo *Repo) map[string]Worktree {
	t.Helper()
	trees, err := repo.Worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) == 0 || !trees[0].Main {
		t.Fatalf("main worktree was not first: %+v", trees)
	}
	byPath := make(map[string]Worktree, len(trees))
	for _, tree := range trees {
		byPath[tree.Path] = tree
	}
	return byPath
}

func TestParseWorktreeNUL(t *testing.T) {
	const head = "aabbccddeeffaabbccddeeffaabbccddeeffaabb"
	const main = "/main dir"
	const unusual = "/other\npath\tending \"with quotes\""
	const stale = "/stale"
	out := "worktree " + main + "\x00HEAD " + head + "\x00branch refs/heads/main\x00\x00" +
		"worktree " + unusual + "\x00HEAD " + head + "\x00detached\x00locked reason\nwith another line\x00\x00" +
		"worktree " + stale + "\x00HEAD " + head + "\x00branch refs/heads/stale\x00prunable\x00\x00"
	want := []Worktree{
		{Path: filepath.FromSlash(main), Head: head, Branch: "main", Main: true},
		{Path: filepath.FromSlash(unusual), Head: head, Detached: true, Locked: true},
		{Path: filepath.FromSlash(stale), Head: head, Branch: "stale", Prunable: true},
	}
	if got, err := (Git{}).parseWorktreeList(out, "\x00", ""); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("parse worktree list: %+v, %v, want %+v", got, err, want)
	}
}
