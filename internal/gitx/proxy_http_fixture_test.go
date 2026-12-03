package gitx

import (
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

const gitTestOrigin = "::ffff:127.0.0.1"

type gitHTTPLog struct {
	mu       sync.Mutex
	requests []string
}

func (l *gitHTTPLog) record(r *http.Request) {
	l.mu.Lock()
	l.requests = append(l.requests, r.Method+" "+r.URL.RequestURI())
	l.mu.Unlock()
}

func (l *gitHTTPLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.requests)
}

type gitHTTPFixture struct {
	git     Git
	seed    *Repo
	bare    string
	origin  *httptest.Server
	log     gitHTTPLog
	repoURL string
}

func newGitHTTPFixture(t *testing.T) *gitHTTPFixture {
	t.Helper()
	fixture := &gitHTTPFixture{git: newTestGit(t), seed: newTestRepo(t)}
	fixture.git.Env = slices.DeleteFunc(fixture.git.Env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return slices.Contains(gitTestProxyKeys[:], strings.ToLower(key))
	})
	repos := t.TempDir()
	backend := &cgi.Handler{
		Path: gitHTTPBackend(t, fixture.git), Dir: repos,
		Env: slices.Concat(fixture.git.Env, []string{"GIT_PROJECT_ROOT=" + repos, "GIT_HTTP_EXPORT_ALL=1"}),
	}
	fixture.origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.log.record(r)
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(fixture.origin.Close)
	_, port, err := net.SplitHostPort(fixture.origin.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// This is a numeric loopback destination. The default IPv4/IPv6 loopback
	// bypass entries do not match its IPv4-mapped spelling in libcurl.
	originURL := "http://" + net.JoinHostPort(gitTestOrigin, port)
	fixture.repoURL = originURL + "/project.git"
	fixture.bare = filepath.Join(repos, "project.git")
	fixture.seedSubmodule(t, originURL, repos)
	repoGit(t, fixture.seed, "clone", "--bare", "--", fixture.seed.Root(), fixture.bare)
	fixture.bareGit(t, "config", "http.receivepack", "true")
	return fixture
}

func gitHTTPBackend(t *testing.T, git Git) string {
	t.Helper()
	out, err := git.run(t.Context(), "", commandOptions{}, "--exec-path")
	if err != nil {
		t.Fatal(err)
	}
	backend, err := exec.LookPath(filepath.Join(strings.TrimSpace(string(out)), "git-http-backend"))
	if err != nil {
		t.Fatal(err)
	}
	return backend
}

func (f *gitHTTPFixture) seedSubmodule(t *testing.T, originURL, repos string) {
	t.Helper()
	sub := newTestRepo(t)
	putGitFile(t, sub, "proof.txt", "submodule content\n")
	repoGit(t, sub, "add", "proof.txt")
	repoGit(t, sub, "commit", "-m", "submodule proof")
	subDir := filepath.Join(repos, "sub.git")
	repoGit(t, sub, "clone", "--bare", "--", sub.Root(), subDir)
	oid := strings.TrimSpace(string(repoGit(t, sub, "rev-parse", "HEAD")))
	repoGit(t, f.seed, "config", "--file", ".gitmodules", "submodule.module.path", "module")
	repoGit(t, f.seed, "config", "--file", ".gitmodules", "submodule.module.url", originURL+"/sub.git")
	repoGit(t, f.seed, "update-index", "--add", "--cacheinfo", "160000,"+oid+",module")
	repoGit(t, f.seed, "add", ".gitmodules")
	repoGit(t, f.seed, "commit", "-m", "project proof")
}

func (f *gitHTTPFixture) bareGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := f.git.run(t.Context(), "", commandOptions{}, append([]string{"--git-dir=" + f.bare}, args...)...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func (f *gitHTTPFixture) advance(t *testing.T, message string) string {
	t.Helper()
	repoGit(t, f.seed, "commit", "--allow-empty", "-m", message)
	repoGit(t, f.seed, "push", "--", f.bare, "main")
	return strings.TrimSpace(string(repoGit(t, f.seed, "rev-parse", "HEAD")))
}

func (f *gitHTTPFixture) clone(t *testing.T, git Git, opts CloneOptions) *Repo {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "checkout")
	if err := git.Clone(t.Context(), f.repoURL, dir, opts, nil); err != nil {
		t.Fatal(err)
	}
	repo, err := git.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

type gitRecordingProxy struct {
	*httptest.Server
	log gitHTTPLog
}

func (f *gitHTTPFixture) proxy(t *testing.T, before func(*http.Request)) *gitRecordingProxy {
	t.Helper()
	target, err := url.Parse(f.origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(target)
	transport := &http.Transport{}
	forward.Transport = transport
	t.Cleanup(transport.CloseIdleConnections)
	proxy := &gitRecordingProxy{}
	proxy.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || r.URL.Scheme != "http" || r.URL.Hostname() != gitTestOrigin {
			http.Error(w, "unexpected test proxy destination", http.StatusBadRequest)
			return
		}
		proxy.log.record(r)
		if before != nil {
			before(r)
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Server.Close)
	return proxy
}

func (p *gitRecordingProxy) config(t *testing.T) settings.ProxyConfig {
	t.Helper()
	host, port, err := net.SplitHostPort(p.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	config := settings.ProxyConfig{Mode: settings.ProxyModeHTTP, Host: host, TestURL: "http://127.0.0.1"}
	config.Port, err = strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func requireGitHTTPRequests(t *testing.T, got []string, want ...string) {
	t.Helper()
	for _, request := range want {
		if !slices.Contains(got, request) {
			t.Fatalf("Git HTTP traffic %v did not contain %q", got, request)
		}
	}
}

func checkGitHTTPDirectFetch(t *testing.T, f *gitHTTPFixture, repo *Repo, proxies ...*gitRecordingProxy) {
	t.Helper()
	before := len(f.log.snapshot())
	counts := make([]int, len(proxies))
	for i, proxy := range proxies {
		counts[i] = len(proxy.log.snapshot())
	}
	if err := repo.Fetch(t.Context(), RemoteOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	requireGitHTTPRequests(t, f.log.snapshot()[before:], projectUpload)
	for i, proxy := range proxies {
		if len(proxy.log.snapshot()) != counts[i] {
			t.Fatal("direct fetch unexpectedly contacted a recording proxy")
		}
	}
}

func assertGitRef(t *testing.T, repo *Repo, ref, want string) {
	t.Helper()
	if got := strings.TrimSpace(string(repoGit(t, repo, "rev-parse", ref))); got != want {
		t.Fatalf("%s = %q, want %q", ref, got, want)
	}
}
