package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Use Git's POSIX shell, available with Git for Windows, and pass filesystem
// paths via quoted environment variables and arguments. Git owns the moved
// message directory until the sequencer finishes, aborts, or quits.
const rebaseSequenceEditor = `sh -c 'mv "$HUNCROW_REBASE_FILES" "${1%/*}/huncrow-messages" && cp "$HUNCROW_REBASE_TODO" "$1"' huncrow-rebase`
const rebaseMessagesPath = "rebase-merge/huncrow-messages/"

const amendMessageArgs = "--amend --only --allow-empty --allow-empty-message --cleanup=verbatim"

func (r *Repo) interactiveRebase(ctx context.Context, base string, steps []RebaseStep, autostash bool) (err error) {
	if r.trust != nil {
		if err := r.trust.Validate(); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp(r.gitDir, "huncrow-rebase-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	messages, todo := filepath.Join(dir, "messages"), filepath.Join(dir, "todo")
	if err := os.Mkdir(messages, 0o700); err != nil {
		return err
	}
	plan := rebaseTodo{dir: messages, legacyFixup: !r.git.versionAtLeast(2, 31)}
	todoText, err := plan.build(steps)
	if err != nil {
		return err
	}
	if err := os.WriteFile(todo, []byte(todoText), 0o600); err != nil {
		return err
	}
	return r.runInteractiveRebase(ctx, todo, messages, interactiveRebaseArgs(base, steps, autostash))
}

func interactiveRebaseArgs(base string, steps []RebaseStep, autostash bool) []string {
	args := []string{"-c", "rebase.updateRefs=false"}
	// Plain picks should replay their existing messages verbatim. Native
	// squash relies on Git's commit message cleanup for its default text.
	if !slices.ContainsFunc(steps, func(step RebaseStep) bool { return step.Action == RebaseSquash }) {
		args = append(args, "-c", "commit.cleanup=verbatim")
	}
	args = append(args, "rebase", "-i", "--no-autosquash", "--no-rebase-merges",
		"--no-fork-point", "--keep-empty", "--allow-empty-message", "--reschedule-failed-exec", autostashArg(autostash))
	if base == "" {
		return append(args, "--root")
	}
	return append(args, "--", base)
}

func (r *Repo) runInteractiveRebase(ctx context.Context, todo, messages string, args []string) error {
	todo, err := r.git.execHostPath(todo)
	if err != nil {
		return err
	}
	messages, err = r.git.execHostPath(messages)
	if err != nil {
		return err
	}
	var stashConflict bool
	options := commandOptions{
		env: []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=" + rebaseSequenceEditor,
			"HUNCROW_REBASE_TODO=" + filepath.ToSlash(todo), "HUNCROW_REBASE_FILES=" + filepath.ToSlash(messages)},
		progress: func(line string) {
			stashConflict = stashConflict || isAutostashConflict(line)
		},
	}
	_, err = r.runWith(ctx, options, args...)
	if stashConflict {
		return errors.Join(ErrConflicts, ErrStashConflict, err)
	}
	if err != nil {
		return r.rebaseLocalChangesError(ctx, localChangesError(err))
	}
	op, err := r.Operation(ctx)
	if err == nil && op.Stopped {
		return ErrRebaseStopped
	}
	return err
}

type rebaseTodo struct {
	text        strings.Builder
	dir         string
	legacyFixup bool
}

func (w *rebaseTodo) build(steps []RebaseStep) (string, error) {
	if len(steps) == 0 {
		return "noop\n", nil
	}
	for start := 0; start < len(steps); {
		step := steps[start]
		if step.Action == RebaseDrop {
			if err := w.writeStep(step); err != nil {
				return "", err
			}
			start++
			continue
		}
		end := start + 1
		for end < len(steps) && inRebaseChain(steps[end].Action) {
			end++
		}
		if err := w.writeChain(start, steps[start:end]); err != nil {
			return "", err
		}
		start = end
	}
	return w.text.String(), nil
}

func inRebaseChain(action RebaseAction) bool {
	return action == RebaseFixup || action == RebaseSquash || action == RebaseDrop
}

func (w *rebaseTodo) writeChain(index int, steps []RebaseStep) error {
	first := steps[0]
	if first.Action == RebaseFixup || first.Action == RebaseSquash {
		return errors.New("gitx: squash or fixup needs a previous commit")
	}
	squashMessage, hasSquash, err := rebaseSquashMessage(steps[1:])
	if err != nil {
		return err
	}
	keepFixupMessage := w.legacyFixup && !hasSquash && slices.ContainsFunc(steps[1:], func(step RebaseStep) bool {
		return step.Action == RebaseFixup
	})
	n := fmt.Sprint(index)
	checkpoint := "before-" + n
	if first.Action == RebaseReword || squashMessage != "" {
		fmt.Fprintf(&w.text, "exec f=$(git rev-parse --git-path %s%s) && git rev-parse HEAD > \"$f\"\n", rebaseMessagesPath, checkpoint)
	}
	if err := w.writeStep(first); err != nil {
		return err
	}
	if first.Action == RebaseReword {
		if err := w.writeAmend(checkpoint, "reword-"+n, first.Message); err != nil {
			return err
		}
	}
	if keepFixupMessage {
		w.saveFixupMessage("fixup-" + n)
	}
	for _, step := range steps[1:] {
		if err := w.writeStep(step); err != nil {
			return err
		}
	}
	if squashMessage != "" {
		return w.writeAmend(checkpoint, "squash-"+n, squashMessage)
	}
	if keepFixupMessage {
		w.restoreFixupMessage("fixup-" + n)
	}
	return nil
}

func rebaseSquashMessage(steps []RebaseStep) (message string, hasSquash bool, err error) {
	for _, step := range steps {
		if step.Action == RebaseSquash {
			if message != "" {
				return "", false, errors.New("gitx: put the squash message on the last squash in the chain")
			}
			message, hasSquash = step.Message, true
		}
	}
	return message, hasSquash, nil
}

func (w *rebaseTodo) writeStep(step RebaseStep) error {
	actions := [...]string{"pick", "pick", "edit", "squash", "fixup", "drop"}
	if step.Action < 0 || int(step.Action) >= len(actions) || !validObjectID(step.Hash) {
		return fmt.Errorf("gitx: invalid rebase step %d for %q", step.Action, step.Hash)
	}
	if step.Message != "" && step.Action != RebaseReword && step.Action != RebaseSquash {
		return fmt.Errorf("gitx: rebase step %s does not take a message", actions[step.Action])
	}
	fmt.Fprintf(&w.text, "%s %s\n", actions[step.Action], step.Hash)
	return nil
}

func (w *rebaseTodo) writeAmend(checkpoint, name, message string) error {
	if err := validateRebaseMessage(message); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(message), 0o600); err != nil {
		return err
	}
	// Skip can bypass a conflicted pick. Compare with the pre-pick HEAD
	// before amending, so we do not reword the previous commit in that case.
	fmt.Fprintf(&w.text, "exec p=$(git rev-parse --git-path %s) && old=$(cat \"$p/%s\") && new=$(git rev-parse HEAD) && { test \"$old\" = \"$new\" || git commit %s -F \"$p/%s\"; }\n",
		rebaseMessagesPath, checkpoint, amendMessageArgs, name)
	return nil
}

// Git before 2.31 stripped comments and whitespace from the final fixup's
// message. Keep the message from the preceding pick, reword, or edit.
const logCurrentMessage = "git log -1 --no-show-signature --encoding=none --format=format:%B HEAD --"

func (w *rebaseTodo) saveFixupMessage(name string) {
	fmt.Fprintf(&w.text, "exec f=$(git rev-parse --git-path %s%s) && %s > \"$f\"\n", rebaseMessagesPath, name, logCurrentMessage)
}

func (w *rebaseTodo) restoreFixupMessage(name string) {
	fmt.Fprintf(&w.text, "exec f=$(git rev-parse --git-path %s%s) && %s > \"$f.actual\" && { cmp -s \"$f\" \"$f.actual\" || { test \"$?\" -eq 1 && git commit %s -F \"$f\"; }; }\n",
		rebaseMessagesPath, name, logCurrentMessage, amendMessageArgs)
}

func validateRebaseMessage(message string) error {
	if strings.ContainsRune(message, 0) {
		return errors.New("gitx: a commit message cannot contain a NUL byte")
	}
	return nil
}
