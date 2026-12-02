package app

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

type gitMergeTab struct {
	model      *mergeModel
	views      [3]*editor.DiffState
	versions   gitx.ConflictVersions
	rel        string
	file       string
	gen        uint64
	encoding   document.Encoding
	ending     string
	active     int
	scroll     float64
	scrollSeen [3]float64
	linePx     float32
	scale      float32
	jump       bool
	saving     bool
	outdated   bool
	language   *editor.Language
	indent     editor.IndentStyle
}

func (m *gitMergeTab) buffer() *editor.Buffer { return m.model.result }

type mergeText struct {
	versions gitx.ConflictVersions
	chunks   [3]string
	encoding document.Encoding
	ending   string
	indent   document.Indent
}

func mergeTextAvailable(rel string, v gitx.ConflictVersions, fallback document.Encoding) bool {
	_, ok := readMergeText(rel, v, fallback)
	return ok
}

func readMergeText(rel string, v gitx.ConflictVersions, fallback document.Encoding) (mergeText, bool) {
	out := mergeText{versions: v, encoding: document.UTF8, ending: "\n"}
	if !v.InOurs || !v.InTheirs {
		return out, false
	}
	inputs := [4][]byte{v.Ours, v.Base, v.Theirs, v.Worktree}
	present := [4]bool{v.InOurs, v.InBase, v.InTheirs, v.InWorktree}
	for i, raw := range inputs {
		if !present[i] {
			continue
		}
		d, err := document.Decode(rel, raw, document.LoadOptions{Fallback: fallback})
		if err != nil || d.Kind != document.Text || d.ReadOnly || d.Lossy || strings.ContainsRune(d.Text, '\r') {
			return out, false
		}
		if i < len(out.chunks) {
			out.chunks[i] = d.Text
		}
		if i != mergeTheirs {
			out.encoding, out.indent = d.Encoding, d.Indent
			out.ending = "\n"
			if d.EOL == document.CRLF {
				out.ending = "\r\n"
			}
		}
	}
	return out, true
}

func (w *Workbench) openMergeConflict(rel string) {
	g := &w.git
	f, repo := g.byRel[rel], g.repo
	if repo == nil || !f.Conflict || g.mergeLoading == rel {
		return
	}
	if reason := w.conflictMergeReason([]string{rel}); reason != "" {
		w.openGitConflicts([]string{rel})
		w.toast(reason)
		return
	}
	for _, t := range w.tabs {
		if t.merge != nil && t.merge.rel == rel && t.merge.gen == g.gen {
			w.activate(t.id, true)
			g.conflictDialog = nil
			return
		}
	}
	g.mergeRead++
	g.mergeLoading = rel
	ctx, gen, seq, file, fallback := g.ctx, g.gen, g.mergeRead, g.absPath(rel), w.fallbackEncoding()
	dialog := g.conflictDialog
	go func() {
		v, err := repo.ConflictVersions(ctx, rel)
		var input mergeText
		var model *mergeModel
		if err == nil {
			if decoded, ok := readMergeText(rel, v, fallback); ok {
				input = decoded
				model = newMergeModel(input.chunks[mergeResult], input.chunks[mergeOurs], input.chunks[mergeTheirs], input.ending)
			}
		}
		w.update(func() {
			if g.gen != gen || g.mergeRead != seq {
				return
			}
			g.mergeLoading = ""
			if !g.byRel[rel].Conflict || dialog != nil && g.conflictDialog != dialog {
				return
			}
			if err != nil {
				w.gitFailed(err, "ls-files")
				return
			}
			if model == nil {
				if g.conflictUnavailable == nil {
					g.conflictUnavailable = make(map[string]string)
				}
				g.conflictUnavailable[rel] = locales.GitConflictNotText()
				w.openGitConflicts([]string{rel})
				w.toast(locales.GitConflictNotText())
				return
			}
			w.openMergeTab(rel, file, input, model)
		})
	}()
}

func (w *Workbench) openMergeTab(rel, file string, input mergeText, model *mergeModel) {
	m := &gitMergeTab{
		model: model, rel: rel, file: file, gen: w.git.gen, versions: input.versions, encoding: input.encoding,
		ending: input.ending, active: -1,
	}
	fileLang := languageForText(file, model.result.String())
	for side := range m.views {
		buf := model.result
		if side != mergeResult {
			buf = editor.NewBuffer(input.chunks[side])
			buf.SetLanguage(fileLang)
		}
		m.views[side] = &editor.DiffState{Old: buf, New: buf, Layout: editor.DiffUnified, ExpandUnchanged: true}
	}
	m.language = fileLang
	t := &docTab{id: w.nextID, group: w.activeGroup, path: "merge://" + file, kind: kindMerge, merge: m, indent: input.indent}
	w.nextID++
	w.nav.Visit(w.place())
	w.tabs = slices.Insert(w.tabs, w.insertIndexForGroup(t.group), t)
	w.activate(t.id, false)
	w.tabGroup[t.group].tabRevealID = t.id
	m.views[mergeResult].Focus()
	w.git.conflictDialog = nil
}

func (w *Workbench) canResolveMerge(t *docTab) bool {
	m, g := t.merge, &w.git
	return m != nil && !m.outdated && m.gen == g.gen && g.byRel[m.rel].Conflict && !g.writeBlocked()
}

var errMergeOutdated = errors.New("conflict versions changed")

func sameConflictVersions(a, b gitx.ConflictVersions) bool {
	return a.InBase == b.InBase && a.InOurs == b.InOurs && a.InTheirs == b.InTheirs && a.InWorktree == b.InWorktree &&
		bytes.Equal(a.Base, b.Base) && bytes.Equal(a.Ours, b.Ours) && bytes.Equal(a.Theirs, b.Theirs) &&
		bytes.Equal(a.Worktree, b.Worktree) && a.OursLabel == b.OursLabel && a.TheirsLabel == b.TheirsLabel
}

func (w *Workbench) acceptWholeMerge(t *docTab, choice conflictResolution) {
	if !w.canResolveMerge(t) {
		return
	}
	run := func() { w.writeMergeResult(t, choice, false) }
	if t.dirty() {
		w.ask = &askRequest{open: true, title: locales.GitMergeDiscardTitle(), body: locales.GitMergeDiscardHint(),
			confirm: locales.ActionDontSave(), danger: true, do: run}
		return
	}
	run()
}

func (w *Workbench) writeMergeResult(t *docTab, choice conflictResolution, force bool) {
	if !w.hasTab(t) || !w.canResolveMerge(t) {
		return
	}
	m, before := t.merge, w.git.conflicts
	rel, versions := m.rel, m.versions
	snapshot := m.buffer().Snapshot()
	encoding, ending := m.encoding, m.ending
	m.saving = true
	w.startGitMutation("resolve", false, func(ctx context.Context, r *gitx.Repo) error {
		current, err := r.ConflictVersions(ctx, rel)
		if err != nil {
			return err
		}
		if !sameConflictVersions(current, versions) {
			return errMergeOutdated
		}
		switch choice {
		case resolveConflictOurs:
			return r.ResolveOurs(ctx, rel)
		case resolveConflictTheirs:
			return r.ResolveTheirs(ctx, rel)
		default:
			return writeMergedContent(ctx, r, rel, snapshot.String(), ending, encoding, force)
		}
	}, func(err error) {
		m.saving = false
		switch {
		case errors.Is(err, gitx.ErrMarkers):
			w.askForceConflict(func() { w.writeMergeResult(t, choice, true) })
		case errors.Is(err, errMergeOutdated):
			m.outdated = true
			w.toast(locales.GitMergeOutdated())
		case err != nil:
			w.gitFailed(err, "resolve")
		default:
			if m.buffer().Version() == snapshot.Version() {
				w.dropTabs([]int{t.id})
			}
			w.gitResolutionDone(before)
		}
		w.continueClose()
	})
}

func writeMergedContent(ctx context.Context, r *gitx.Repo, rel, text, ending string, encoding document.Encoding, force bool) error {
	// Git's raw marker scan cannot identify a first-line marker after a BOM.
	if !force && gitConflictMarkers([]byte(text)) {
		return gitx.ErrMarkers
	}
	result, err := encodeMergeText(strings.ReplaceAll(text, "\n", ending), encoding)
	if err != nil {
		return err
	}
	return r.Resolve(ctx, rel, result, force)
}

func mergeTabName(t *docTab) string { return locales.GitMergeTab(filepath.Base(t.merge.file)) }
