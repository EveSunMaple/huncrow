package gitx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	draftFilePatchLimit = 8 * 1024
	draftLargeBlob      = 1024 * 1024
	draftGitlink        = "160000"
	draftAbsentMode     = "000000"
	draftSummaryReserve = len(" [summary: generated artifact]")
	draftGitlinkPathCap = 128 * 1024
)

type draftDiff struct {
	repo *Repo
	base string
	all  bool
}

type draftChange struct {
	status, oldMode, newMode, oldOID, newOID string
	path, oldPath, label                     string
}

func (d draftDiff) args(flags ...string) []string {
	// Older Git releases lack --no-relative. Run at the repo root and
	// override diff.relative through config on versions that support it.
	args := []string{"-c", noFileMonitor, "-c", "diff.mnemonicPrefix=false", "-c", "diff.relative=false", "diff",
		"--no-ext-diff", "--no-textconv", "--no-color",
		"--submodule=short", "--ignore-submodules=dirty", "--no-abbrev",
		"--ita-invisible-in-index", "-O" + d.repo.git.nullDevice()}
	if !d.all {
		args = append(args, "--cached")
	}
	args = append(args, flags...)
	return append(args, d.base, "--")
}

func (d draftDiff) manifest(ctx context.Context, budget int, result *CommitDraftContext) ([]draftChange, int, error) {
	var changes []draftChange
	var reserved int
	err := d.repo.readDraft(ctx, func(in *bufio.Reader) error {
		for {
			change, clipped, err := readDraftChange(in, budget-reserved, d.all)
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if d.all && !clipped && change.newMode == draftGitlink {
				oid, err := d.worktreeGitlink(ctx, change.path)
				if err != nil {
					return err
				}
				if oid == "" || (change.oldPath == "" && change.oldMode == draftGitlink && oid == change.oldOID) {
					continue
				}
				change.newOID = oid
			}
			result.Files++
			if !clipped {
				change.label = change.manifestLabel()
				cost := len(change.label) + change.suffixReserve() + 1
				if cost <= budget-reserved {
					changes = append(changes, change)
					reserved += cost
					continue
				}
			}
			result.Unlisted++
		}
	}, d.args("--raw", "-z", "--find-renames")...)
	return changes, reserved, err
}

func readDraftChange(in *bufio.Reader, limit int, worktree bool) (draftChange, bool, error) {
	header, err := in.ReadSlice(0)
	if err != nil {
		if len(header) != 0 && errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return draftChange{}, false, err
	}
	fields := strings.Fields(strings.TrimSuffix(string(header), "\x00"))
	if len(fields) != 5 || len(fields[0]) != 7 || fields[0][0] != ':' ||
		len(fields[1]) != 6 || !validObjectID(fields[2]) || !validObjectID(fields[3]) {
		return draftChange{}, false, fmt.Errorf("gitx: invalid commit draft diff header")
	}
	if fields[4] == "U" {
		return draftChange{}, false, ErrConflicts
	}
	c := draftChange{status: fields[4], oldMode: fields[0][1:], newMode: fields[1], oldOID: fields[2], newOID: fields[3]}
	if worktree && c.newMode == draftGitlink {
		// Verify worktree gitlinks even when their paths cannot fit in the manifest.
		limit = draftGitlinkPathCap
	}
	var clipped bool
	c.path, clipped, err = readDraftPath(in, limit)
	if err != nil {
		return draftChange{}, false, err
	}
	if strings.HasPrefix(c.status, "R") {
		c.oldPath = c.path
		var secondClipped bool
		c.path, secondClipped, err = readDraftPath(in, limit)
		clipped = clipped || secondClipped
	}
	return c, clipped, err
}

func readDraftPath(in *bufio.Reader, limit int) (string, bool, error) {
	field, err := readDraftField(in, 0, limit)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return field.text, field.clipped, err
}

func (c draftChange) manifestLabel() string {
	name := strconv.Quote(c.path)
	if c.oldPath != "" {
		name = strconv.Quote(c.oldPath) + " -> " + name
	}
	return fmt.Sprintf("%s %s (%s -> %s)", c.status, name, c.oldMode, c.newMode)
}

func (c draftChange) isGitlink() bool {
	return c.oldMode == draftGitlink || c.newMode == draftGitlink
}

func (c draftChange) suffixReserve() int {
	if c.isGitlink() {
		return len(c.gitlinkLabel(c.newOID))
	}
	return draftSummaryReserve
}

func (c draftChange) gitlinkLabel(newOID string) string {
	oldOID := c.oldOID
	if c.oldMode != draftGitlink {
		oldOID = "-"
	}
	if c.newMode != draftGitlink {
		newOID = "-"
	}
	return " [gitlink: " + oldOID + " -> " + newOID + "]"
}

func (c draftChange) omission() string {
	for _, path := range []string{c.oldPath, c.path} {
		name := strings.ToLower(path[strings.LastIndexByte(path, '/')+1:])
		switch name {
		case "go.sum", "cargo.lock", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml",
			"yarn.lock", "bun.lock", "bun.lockb", "poetry.lock", "pipfile.lock", "gemfile.lock",
			"composer.lock", "flake.lock", "uv.lock", "deno.lock", "mix.lock", "pubspec.lock":
			return "lock file"
		}
		for _, suffix := range []string{".pb.go", ".min.js", ".min.css", ".map"} {
			if strings.HasSuffix(name, suffix) {
				return "generated artifact"
			}
		}
	}
	return ""
}

func (d draftDiff) material(ctx context.Context, c draftChange, sizes draftSizes, limit int) (suffix, body string, partial bool, err error) {
	if c.isGitlink() {
		return c.gitlinkLabel(c.newOID), "", false, nil
	}
	reason := c.omission()
	if reason == "" {
		reason, err = d.sizeOmission(ctx, c, sizes)
		if err != nil {
			return "", "", false, err
		}
	}
	if reason == "" {
		switch {
		case c.oldMode != draftAbsentMode && c.oldOID == c.newOID:
			reason = "metadata only"
		case limit <= len(draftPatchMarker):
			reason = "patch budget"
		}
	}
	if reason == "" {
		body, partial, reason, err = d.patch(ctx, c, limit)
		if err != nil {
			return "", "", false, err
		}
	}
	if body == "" {
		return " [summary: " + reason + "]", "", false, nil
	}
	if partial {
		return " [partial patch]", body, true, nil
	}
	return "", body, false, nil
}
