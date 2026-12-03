package gitx

import (
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGitWSLRemotePaths(t *testing.T) {
	g := Git{WSLDistro: "Ubuntu"}
	for _, tc := range []struct{ input, want string }{
		{`\\wsl.localhost\Ubuntu\home\user\remote repo`, "/home/user/remote repo"},
		{"file://wsl.localhost/Ubuntu/home/user/remote%20repo", "file:///home/user/remote%20repo"},
		{"file://wsl$/Ubuntu/home/user/remote%20repo", "file:///home/user/remote%20repo"},
		{"file://localhost//wsl.localhost/Ubuntu/home/user/remote", "file:///home/user/remote"},
		{"file://server//wsl.localhost/Ubuntu/home/user/remote", "file://server//wsl.localhost/Ubuntu/home/user/remote"},
		{"file://server/C:/remote", "file://server/C:/remote"},
		{"file:///home/user/remote%20repo", "file:///home/user/remote%20repo"},
		{"https://example.test/user/repo", "https://example.test/user/repo"},
		{"git@example.test:/repos/name", "git@example.test:/repos/name"},
	} {
		if got, err := g.execRemotePath(tc.input); err != nil || got != tc.want {
			t.Errorf("execRemotePath(%q) = %q, %v, want %q", tc.input, got, err, tc.want)
		}
	}
	for _, input := range []string{`C:\remote`, "file:///C:/remote", "file://wsl.localhost/Debian/home/user/remote"} {
		if got, err := g.execRemotePath(input); err == nil {
			t.Errorf("execRemotePath(%q) = %q, want a WSL path error", input, got)
		}
	}
}

func TestRemoteManagement(t *testing.T) {
	repo := newTestRepo(t)
	ctx := t.Context()
	fetch := filepath.Join(t.TempDir(), "fetch with spaces")
	push := filepath.Join(t.TempDir(), "push")
	newFetch := filepath.Join(t.TempDir(), "updated")
	if err := repo.AddRemote(ctx, "origin", fetch); err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "remote", "set-url", "--push", "origin", push)
	if err := repo.RenameRemote(ctx, "origin", "upstream"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetRemoteURL(ctx, "upstream", newFetch); err != nil {
		t.Fatal(err)
	}
	remotes, err := repo.Remotes(ctx)
	if want := []Remote{{Name: "upstream", FetchURL: newFetch, PushURL: push}}; err != nil || !reflect.DeepEqual(remotes, want) {
		t.Fatalf("Remotes: got %+v, err %v, want %+v", remotes, err, want)
	}
	if err := repo.RemoveRemote(ctx, "upstream"); err != nil {
		t.Fatal(err)
	}
	if remotes, err := repo.Remotes(ctx); err != nil || len(remotes) != 0 {
		t.Fatalf("Remotes after removal: %+v, %v", remotes, err)
	}
}

func TestRemoteSingleRefPush(t *testing.T) {
	repo := newTestRepo(t)
	ctx := t.Context()
	bare := filepath.Join(t.TempDir(), "remote.git")
	if _, err := repo.git.run(ctx, "", commandOptions{}, "init", "--bare", "--", bare); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddRemote(ctx, "origin", bare); err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "commit", "--allow-empty", "-m", "initial")
	repoGit(t, repo, "branch", "same")
	repoGit(t, repo, "push", "origin", "refs/heads/main", "refs/heads/same")
	repoGit(t, repo, "tag", "same")
	repoGit(t, repo, "tag", "-a", "-m", "do not send with the single tag", "other")
	repoGit(t, repo, "config", "push.followTags", "true")
	repoGit(t, repo, "config", "remote.origin.push", "+refs/heads/*:refs/heads/extra/*")
	if err := repo.PushTag(ctx, "origin", "refs/tags/same", nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteRemoteBranch(ctx, "origin", "refs/heads/same", nil); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"refs/tags/same", "main:other", "*", "-force"} {
		if err := repo.DeleteRemoteBranch(ctx, "origin", ref, nil); err == nil {
			t.Errorf("DeleteRemoteBranch unexpectedly accepted %q", ref)
		}
	}
	if err := repo.PushTag(ctx, "origin", "refs/heads/main", nil); err == nil {
		t.Fatal("PushTag unexpectedly accepted a branch ref")
	}
	out := repoGit(t, repo, "--git-dir="+bare, "for-each-ref", "--format=%(refname)")
	if refs := strings.TrimSpace(string(out)); refs != "refs/heads/main\nrefs/tags/same" {
		t.Fatalf("unexpected remote refs: %q", refs)
	}
}

func TestRemoteTagRejectionClassification(t *testing.T) {
	repo := newTestRepo(t)
	newPushTestRemote(t, repo, "origin")
	commitEmptyBranchTest(t, repo, "remote")
	repoGit(t, repo, "tag", "same")
	repoGit(t, repo, "push", "origin", "refs/heads/main", "refs/tags/same")
	commitEmptyBranchTest(t, repo, "local")
	repoGit(t, repo, "tag", "--force", "same")

	ctx := t.Context()
	id, err := InspectWorkspace(repo.Root())
	if err != nil {
		t.Fatal(err)
	}
	repo, err = repo.git.OpenTrusted(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	opts := RemoteOptions{Remote: "origin", Branch: "main", Tags: true}
	for _, tt := range []struct {
		name         string
		run          func() error
		pushRejected bool
	}{
		{"fetch", func() error { return repo.Fetch(ctx, opts, nil) }, false},
		{"pull", func() error { return repo.Pull(ctx, opts, nil) }, false},
		{"push tag", func() error { return repo.PushTag(ctx, "origin", "same", nil) }, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || !strings.Contains(string(exit.Stderr), "[rejected]") {
				t.Fatalf("error = %v, want Git tag rejection", err)
			}
			if errors.Is(err, ErrPushRejected) != tt.pushRejected {
				t.Fatalf("error = %v, want ErrPushRejected match %t", err, tt.pushRejected)
			}
		})
	}
}
