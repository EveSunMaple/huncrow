package gitx

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Remote describes a configured remote's first effective fetch and push URLs.
// Remote values are safe to share.
type Remote struct{ Name, FetchURL, PushURL string }

// Remotes lists configured remotes without contacting them.
func (r *Repo) Remotes(ctx context.Context) ([]Remote, error) {
	out, err := r.run(ctx, "remote")
	if err != nil {
		return nil, err
	}
	var remotes []Remote
	for line := range strings.Lines(string(out)) {
		name := strings.TrimSuffix(line, "\n")
		fetch, err := r.run(ctx, "remote", "get-url", "--", name)
		if err != nil {
			return nil, err
		}
		push, err := r.run(ctx, "remote", "get-url", "--push", "--", name)
		if err != nil {
			return nil, err
		}
		remotes = append(remotes, Remote{name, strings.TrimSuffix(string(fetch), "\n"), strings.TrimSuffix(string(push), "\n")})
	}
	return remotes, nil
}

// AddRemote configures a remote without fetching it.
func (r *Repo) AddRemote(ctx context.Context, name, url string) error {
	url, err := r.git.execRemotePath(url)
	if err != nil {
		return err
	}
	return r.changeRemote(ctx, "add", name, url)
}

// RemoveRemote removes a remote and its remote-tracking references.
func (r *Repo) RemoveRemote(ctx context.Context, name string) error {
	return r.changeRemote(ctx, "remove", name)
}

// RenameRemote renames a remote and its remote-tracking references.
func (r *Repo) RenameRemote(ctx context.Context, old, new string) error {
	return r.changeRemote(ctx, "rename", old, new)
}

// SetRemoteURL changes a remote's first fetch URL.
func (r *Repo) SetRemoteURL(ctx context.Context, name, url string) error {
	url, err := r.git.execRemotePath(url)
	if err != nil {
		return err
	}
	return r.changeRemote(ctx, "set-url", name, url)
}

func (g Git) execRemotePath(remote string) (string, error) {
	if g.WSLDistro == "" {
		return remote, nil
	}
	if strings.HasPrefix(remote, "file://") {
		return g.execFileRemotePath(remote)
	}
	if strings.HasPrefix(remote, "//") || strings.HasPrefix(remote, `\`) ||
		windowsDrivePath(remote) && !strings.HasPrefix(remote[2:], "//") {
		return g.execHostPath(remote)
	}
	return remote, nil
}

func (g Git) execFileRemotePath(remote string) (string, error) {
	u, err := url.Parse(remote)
	if err != nil {
		return "", fmt.Errorf("gitx: invalid file URL: %w", err)
	}
	if u.User != nil {
		return remote, nil
	}
	name := u.Path
	local := u.Host == "" || strings.EqualFold(u.Host, "localhost")
	switch {
	case strings.EqualFold(u.Host, "wsl.localhost"), strings.EqualFold(u.Host, "wsl$"):
		name = "//" + u.Host + name
	case !local:
		return remote, nil
	case windowsDrivePath(strings.TrimPrefix(name, "/")):
		name = strings.TrimPrefix(name, "/")
	case strings.HasPrefix(name, "//"):
	default:
		return remote, nil
	}
	name, err = g.execHostPath(name)
	if err != nil {
		return "", err
	}
	u.Host, u.Path, u.RawPath = "", name, ""
	return u.String(), nil
}

func windowsDrivePath(name string) bool {
	if len(name) < 3 || name[1] != ':' || name[2] != '/' && name[2] != '\\' {
		return false
	}
	drive := name[0] | ' '
	return drive >= 'a' && drive <= 'z'
}

func (r *Repo) changeRemote(ctx context.Context, op string, values ...string) error {
	for _, value := range values {
		if value == "" || strings.IndexByte(value, 0) >= 0 {
			return fmt.Errorf("gitx: empty or invalid remote %s argument %q", op, value)
		}
	}
	args := []string{"remote", op}
	switch op {
	case "add", "set-url":
		args = append(args, "--")
	default:
		// Older Git versions parse rename and remove positionals without --.
		for _, name := range values {
			if err := validateRefArgument(name); err != nil {
				return err
			}
		}
	}
	return r.write(ctx, func() error {
		_, err := r.run(ctx, append(args, values...)...)
		return err
	})
}

// DeleteRemoteBranch deletes the named branch on a configured remote.
// Progress runs under the write lock and must not write to the same repository.
func (r *Repo) DeleteRemoteBranch(ctx context.Context, remote, branch string, progress func(string)) error {
	ref, err := remotePushRef(branch, localBranchPrefix)
	if err != nil {
		return err
	}
	return r.pushSingleRef(ctx, remote, ref, true, progress)
}

// PushTag pushes one tag to a configured remote.
// Progress runs under the write lock and must not write to the same repository.
func (r *Repo) PushTag(ctx context.Context, remote, tag string, progress func(string)) error {
	ref, err := remotePushRef(tag, tagPrefix)
	if err != nil {
		return err
	}
	return r.pushSingleRef(ctx, remote, ref, false, progress)
}

func remotePushRef(name, prefix string) (string, error) {
	if strings.HasPrefix(name, "refs/") && !strings.HasPrefix(name, prefix) {
		return "", fmt.Errorf("gitx: expected a ref under %s, got %q", prefix, name)
	}
	short := strings.TrimPrefix(name, prefix)
	if err := validateRefArgument(short); err != nil {
		return "", err
	}
	return prefix + short, nil
}

func (r *Repo) pushSingleRef(ctx context.Context, remote, ref string, deleteRef bool, progress func(string)) error {
	if err := validateRefArgument(remote); err != nil {
		return err
	}
	return r.write(ctx, func() error {
		if _, err := r.run(ctx, "check-ref-format", ref); err != nil {
			return err
		}
		if _, err := r.run(ctx, "remote", "get-url", "--push", "--", remote); err != nil {
			return err
		}
		args := []string{"push", "--no-follow-tags", "--", remote, ref + ":" + ref}
		if deleteRef {
			args = []string{"push", "--no-follow-tags", "--delete", "--", remote, ref}
		}
		return r.runRemoteCommand(ctx, commandOptions{progress: progress}, args...)
	})
}
