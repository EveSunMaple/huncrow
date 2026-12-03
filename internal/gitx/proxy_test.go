package gitx

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

var gitTestProxyKeys = [...]string{"http_proxy", "https_proxy", "all_proxy", "no_proxy"}

const (
	projectUpload  = "GET /project.git/info/refs?service=git-upload-pack"
	projectPack    = "POST /project.git/git-upload-pack"
	projectReceive = "POST /project.git/git-receive-pack"
	submoduleClone = "GET /sub.git/info/refs?service=git-upload-pack"
)

func gitProxyService(t *testing.T, secrets netproxy.SecretStore) *netproxy.Service {
	t.Helper()
	service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.jsonc"), Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func saveGitProxy(t *testing.T, service *netproxy.Service, cfg settings.ProxyConfig, password []byte) {
	t.Helper()
	if _, err := service.Save(t.Context(), netproxy.Draft{
		Config: cfg, BaseRevision: service.Current().Revision, Password: password,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGitProxyCommandEnvironment(t *testing.T) {
	fixture := newGitHTTPFixture(t)
	proxy := fixture.proxy(t, nil)
	service := gitProxyService(t, nil)
	saveGitProxy(t, service, proxy.config(t), nil)
	git := fixture.git.WithProxy(service)
	t.Run("transfers", func(t *testing.T) {
		repo := fixture.clone(t, git, CloneOptions{Depth: 1, RecurseSubmodules: true})
		requireGitHTTPRequests(t, proxy.log.snapshot(), projectUpload, projectPack, submoduleClone)
		requireGitSubmoduleContent(t, repo)
		testGitHTTPTransfers(t, fixture, proxy, repo)
		testGitHTTPRefPushes(t, fixture, proxy, repo)
		testGitHTTPMissingUpstream(t, proxy, repo)

		plain := fixture.clone(t, git, CloneOptions{})
		checkGitHTTPTransfer(t, proxy, submoduleClone, func() error {
			return plain.SubmoduleUpdate(t.Context(), SubmoduleUpdateOptions{Init: true, Recursive: true}, nil)
		})
		requireGitSubmoduleContent(t, plain)
	})
	t.Run("route precedence", func(t *testing.T) {
		testGitHTTPRoutePrecedence(t, fixture, proxy, service)
	})
	t.Run("local operations and trust", testGitProxyLocalOperationsAndTrust)
	t.Run("workspace replaced during credentials read", testGitProxyRechecksWorkspaceAfterCredentialRead)
	t.Run("native command environment", testGitProxyNativeProcessEnvironment)
}

func requireGitSubmoduleContent(t *testing.T, repo *Repo) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repo.Root(), "module", "proof.txt"))
	if err != nil || string(content) != "submodule content\n" {
		t.Fatalf("submodule checkout: %q, %v", content, err)
	}
}

func checkGitHTTPTransfer(t *testing.T, proxy *gitRecordingProxy, request string, operation func() error) {
	t.Helper()
	before := len(proxy.log.snapshot())
	if err := operation(); err != nil {
		t.Fatal(err)
	}
	requireGitHTTPRequests(t, proxy.log.snapshot()[before:], request)
}

func testGitHTTPTransfers(t *testing.T, fixture *gitHTTPFixture, proxy *gitRecordingProxy, repo *Repo) {
	t.Helper()
	ctx := t.Context()
	fetched := fixture.advance(t, "fetched")
	checkGitHTTPTransfer(t, proxy, projectUpload, func() error {
		return repo.Fetch(ctx, RemoteOptions{AllRemotes: true}, nil)
	})
	assertGitRef(t, repo, "refs/remotes/origin/main", fetched)

	pulled := fixture.advance(t, "pulled")
	checkGitHTTPTransfer(t, proxy, projectUpload, func() error {
		return repo.Pull(ctx, RemoteOptions{}, nil)
	})
	assertGitRef(t, repo, "HEAD", pulled)

	updated := fixture.advance(t, "updated")
	checkGitHTTPTransfer(t, proxy, projectUpload, func() error {
		result, err := repo.Update(ctx, UpdateOptions{Method: UpdateFastForward}, nil)
		if err == nil && result != (UpdateResult{Before: pulled, After: updated}) {
			t.Fatalf("update result = %+v", result)
		}
		return err
	})
	assertGitRef(t, repo, "HEAD", updated)
}

func testGitHTTPMissingUpstream(t *testing.T, proxy *gitRecordingProxy, repo *Repo) {
	t.Helper()
	// A shallow clone fetches only the cloned branch by default. Allow the
	// missing branch to resolve to a tracking ref so Git asks the remote for it.
	repoGit(t, repo, "config", "--replace-all", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	repoGit(t, repo, "config", "branch.main.merge", "refs/heads/absent")
	cfg := proxy.config(t)
	cfg.Auth, cfg.Username = true, "fake-short-user"
	service := gitProxyService(t, &gitTestSecrets{})
	saveGitProxy(t, service, cfg, []byte("xy"))
	repo, err := repo.git.WithProxy(service).Open(repo.Root())
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	checkGitHTTPTransfer(t, proxy, projectUpload, func() error {
		if err := repo.FetchUpstream(t.Context(), func(line string) { lines = append(lines, line) }); !errors.Is(err, ErrNoUpstream) {
			t.Fatalf("fetch missing upstream: %v", err)
		}
		return nil
	})
	if len(lines) == 0 || slices.ContainsFunc(lines, func(line string) bool { return line != "[redacted]" }) {
		t.Fatal("short credentials must mask Git stderr while retaining its error kind")
	}
}

func testGitHTTPRefPushes(t *testing.T, fixture *gitHTTPFixture, proxy *gitRecordingProxy, repo *Repo) {
	t.Helper()
	ctx := t.Context()
	const branch, tag = "delete-me", "release-test"
	repoGit(t, repo, "branch", branch)
	checkGitHTTPTransfer(t, proxy, projectReceive, func() error {
		return repo.Push(ctx, RemoteOptions{Remote: "origin", Branch: branch}, nil)
	})
	if got := fixture.bareGit(t, "for-each-ref", "--format=%(refname)", "refs/heads/"+branch); got != "refs/heads/"+branch {
		t.Fatalf("pushed branch = %q", got)
	}
	checkGitHTTPTransfer(t, proxy, projectReceive, func() error {
		return repo.DeleteRemoteBranch(ctx, "origin", branch, nil)
	})
	if got := fixture.bareGit(t, "for-each-ref", "--format=%(refname)", "refs/heads/"+branch); got != "" {
		t.Fatalf("deleted branch still exists: %q", got)
	}
	repoGit(t, repo, "tag", tag)
	checkGitHTTPTransfer(t, proxy, projectReceive, func() error {
		return repo.PushTag(ctx, "origin", tag, nil)
	})
	if got := fixture.bareGit(t, "for-each-ref", "--format=%(refname)", "refs/tags/"+tag); got != "refs/tags/"+tag {
		t.Fatalf("pushed tag = %q", got)
	}
}

func testGitHTTPRoutePrecedence(t *testing.T, f *gitHTTPFixture, primary *gitRecordingProxy, service *netproxy.Service) {
	t.Helper()
	secondary := f.proxy(t, nil)
	git := f.git.WithProxy(service)
	repo := f.clone(t, git, CloneOptions{})
	checkGitHTTPExplicitProxy(t, repo, primary, secondary)

	cfg := primary.config(t)
	t.Run("manual bypass", func(t *testing.T) {
		cfg.NoProxy = []string{gitTestOrigin}
		saveGitProxy(t, service, cfg, nil)
		checkGitHTTPDirectFetch(t, f, repo, primary, secondary)
	})
	cfg.Mode, cfg.NoProxy = settings.ProxyModeDirect, nil
	withInherited := git
	withInherited.Env = slices.Concat(git.Env, []string{"http_proxy=" + secondary.URL, "ALL_PROXY=" + secondary.URL})
	inherited, err := withInherited.Open(repo.Root())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("direct ignores inherited endpoints", func(t *testing.T) {
		saveGitProxy(t, service, cfg, nil)
		checkGitHTTPDirectFetch(t, f, inherited, primary, secondary)
	})
	cfg.Mode = settings.ProxyModeSystem
	t.Run("system tool environment", func(t *testing.T) {
		saveGitProxy(t, service, cfg, nil)
		checkGitHTTPTransfer(t, secondary, projectUpload, func() error {
			return inherited.Fetch(t.Context(), RemoteOptions{}, nil)
		})
	})
	t.Run("system without endpoints", func(t *testing.T) {
		checkGitHTTPDirectFetch(t, f, repo, primary, secondary)
	})
}

func checkGitHTTPExplicitProxy(t *testing.T, repo *Repo, primary, secondary *gitRecordingProxy) {
	t.Helper()
	repoGit(t, repo, "config", "http.proxy", secondary.URL)
	before := len(primary.log.snapshot())
	fetch := func() error { return repo.Fetch(t.Context(), RemoteOptions{}, nil) }
	t.Run("Git http.proxy overrides application", func(t *testing.T) {
		checkGitHTTPTransfer(t, secondary, projectUpload, fetch)
		if len(primary.log.snapshot()) != before {
			t.Fatal("Git http.proxy also contacted the application proxy")
		}
	})
	t.Run("Git remote proxy overrides http.proxy", func(t *testing.T) {
		repoGit(t, repo, "config", "remote.origin.proxy", primary.URL)
		before := len(secondary.log.snapshot())
		checkGitHTTPTransfer(t, primary, projectUpload, fetch)
		if len(secondary.log.snapshot()) != before {
			t.Fatal("Git remote.origin.proxy also contacted http.proxy")
		}
	})
	repoGit(t, repo, "config", "--unset", "remote.origin.proxy")
	repoGit(t, repo, "config", "--unset", "http.proxy")
}

func TestGitProxySnapshotForExistingRepo(t *testing.T) {
	fixture := newGitHTTPFixture(t)
	started, release := make(chan struct{}, 1), make(chan struct{})
	var pause atomic.Bool
	old := fixture.proxy(t, func(r *http.Request) {
		if r.Method == http.MethodGet && pause.CompareAndSwap(true, false) {
			started <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	})
	next := fixture.proxy(t, nil)
	service := gitProxyService(t, nil)
	saveGitProxy(t, service, old.config(t), nil)
	repo := fixture.clone(t, fixture.git.WithProxy(service), CloneOptions{})
	first := fixture.advance(t, "before proxy change")
	before := len(old.log.snapshot())
	pause.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 2)
	auto := NewAutoFetcher(100*time.Millisecond, func(autoCtx context.Context) error {
		err := repo.FetchUpstream(autoCtx, nil)
		select {
		case done <- err:
		case <-autoCtx.Done():
		}
		return err
	})
	defer auto.Close()
	auto.SetEnabled(true)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("scheduled Git fetch did not reach the old proxy")
	}
	auto.Pause()
	saveGitProxy(t, service, next.config(t), nil)
	close(release)
	waitGitAutoFetch(t, ctx, done)
	assertGitRef(t, repo, "refs/remotes/origin/main", first)
	requireGitHTTPRequests(t, old.log.snapshot()[before:], projectUpload, projectPack)
	if hits := next.log.snapshot(); len(hits) != 0 {
		t.Fatalf("running Git fetch crossed to the new proxy: %v", hits)
	}

	second := fixture.advance(t, "after proxy change")
	before = len(old.log.snapshot())
	auto.Resume()
	waitGitAutoFetch(t, ctx, done)
	auto.SetEnabled(false)
	assertGitRef(t, repo, "refs/remotes/origin/main", second)
	requireGitHTTPRequests(t, next.log.snapshot(), projectUpload, projectPack)
	if hits := old.log.snapshot()[before:]; len(hits) != 0 {
		t.Fatalf("subsequent Git fetch still used the old proxy: %v", hits)
	}
}

func waitGitAutoFetch(t *testing.T, ctx context.Context, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("scheduled Git fetch did not finish", ctx.Err())
	}
}
