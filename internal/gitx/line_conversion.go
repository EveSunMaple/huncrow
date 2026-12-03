package gitx

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func (r *Repo) checkLineAttrs(ctx context.Context, rel string) error {
	out, err := r.run(ctx, "-c", noFileMonitor, "check-attr", "--all", "-z", "--", rel)
	if err != nil || len(out) == 0 {
		return err
	}
	fields := bytes.Split(out[:len(out)-1], []byte{0})
	if out[len(out)-1] != 0 || len(fields)%3 != 0 {
		return fmt.Errorf("gitx: invalid attribute records for %q", rel)
	}
	for i := 0; i < len(fields); i += 3 {
		if string(fields[i]) != rel {
			return fmt.Errorf("gitx: unexpected attribute path %q", fields[i])
		}
		switch name := string(fields[i+1]); name {
		case "filter", "ident", "working-tree-encoding":
			// Git also prints "unset" for a driver named unset.
			return fmt.Errorf("%w: %q has attribute %s", ErrNotLineBased, rel, name)
		}
	}
	return nil
}

func (r *Repo) cleanLineWorktree(ctx context.Context, root *os.Root, rel string, current fileVersionState) (lineFile, error) {
	working := current.working()
	if !lineBased(working.data) {
		return lineFile{}, ErrNotLineBased
	}
	if current.Mode == "120000" || working.mode == "120000" || !bytes.Contains(working.data, []byte("\r\n")) {
		return working, nil
	}
	data, err := r.withLineConversion(ctx, rel, func(opts commandOptions) ([]byte, error) {
		if err := r.verifyLineWorktree(root, rel, current.worktree); err != nil {
			return nil, err
		}
		// add loads the index, preserving indexed attributes and Git's
		// compatibility rules for text=auto and existing CRLF blobs.
		if _, err := r.runLineConversion(ctx, opts, "--literal-pathspecs", "add", "-f", "--", rel); err != nil {
			return nil, err
		}
		actual, err := readWorktreeFile(root, rel, current.worktree)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(actual, working.data) {
			return nil, ErrChanged
		}
		return r.runLineConversion(ctx, opts, "cat-file", "blob", ":0:"+rel)
	})
	working.data = data
	return working, err
}

func (r *Repo) checkoutLineFile(ctx context.Context, rel string, file lineFile) (lineFile, error) {
	if !file.exists || file.mode == "120000" || bytes.IndexByte(file.data, '\n') == -1 {
		return file, nil
	}
	data, err := r.withLineConversion(ctx, rel, func(opts commandOptions) ([]byte, error) {
		input := opts
		input.stdin = bytes.NewReader(file.data)
		out, err := r.runLineConversion(ctx, input, "hash-object", "-w", "--stdin", "--no-filters")
		if err != nil {
			return nil, err
		}
		oid, err := lineObjectID(out)
		if err != nil {
			return nil, err
		}
		// The index reference loads indexed attributes. Use a different
		// entry so converting .gitattributes still consults the original.
		name := ".huncrow-line-conversion-" + rand.Text()
		if _, err := r.runLineConversion(ctx, opts, "update-index", "--add", "--cacheinfo", file.mode+","+oid+","+name); err != nil {
			return nil, err
		}
		return r.runLineConversion(ctx, opts, "cat-file", "--filters", "--path="+rel, ":0:"+name)
	})
	file.data = data
	return file, err
}

// withLineConversion gives Git a private index and object directory. Only the
// target and the indexed attributes that affect it are copied into the index.
func (r *Repo) withLineConversion(ctx context.Context, rel string, fn func(commandOptions) ([]byte, error)) (_ []byte, err error) {
	objects, err := r.run(ctx, "rev-parse", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	objectDir := strings.TrimSuffix(string(objects), "\n")
	if objectDir == "" {
		return nil, errors.New("gitx: Git returned an empty object directory")
	}
	var parent string
	if r.git.WSLDistro != "" {
		parent = r.gitDir
	}
	dir, err := os.MkdirTemp(parent, "huncrow-line-conversion-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	env, err := r.lineConversionEnv(dir, objectDir)
	if err != nil {
		return nil, err
	}
	opts := commandOptions{env: env}
	if err := os.Mkdir(filepath.Join(dir, "objects"), 0o700); err != nil {
		return nil, err
	}
	if err := r.copyLineIndex(ctx, rel, opts); err != nil {
		return nil, err
	}
	return fn(opts)
}

func (r *Repo) lineConversionEnv(dir, objectDir string) ([]string, error) {
	objects, index := filepath.Join(dir, "objects"), filepath.Join(dir, "index")
	if r.git.WSLDistro != "" {
		linuxDir, err := r.git.execHostPath(dir)
		if err != nil {
			return nil, err
		}
		objects, index = path.Join(linuxDir, "objects"), path.Join(linuxDir, "index")
		if !path.IsAbs(objectDir) {
			linuxRoot, err := r.git.execHostPath(r.root)
			if err != nil {
				return nil, err
			}
			objectDir = path.Join(linuxRoot, objectDir)
		}
	} else {
		objectDir = filepath.FromSlash(objectDir)
		if !filepath.IsAbs(objectDir) {
			objectDir = filepath.Join(r.root, objectDir)
		}
		objectDir = filepath.ToSlash(objectDir)
	}
	return []string{
		"GIT_OBJECT_DIRECTORY=" + objects,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + r.lineAlternates(objectDir),
		"GIT_INDEX_FILE=" + index,
	}, nil
}

func (r *Repo) lineAlternates(objectDir string) string {
	// Git supports C-quoted alternate paths, including embedded separators.
	alternates := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(objectDir) + `"`
	if r.git.WSLDistro == "" && r.trust == nil {
		for _, entry := range slices.Backward(r.git.Env) {
			key, value, _ := strings.Cut(entry, "=")
			if strings.EqualFold(key, "GIT_ALTERNATE_OBJECT_DIRECTORIES") {
				if value != "" {
					alternates += string(os.PathListSeparator) + value
				}
				break
			}
		}
	}
	return alternates
}

func (r *Repo) copyLineIndex(ctx context.Context, rel string, opts commandOptions) error {
	args := []string{"-c", noFileMonitor, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", rel, ".gitattributes"}
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		args = append(args, path.Join(dir, ".gitattributes"))
	}
	records, err := r.run(ctx, args...)
	if err != nil || len(records) == 0 {
		return err
	}
	opts.stdin = bytes.NewReader(records)
	_, err = r.runLineConversion(ctx, opts, "update-index", "-z", "--index-info")
	return err
}

func (r *Repo) runLineConversion(ctx context.Context, opts commandOptions, args ...string) ([]byte, error) {
	config := []string{
		"-c", "core.hooksPath=" + r.git.nullDevice(), "-c", noFileMonitor,
		"-c", "core.splitIndex=false", "-c", "core.sparseCheckout=false",
	}
	return r.runWith(ctx, opts, append(config, args...)...)
}
