package app

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitRevisionFile struct {
	repo      *repoState
	hash, rel string
	repoGen   uint64
}

func (w *Workbench) openGitRevisionFile(hash, rel string, annotate bool, line int) {
	w.openGitRevisionFileFor(w.git.repoState, hash, rel, annotate, line)
}

func (w *Workbench) openGitRevisionFileFor(rs *repoState, hash, rel string, annotate bool, line int) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil || hash == "" || rel == "" {
		return
	}
	path := "\x00git-revision\x00" + hash + "\x00" + rel
	if t := w.tabForInGroup(path, w.activeGroup); t != nil && (t.revision == nil || t.revision.repo == rs) {
		t.blame.open = t.blame.open || annotate
		if line >= 0 && t.st != nil {
			t.st.GoTo(editor.Pos{Line: line})
		}
		w.activate(t.id, true)
		return
	}
	r := &gitRevisionFile{repo: rs, hash: hash, rel: rel, repoGen: rs.gen}
	t := &docTab{id: w.nextID, group: w.activeGroup, path: path, kind: kindRevision, revision: r}
	t.blame.open = annotate
	w.nextID++
	w.tabs = append(w.tabs, t)
	w.activate(t.id, true)
	repo, ctx, fallback := rs.repo, rs.ctx, w.fallbackEncoding()
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		blob, err := repo.Show(ctx, hash, rel)
		text, isText := blobText(rel, blob, fallback)
		w.updateRepo(rs, r.repoGen, func() {
			if !w.hasTab(t) || t.revision != r {
				return
			}
			t.err = err
			if err != nil || !isText {
				t.blame.open = false
				if err == nil {
					t.info = infoReadOnly
				}
				return
			}
			buffer := editor.NewBuffer(text)
			buffer.SetLanguage(languageFor(rel))
			t.st = &editor.State{Buffer: buffer, ReadOnly: true, Label: filepath.Base(rel),
				OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(t, ev) }}
			if line >= 0 {
				t.st.GoTo(editor.Pos{Line: line})
			}
			w.focusGroupPending = t.group + 1
		})
	}()
}

func (w *Workbench) gitRevisionView(c *ui.Context, p *theme.Palette, t *docTab) {
	repoInvalid := t.revision.repoGen != w.git.gen
	if t.revision.repo != nil {
		repoInvalid = !w.git.repoValid(t.revision.repo, t.revision.repoGen)
	}
	switch {
	case repoInvalid:
		notice(c, p, icons.Warning, locales.GitNotRepoTitle(), "", nil)
	case t.err != nil:
		notice(c, p, icons.Warning, locales.NoticeFailedTitle(), locales.DiffFailed(gitMessage(t.err)), nil)
	case t.st == nil && t.info == infoReadOnly:
		notice(c, p, icons.Binary, locales.DiffNotText(), "", nil)
	case t.st == nil:
		ui.Text(c, locales.GitLoading()).TextColor(p.Text2).Padding(theme.Space8)
	default:
		w.configure(t, p)
		w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id))
		if w.focusGroupPending == t.group+1 {
			w.focusGroupPending = 0
			w.focusControl(c, &t.editorHandle)
		}
	}
}

func (w *Workbench) showBlameCommitDiff(line gitx.BlameLine) {
	w.showBlameCommitDiffFor(w.git.repoState, line)
}

func (w *Workbench) showBlameCommitDiffFor(rs *repoState, line gitx.BlameLine) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil {
		return
	}
	repo, ctx, gen := rs.repo, rs.ctx, rs.gen
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		detail, err := repo.CommitDetails(ctx, line.Commit)
		file, found := historyCommitFile(detail.Files, line.OrigPath)
		w.updateRepo(rs, gen, func() {
			if err != nil {
				w.gitFailed(err, "show")
			} else if found {
				w.openCommitDiffFor(rs, detail, file)
			} else {
				w.toast(locales.GitComparisonCommitMissing())
			}
		})
	}()
}
