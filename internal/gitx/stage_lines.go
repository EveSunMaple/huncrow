package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrChanged reports that the working tree or index changed since it was read.
var ErrChanged = errors.New("gitx: the file changed since it was read")

// ErrNotLineBased reports binary content, an ASCII-incompatible encoding,
// or a Git attribute incompatible with line edits.
var ErrNotLineBased = errors.New("gitx: the file is not line-based text")

// StageLines stages selected index-to-working-tree changes from a FileVersions
// snapshot, using Git's line-ending normalization. The working tree is untouched.
func (r *Repo) StageLines(ctx context.Context, rel string, from FileVersions, sel []LineSelection) error {
	return r.updateIndexLines(ctx, rel, from, sel, false)
}

// UnstageLines reverses selected HEAD-to-index changes from a FileVersions
// snapshot. The working tree is untouched.
func (r *Repo) UnstageLines(ctx context.Context, rel string, from FileVersions, sel []LineSelection) error {
	return r.updateIndexLines(ctx, rel, from, sel, true)
}

func (r *Repo) updateIndexLines(ctx context.Context, rel string, from FileVersions, sel []LineSelection, unstage bool) error {
	return r.write(ctx, func() (err error) {
		root, err := r.openLineRoot(rel)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, root.Close()) }()
		current, err := r.checkedLineVersions(ctx, root, rel, from, unstage)
		if err != nil {
			return err
		}
		if err := r.checkLineAttrs(ctx, rel); err != nil {
			return err
		}
		old, newFile := current.head(), current.index()
		if !unstage {
			old = newFile
			newFile, err = r.cleanLineWorktree(ctx, root, rel, current)
			if err != nil {
				return err
			}
		}
		next, err := selectFileLines(old, newFile, sel, unstage)
		if err != nil || next.sameContent(current.index()) {
			return err
		}
		if err := r.verifyLineWorktree(root, rel, current.worktree); err != nil {
			return err
		}
		return r.writeLineIndex(ctx, rel, next)
	})
}

func (r *Repo) writeLineIndex(ctx context.Context, rel string, next lineFile) error {
	args := []string{"-c", "core.hooksPath=" + r.git.nullDevice(), "-c", noFileMonitor, "update-index"}
	if !next.exists {
		_, err := r.run(ctx, append(args, "--force-remove", "--", rel)...)
		return err
	}
	options := commandOptions{stdin: bytes.NewReader(next.data)}
	out, err := r.runWith(ctx, options, "hash-object", "-w", "--stdin", "--no-filters")
	if err != nil {
		return err
	}
	oid, err := lineObjectID(out)
	if err != nil {
		return err
	}
	_, err = r.run(ctx, append(args, "--add", "--cacheinfo", next.mode+","+oid+","+rel)...)
	return err
}

func lineObjectID(out []byte) (string, error) {
	oid := strings.TrimSuffix(string(out), "\n")
	if !validObjectID(oid) {
		return "", fmt.Errorf("gitx: invalid object ID from hash-object: %q", out)
	}
	return oid, nil
}

type lineFile struct {
	data   []byte
	mode   string
	exists bool
}

func (s fileVersionState) head() lineFile {
	return lineFile{data: s.Head, mode: s.headMode, exists: s.InHead}
}

func (s fileVersionState) index() lineFile {
	return lineFile{data: s.Index, mode: s.Mode, exists: s.InIndex}
}

func (s fileVersionState) working() lineFile {
	return lineFile{data: s.Worktree, mode: gitWorktreeMode(s.worktree), exists: s.InWorktree}
}

func (f lineFile) sameContent(other lineFile) bool {
	return f.exists == other.exists && bytes.Equal(f.data, other.data)
}

func selectFileLines(old, new lineFile, sel []LineSelection, reverse bool) (lineFile, error) {
	if !lineBased(old.data) || !lineBased(new.data) {
		return lineFile{}, ErrNotLineBased
	}
	base, target := old, new
	if reverse {
		base, target = new, old
	}
	data := selectLines(old.data, new.data, sel, reverse)
	if bytes.Equal(data, base.data) {
		if !reverse || len(old.data) != 0 || len(new.data) != 0 || !selectsEmptyFile(sel) {
			return base, nil
		}
	}
	exists, mode := len(data) > 0 || target.exists, base.mode
	if !base.exists {
		mode = target.mode
	}
	if mode == "120000" && exists && len(data) == 0 {
		return lineFile{}, errors.New("gitx: symbolic link target is empty")
	}
	return lineFile{data: data, mode: mode, exists: exists}, nil
}

func lineBased(data []byte) bool {
	return bytes.IndexByte(data, 0) == -1 &&
		!bytes.HasPrefix(data, []byte{0xff, 0xfe}) && !bytes.HasPrefix(data, []byte{0xfe, 0xff})
}

func selectsEmptyFile(sel []LineSelection) bool {
	for _, selected := range sel {
		if selected.OldStart == 0 && selected.NewStart == 0 && selected.OldEnd >= 0 && selected.NewEnd >= 0 {
			return true
		}
	}
	return false
}
