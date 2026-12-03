package gitx

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNoUpstream reports that there is no remote upstream branch to fetch.
var ErrNoUpstream = errors.New("gitx: no remote upstream branch to fetch")

// FetchUpstream fetches only the current branch's remote upstream, without
// tags, and updates its remote-tracking ref. It returns ErrNoUpstream if there
// is no direct remote-tracking destination or the upstream ref is missing
// on the remote.
// Progress runs synchronously under the repository write lock and must not
// call a write method on the same repository.
func (r *Repo) FetchUpstream(ctx context.Context, progress func(string)) error {
	return r.write(ctx, func() error {
		upstream, err := r.fetchUpstreamTarget(ctx)
		if err != nil {
			return err
		}
		// Fetch dereferences symbolic destinations, which could update another ref.
		if _, err := r.run(ctx, "symbolic-ref", "--quiet", "--", upstream.tracking); err == nil {
			return ErrNoUpstream
		} else if !hasExitCode(err, 1) {
			return err
		}
		remote, err := r.git.execRemotePath(upstream.remote)
		if err != nil {
			return err
		}
		// The explicit refspec is the only mapping, even if the remote has more.
		args := []string{"fetch", "--no-tags", "--no-prune", "--no-recurse-submodules", "--refmap="}
		if r.git.versionAtLeast(2, 29) {
			// Preserve FETCH_HEAD for manual operations and avoid change notifications on a skip.
			args = append(args, "--no-write-fetch-head")
		}
		args = append(args, "--", remote, "+"+upstream.source+":"+upstream.tracking)
		err = r.runRemoteCommand(ctx, progress, args...)
		if missingFetchUpstreamRef(ctx, err, upstream.source) {
			return ErrNoUpstream
		}
		return err
	})
}

type fetchUpstreamTarget struct {
	remote, source, tracking string
}

func (r *Repo) fetchUpstreamTarget(ctx context.Context) (fetchUpstreamTarget, error) {
	branch, err := r.currentBranchRef(ctx)
	if err != nil {
		return fetchUpstreamTarget{}, err
	}
	if !strings.HasPrefix(branch, localBranchPrefix) {
		return fetchUpstreamTarget{}, ErrNoUpstream
	}
	// Git's upstream atoms require both branch.remote and branch.merge and
	// resolve the tracking ref using the remote's fetch mappings.
	const format = "--format=%(refname)%00%(upstream:remotename)%00%(upstream:remoteref)%00%(upstream)"
	out, err := r.run(ctx, "for-each-ref", format, "--", branch)
	if err != nil {
		return fetchUpstreamTarget{}, err
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(fields) != 4 {
			return fetchUpstreamTarget{}, fmt.Errorf("gitx: invalid fetch upstream record %q", line)
		}
		if fields[0] != branch {
			continue
		}
		remote, source, tracking := fields[1], fields[2], fields[3]
		if remote == "" || remote == "." || !strings.HasPrefix(tracking, remoteBranchPrefix) || strings.HasPrefix(source, tagPrefix) {
			return fetchUpstreamTarget{}, ErrNoUpstream
		}
		if err := validateRefArgument(remote); err != nil {
			return fetchUpstreamTarget{}, err
		}
		if !strings.HasPrefix(source, "refs/") || strings.ContainsAny(source, ":*\x00") || strings.ContainsAny(tracking, ":*\x00") {
			return fetchUpstreamTarget{}, fmt.Errorf("gitx: invalid fetch upstream refspec %q to %q", source, tracking)
		}
		return fetchUpstreamTarget{remote: remote, source: source, tracking: tracking}, nil
	}
	return fetchUpstreamTarget{}, ErrNoUpstream
}

func missingFetchUpstreamRef(ctx context.Context, err error, source string) bool {
	var exit *exec.ExitError
	if ctx.Err() != nil || errors.Is(err, ErrAuthRequired) || !errors.As(err, &exit) {
		return false
	}
	want := "fatal: couldn't find remote ref " + source
	for line := range strings.Lines(string(exit.Stderr)) {
		if strings.TrimRight(line, "\r\n") == want {
			return true
		}
	}
	return false
}
