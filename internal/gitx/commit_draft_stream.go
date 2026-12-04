package gitx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

func draftCommandOptions() commandOptions {
	return commandOptions{env: slices.Concat(submodulePathspecEnv, []string{
		submoduleReadOnly, "GIT_NO_LAZY_FETCH=1", "GIT_DIFF_OPTS=",
	})}
}

// readDraft feeds stdout to a bounded parser through the normal Repo command
// path. Closing the reader and canceling unblocks the subprocess on parse
// errors or an early result, and it is always reaped before returning.
func (r *Repo) readDraft(ctx context.Context, read func(*bufio.Reader) error, args ...string) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	in, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		options := draftCommandOptions()
		options.stdout = out
		_, err := r.runWith(child, options, args...)
		out.CloseWithError(err)
		done <- err
	}()
	parseErr := read(bufio.NewReader(in))
	in.Close()
	if parseErr != nil {
		cancel()
	}
	commandErr := <-done
	if err := ctx.Err(); err != nil {
		return err
	}
	if parseErr != nil {
		return parseErr
	}
	return commandErr
}

type draftField struct {
	text    string
	clipped bool
	hasNUL  bool
}

// readDraftField drains the complete field and retains at most limit bytes.
// EOF is only valid between fields.
func readDraftField(in *bufio.Reader, delim byte, limit int) (draftField, error) {
	var result draftField
	var text strings.Builder
	for {
		data, err := in.ReadSlice(delim)
		if err == nil {
			data = data[:len(data)-1]
		}
		keep := min(len(data), limit-text.Len())
		text.Write(data[:keep])
		result.clipped = result.clipped || keep < len(data)
		result.hasNUL = result.hasNUL || bytes.IndexByte(data, 0) >= 0
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && (text.Len() != 0 || result.clipped) {
			err = io.ErrUnexpectedEOF
		}
		result.text = text.String()
		return result, err
	}
}

const (
	draftPatchMarker = "[patch truncated]\n"
	draftLineMarker  = "[line omitted]\n"
)

func (d draftDiff) patch(ctx context.Context, c draftChange, limit int) (body string, partial bool, detail string, err error) {
	flags := []string{"--patch", "--numstat", "-z", "--unified=3", "--src-prefix=a/", "--dst-prefix=b/",
		"--diff-filter=" + c.status[:1], "--no-renames"}
	if c.oldPath != "" {
		flags[len(flags)-1] = "--find-renames"
	}
	args := append(d.args(flags...), c.pathspecs()...)
	err = d.repo.readDraft(ctx, func(in *bufio.Reader) error {
		binary, err := c.readNumstat(in)
		if err != nil {
			return err
		}
		if binary {
			detail = "binary file"
			_, err = io.Copy(io.Discard, in)
			return err
		}
		body, partial, detail, err = readDraftPatch(in, limit)
		return err
	}, args...)
	return body, partial, detail, err
}

func (c draftChange) pathspecs() []string {
	short, long := c.oldPath, c.path
	if strings.HasPrefix(c.oldPath, c.path+"/") {
		short, long = c.path, c.oldPath
	}
	paths := []string{":(top,literal)" + long, ":(top,literal,exclude)" + long + "/"}
	switch {
	case short == "":
	case strings.HasPrefix(long, short+"/"):
		// A literal ancestor would also select siblings of the destination.
		// Force an exact glob and exclude the literal spelling of the pattern,
		// which Git can also match before evaluating the glob.
		pattern := draftGlobEscape.Replace(short)
		if pattern == short {
			pattern = "\\" + pattern
		}
		paths = append(paths, ":(top,glob)"+pattern, ":(top,literal,exclude)"+pattern)
	default:
		paths = append(paths, ":(top,literal)"+short, ":(top,literal,exclude)"+short+"/")
	}
	return paths
}

var draftGlobEscape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`)

func (c draftChange) readNumstat(in *bufio.Reader) (bool, error) {
	row, err := readDraftField(in, 0, len(c.path)+64)
	if err != nil {
		return false, fmt.Errorf("gitx: read commit draft numstat for %q: %w", c.path, err)
	}
	added, rest, ok := strings.Cut(row.text, "\t")
	deleted, path, ok2 := strings.Cut(rest, "\t")
	if !ok || !ok2 || row.clipped {
		return false, fmt.Errorf("gitx: malformed commit draft numstat")
	}
	if path == "" && c.oldPath != "" {
		old, err := readDraftField(in, 0, len(c.oldPath))
		if err != nil {
			return false, err
		}
		if old.clipped || old.text != c.oldPath {
			return false, fmt.Errorf("gitx: commit draft rename source changed for %q", c.path)
		}
		current, err := readDraftField(in, 0, len(c.path))
		if err != nil {
			return false, err
		}
		path = current.text
		if current.clipped {
			return false, fmt.Errorf("gitx: commit draft rename destination changed for %q", c.path)
		}
	}
	separator, err := in.ReadByte()
	if err != nil {
		return false, err
	}
	if path != c.path || separator != 0 {
		return false, fmt.Errorf("gitx: unexpected commit draft patch paths for %q", c.path)
	}
	return added == "-" && deleted == "-", nil
}

func (d draftDiff) worktreeGitlink(ctx context.Context, path string) (string, error) {
	var oid string
	// Git's raw worktree OID can be zero or a synthetic blob from rename
	// detection. Only the short submodule patch reports the actual commit.
	args := append(d.args("--patch", "--numstat", "-z", "--no-renames", "--diff-filter=AMT"), ":(top,literal)"+path)
	err := d.repo.readDraft(ctx, func(in *bufio.Reader) error {
		first, err := in.Peek(1)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if first[0] == 0 {
			// A tentative raw change can disappear after comparing the actual
			// worktree commit, leaving only the numstat separator.
			_, _ = in.ReadByte()
			if _, err := in.Peek(1); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return err
			}
			return fmt.Errorf("gitx: unexpected worktree gitlink patch for %q", path)
		}
		if _, err := (draftChange{path: path}).readNumstat(in); err != nil {
			return err
		}
		oid, err = readDraftGitlink(in)
		if err == nil && !validObjectID(oid) {
			return fmt.Errorf("gitx: cannot read new gitlink for %q", path)
		}
		return err
	}, args...)
	return oid, err
}

func readDraftGitlink(in *bufio.Reader) (string, error) {
	const prefix = "+Subproject commit "
	var oid string
	for {
		line, err := readDraftField(in, '\n', len(prefix)+64)
		if errors.Is(err, io.EOF) {
			return oid, nil
		}
		if err != nil {
			return "", err
		}
		if !line.clipped && strings.HasPrefix(line.text, prefix) {
			oid = strings.TrimPrefix(line.text, prefix)
		}
	}
}

func readDraftPatch(in *bufio.Reader, limit int) (body string, partial bool, detail string, err error) {
	var patch strings.Builder
	var binary, hunk, shortened bool
	for {
		lineLimit := draftFilePatchLimit
		if shortened || binary {
			lineLimit = 0
		}
		field, err := readDraftField(in, '\n', lineLimit)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", false, "", err
		}
		binary = binary || field.hasNUL
		if shortened || binary {
			continue
		}
		line := strings.ToValidUTF8(field.text, "\uFFFD") + "\n"
		if field.clipped || len(line) > draftFilePatchLimit {
			line = draftLineMarker
			partial = true
		}
		if patch.Len()+len(line) > limit {
			shortened = true
			continue
		}
		hunk = hunk || strings.HasPrefix(line, "@@ ")
		patch.WriteString(line)
	}
	switch {
	case binary:
		return "", false, "binary file", nil
	case !hunk && (shortened || partial):
		return "", false, "patch budget", nil
	case !hunk:
		return "", false, "metadata only", nil
	case !shortened:
		return patch.String(), partial, "", nil
	}
	prefix := draftLinePrefix(patch.String(), limit-len(draftPatchMarker))
	if !strings.Contains(prefix, "\n@@ ") {
		return "", false, "patch budget", nil
	}
	return prefix + draftPatchMarker, true, "", nil
}

func draftLinePrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	if end := strings.LastIndexByte(text[:limit], '\n'); end >= 0 {
		return text[:end+1]
	}
	// A single line can exceed the whole budget. Keep a valid UTF-8 prefix.
	return strings.ToValidUTF8(text[:limit], "")
}
