package gitx

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchUpstreamOnlyCurrentBranch(t *testing.T) {
	repo, server, initial := newFetchUpstreamTestRepo(t)
	repoGit(t, repo, "update-ref", "refs/remotes/origin/stale", initial)
	repoGit(t, repo, "tag", "local-only")
	repoGit(t, repo, "config", "remote.origin.tagOpt", "--tags")
	repoGit(t, repo, "config", "remote.origin.prune", "true")
	repoGit(t, repo, "config", "remote.origin.pruneTags", "true")
	repoGit(t, repo, "config", "--add", "remote.origin.fetch", "+refs/tags/*:refs/tags/*")
	repoGit(t, repo, "remote", "add", "unrelated", filepath.Join(t.TempDir(), "missing"))

	main := commitEmptyBranchTest(t, server, "main advances")
	repoGit(t, server, "tag", "new-main-tag")
	repoGit(t, server, "checkout", "other")
	other := commitEmptyBranchTest(t, server, "other advances")
	repoGit(t, server, "tag", "new-other-tag")

	var progress []string
	if err := repo.FetchUpstream(t.Context(), func(line string) { progress = append(progress, line) }); err != nil {
		t.Fatal(err)
	}
	if len(progress) == 0 {
		t.Fatal("FetchUpstream did not report progress")
	}
	want := "refs/remotes/origin/main " + main + "\n" +
		"refs/remotes/origin/other " + initial + "\n" +
		"refs/remotes/origin/stale " + initial + "\n" +
		"refs/tags/local-only " + initial + "\n"
	if got := string(repoGit(t, repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes", "refs/tags")); got != want {
		t.Fatalf("refs after FetchUpstream = %q, want %q", got, want)
	}
	if _, err := repo.run(t.Context(), "cat-file", "-e", other); !hasExitCode(err, 1) {
		t.Fatalf("lookup for unrelated branch tip = %v, want missing object", err)
	}
	if got := remoteHead(t, repo); got != initial {
		t.Fatalf("local HEAD = %s, want %s", got, initial)
	}
}

func TestFetchUpstreamCustomTrackingRef(t *testing.T) {
	repo, server, initial := newFetchUpstreamTestRepo(t)
	repoGit(t, repo, "checkout", "-b", "feature/local.v2")
	const source, tracking = "refs/changes/review", "refs/remotes/origin/review"
	repoGit(t, repo, "config", "--replace-all", "remote.origin.fetch", "+"+source+":"+tracking)
	repoGit(t, repo, "config", "--add", "remote.origin.fetch", "+"+source+":refs/remotes/origin/extra")
	repoGit(t, repo, "config", "branch.feature/local.v2.remote", "origin")
	repoGit(t, repo, "config", "branch.feature/local.v2.merge", source)
	latest := commitEmptyBranchTest(t, server, "review changes")
	repoGit(t, server, "update-ref", source, latest)

	if err := repo.FetchUpstream(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	want := "refs/remotes/origin/main " + initial + "\n" +
		"refs/remotes/origin/other " + initial + "\n" +
		tracking + " " + latest + "\n"
	if got := string(repoGit(t, repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes")); got != want {
		t.Fatalf("tracking refs after FetchUpstream = %q, want %q", got, want)
	}
}

func TestFetchUpstreamSkips(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, repo *Repo)
	}{
		{name: "missing merge", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "config", "--unset", "branch.main.merge")
		}},
		{name: "missing remote", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "config", "--unset", "branch.main.remote")
		}},
		{name: "detached HEAD", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "checkout", "--detach", "HEAD")
		}},
		{name: "local branch", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "branch", "local")
			repoGit(t, repo, "branch", "--set-upstream-to=local")
		}},
		{name: "nontracking destination", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "config", "remote.origin.fetch", "+refs/heads/*:refs/mirrors/origin/*")
		}},
		{name: "tag source", prepare: func(t *testing.T, repo *Repo) {
			repoGit(t, repo, "config", "remote.origin.fetch", "+refs/tags/*:refs/remotes/origin/*")
			repoGit(t, repo, "config", "branch.main.merge", "refs/tags/v1")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo, _, _ := newFetchUpstreamTestRepo(t)
			test.prepare(t, repo)
			// Any attempt to fetch from origin would fail with a transport error.
			repoGit(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
			if err := repo.FetchUpstream(t.Context(), nil); !errors.Is(err, ErrNoUpstream) {
				t.Fatalf("FetchUpstream = %v, want ErrNoUpstream", err)
			}
		})
	}
}

func TestFetchUpstreamRemoteBranchDeleted(t *testing.T) {
	repo, server, initial := newFetchUpstreamTestRepo(t)
	fetchHead := filepath.Join(repo.GitDir(), "FETCH_HEAD")
	before, err := os.ReadFile(fetchHead)
	if err != nil {
		t.Fatal(err)
	}
	repoGit(t, server, "checkout", "other")
	repoGit(t, server, "branch", "-D", "main")

	if err := repo.FetchUpstream(t.Context(), nil); !errors.Is(err, ErrNoUpstream) {
		t.Fatalf("FetchUpstream = %v, want ErrNoUpstream", err)
	}
	if got := strings.TrimSpace(string(repoGit(t, repo, "rev-parse", "refs/remotes/origin/main"))); got != initial {
		t.Fatalf("old tracking ref = %s, want %s", got, initial)
	}
	if repo.git.versionAtLeast(2, 29) {
		after, err := os.ReadFile(fetchHead)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("FETCH_HEAD after skip = %q, want %q", after, before)
		}
	}
}

func TestFetchUpstreamSkipsSymbolicTrackingRef(t *testing.T) {
	repo, server, initial := newFetchUpstreamTestRepo(t)
	repoGit(t, repo, "symbolic-ref", "refs/remotes/origin/main", "refs/heads/main")
	commitEmptyBranchTest(t, server, "main advances")
	if err := repo.FetchUpstream(t.Context(), nil); !errors.Is(err, ErrNoUpstream) {
		t.Fatalf("FetchUpstream = %v, want ErrNoUpstream", err)
	}
	if got := remoteHead(t, repo); got != initial {
		t.Fatalf("local HEAD = %s, want %s", got, initial)
	}
}

func TestFetchUpstreamRejectsWildcard(t *testing.T) {
	repo, server, initial := newFetchUpstreamTestRepo(t)
	commitEmptyBranchTest(t, server, "main advances")
	repoGit(t, repo, "config", "branch.main.merge", "refs/heads/*")

	if err := repo.FetchUpstream(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "invalid fetch upstream refspec") {
		t.Fatalf("FetchUpstream = %v, want invalid refspec error", err)
	}
	if got := strings.TrimSpace(string(repoGit(t, repo, "rev-parse", "refs/remotes/origin/main"))); got != initial {
		t.Fatalf("tracking ref = %s, want %s", got, initial)
	}
}

func TestFetchUpstreamReportsTransportError(t *testing.T) {
	repo, _, _ := newFetchUpstreamTestRepo(t)
	missingPath := filepath.Join(t.TempDir(), "couldn't find remote ref refs", "heads", "main")
	repoGit(t, repo, "remote", "set-url", "origin", missingPath)
	if err := repo.FetchUpstream(t.Context(), nil); err == nil || errors.Is(err, ErrNoUpstream) {
		t.Fatalf("FetchUpstream = %v, want transport error", err)
	}
}

func newFetchUpstreamTestRepo(t *testing.T) (repo, server *Repo, initial string) {
	t.Helper()
	server = newTestRepo(t)
	initial = commitEmptyBranchTest(t, server, "initial")
	repoGit(t, server, "branch", "other")
	repo = newTestRepo(t)
	repoGit(t, repo, "remote", "add", "origin", server.Root())
	repoGit(t, repo, "-c", "remote.origin.followRemoteHEAD=never", "fetch", "origin")
	repoGit(t, repo, "reset", "--hard", "refs/remotes/origin/main")
	repoGit(t, repo, "branch", "--set-upstream-to=origin/main")
	return repo, server, initial
}
