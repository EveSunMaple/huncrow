package app

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type historyDiff struct {
	hash, path string
	st         *editor.DiffState
	err        error
	binary     bool
	line       int
	overview   minimapTrack
}

func fileHistoryFilters(previous session.GitLog, rel string, dir bool) session.GitLog {
	if dir && rel != "." {
		rel += "/"
	}
	return session.GitLog{Paths: []string{rel}, Follow: !dir, BranchRatio: previous.BranchRatio,
		DetailRatio: previous.DetailRatio, FileTree: previous.FileTree}
}

func (w *Workbench) openFileHistory(target gitFileTarget) {
	if reason := target.reason; reason != "" {
		w.toast(reason)
		return
	}
	s := &w.git.log
	rel := target.rel
	if !target.directory {
		rel = (blameIdentity{rel: rel, status: w.git.byRel[rel]}).headPath()
	}
	s.historyDiff, s.historyLocal, s.historyPath = nil, target.file, rel
	s.state = fileHistoryFilters(s.state, rel, target.directory)
	s.commits, s.graph, s.pinned, s.exact = nil, nil, nil, nil
	s.selected.Clear()
	s.detailGeneration++
	s.detailHash, s.detailError, s.detail = "", "", gitx.CommitDetail{}
	w.showGitLog()
	w.loadGitLog(true, true)
	w.loadGitLogMetadata()
}

func historyFolder(state session.GitLog) string {
	if len(state.Paths) != 1 || gitLogCanFollow(state.Paths) {
		return ""
	}
	return state.Paths[0]
}

func historyCommitFile(files []gitx.CommitFile, path string) (gitx.CommitFile, bool) {
	i := slices.IndexFunc(files, func(f gitx.CommitFile) bool { return f.Path == path })
	if i == -1 {
		i = slices.IndexFunc(files, func(f gitx.CommitFile) bool { return f.OrigPath == path })
	}
	if i < 0 {
		return gitx.CommitFile{}, false
	}
	return files[i], true
}

func historyPathWithin(path, folder string) bool {
	return folder == "" || folder == "." || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

func (s *gitLogState) fileHistoryCommit(cm gitx.LogCommit) bool {
	return s.state.Follow && gitLogCanFollow(s.state.Paths) && s.state.Paths[0] == s.appliedFollowPath &&
		cm.Path != "" && slices.ContainsFunc(s.commits, func(row gitx.LogCommit) bool {
		return row.Hash == cm.Hash && row.Path == cm.Path
	})
}

func (s *gitLogState) fileHistoryDetailCommit(hash string) (gitx.LogCommit, bool) {
	for _, cm := range s.commits {
		if cm.Hash == hash && s.fileHistoryCommit(cm) {
			return cm, true
		}
	}
	return gitx.LogCommit{}, false
}

func (w *Workbench) gitFileHistoryDetail(c *ui.Context, p *theme.Palette, detail gitx.CommitDetail) bool {
	s := &w.git.log
	cm, ok := s.fileHistoryDetailCommit(detail.Hash)
	if !ok {
		return false
	}
	if d := s.historyDiff; d == nil || d.hash != detail.Hash || d.path != cm.Path {
		s.historyDiff = w.loadHistoryDiff(detail.Hash, cm.Path, "", -1, -1, func(d *historyDiff) bool {
			return s.historyDiff == d && s.detailHash == d.hash && s.fileHistoryCommit(cm)
		})
	}
	if file, found := historyCommitFile(detail.Files, cm.Path); found {
		gitChangedFileButton(c.Key("file-history-diff-file"), p, file).
			OnClick(func() { w.openCommitDiff(detail, file) })
	}
	if st := s.historyDiff.st; st != nil {
		st.Layout = editor.DiffUnified
	}
	w.historyDiffView(c.Key("file-history-diff"), p, s.historyDiff)
	return true
}

// loadHistoryDiff retrieves the text diff for a historical path. The optional
// HEAD source range locates the affected hunk in the selection history view.
func (w *Workbench) loadHistoryDiff(hash, path, headText string, start, end int, valid func(*historyDiff) bool) *historyDiff {
	g := &w.git
	repo, ctx, gen := g.repo, g.ctx, g.gen
	fallback := w.fallbackEncoding()
	d := &historyDiff{hash: hash, path: path, line: -1}
	go func() {
		old, next, binary, err := readHistoryDiff(ctx, repo, hash, path, fallback)
		line := -1
		if err == nil && !binary && start >= 0 {
			at, last, ok := mapSelectionToBase(next, headText, start, end)
			if ok {
				line = historyHunkLine(old, next, at, last)
			}
		}
		w.update(func() {
			if g.gen != gen || !valid(d) {
				return
			}
			d.err, d.binary, d.line = err, binary, line
			if err == nil && !binary {
				d.st = &editor.DiffState{Old: editor.NewBuffer(old), New: editor.NewBuffer(next)}
				lang := languageForPath(path)
				d.st.Old.SetLanguage(lang)
				d.st.New.SetLanguage(lang)
			}
		})
	}()
	return d
}

func historyHunkLine(old, next string, start, end int) int {
	for _, change := range gitx.LineChanges(old, next) {
		if change.Start < end && change.Start+max(change.Count, 1) > start {
			return change.Start
		}
	}
	return start
}

func readHistoryDiff(ctx context.Context, repo *gitx.Repo, hash, path string, fallback document.Encoding) (old, next string, binary bool, err error) {
	detail, err := repo.CommitDetails(ctx, hash)
	if err != nil {
		return "", "", false, err
	}
	file, parent, err := historyFileParent(ctx, repo, detail, path)
	if err != nil {
		return "", "", false, err
	}
	left, right := revisionDiffPaths(file.Path, file.OrigPath, file.Status)
	old, leftText, err := showHistoryText(ctx, repo, parent, left, fallback)
	if err != nil {
		return "", "", false, err
	}
	next, rightText, err := showHistoryText(ctx, repo, hash, right, fallback)
	return old, next, !leftText || !rightText, err
}

func historyFileParent(ctx context.Context, repo *gitx.Repo, d gitx.CommitDetail, path string) (gitx.CommitFile, string, error) {
	parent := ""
	if len(d.Parents) > 0 {
		parent = d.Parents[0]
	}
	if file, ok := historyCommitFile(d.Files, path); ok {
		return file, parent, nil
	}
	for i := 1; i < len(d.Parents); i++ {
		parent = d.Parents[i]
		files, err := repo.DiffFiles(ctx, parent, d.Hash)
		if err != nil {
			return gitx.CommitFile{}, "", err
		}
		if file, ok := historyCommitFile(files, path); ok {
			return file, parent, nil
		}
	}
	return gitx.CommitFile{}, "", fs.ErrNotExist
}

func showHistoryText(ctx context.Context, repo *gitx.Repo, hash, rel string, fallback document.Encoding) (string, bool, error) {
	if rel == "" || hash == "" {
		return "", true, nil
	}
	blob, err := repo.Show(ctx, hash, rel)
	if err != nil {
		return "", false, err
	}
	text, ok := blobText(rel, blob, fallback)
	return text, ok, nil
}

func (w *Workbench) historyDiffView(c *ui.Context, p *theme.Palette, d *historyDiff) {
	switch {
	case d.err != nil:
		ui.Text(c, locales.DiffFailed(gitMessage(d.err))).TextColor(p.Deleted).Padding(theme.Space8)
	case d.binary:
		ui.Text(c, locales.DiffNotText()).TextColor(p.Text2).Padding(theme.Space8)
	case d.st == nil:
		ui.Text(c, locales.GitLoading()).TextColor(p.Text2).Padding(theme.Space8)
	default:
		d.st.Font, d.st.Wrap, d.st.Theme = w.codeFont(), w.wrap, w.editorTheme(p)
		ui.Row(c.Key("history-diff-row")).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			editor.DiffView(c.Key("history-diff-view"), d.st).Grow(1).MinHeight(0).MinWidth(0)
			w.diffOverviewStrip(c, p, d.st, &d.overview, "history-diff-overview")
		})
		if d.line >= 0 && !d.st.Comparing() {
			if i := hunkAt(d.st.Hunks(), d.line); i >= 0 {
				d.st.GoToHunk(i)
			}
			d.line = -1
		}
	}
}

func (w *Workbench) gitFileHistoryMenu(cm gitx.LogCommit) []menuEntry {
	s := &w.git.log
	if !s.fileHistoryCommit(cm) {
		return nil
	}
	local := w.git.absPath(s.appliedFollowPath)
	if s.appliedFollowPath == s.historyPath && s.historyLocal != "" {
		local = s.historyLocal
	}
	deleted := s.detail.Hash == cm.Hash && slices.ContainsFunc(s.detail.Files, func(f gitx.CommitFile) bool {
		return f.Path == cm.Path && f.Status == 'D'
	})
	return []menuEntry{
		{Sep: true},
		{Icon: icons.OpenFile, Label: locales.GitHistoryShowFile(), Disabled: deleted,
			Do: func() { w.openGitRevisionFile(cm.Hash, cm.Path, false, -1) }},
		{Icon: icons.Diff, Label: locales.GitHistoryCompareLocal(), Disabled: deleted,
			Do: func() {
				w.openWorktreeComparison(local, gitCompareSource{revision: cm.Hash, path: cm.Path, label: cm.Short})
			}},
		{Icon: icons.Pull, Label: locales.GitHistoryGetRevision(), Disabled: deleted,
			Do: func() { w.getGitRevision(local, cm.Hash, cm.Path) }},
	}
}

func (w *Workbench) getGitRevision(local, hash, path string) {
	gen := w.git.gen
	w.withGitTextTab(local, func(t *docTab) {
		if gen != w.git.gen || w.git.repo == nil {
			return
		}
		if !t.canSaveOriginal() || w.savingTab(t) != nil || t.conflict {
			w.toast(locales.GitHistoryCannotReplace())
			return
		}
		buffer, version := t.st.Buffer, t.st.Buffer.Version()
		repo, ctx, fallback := w.git.repo, w.git.ctx, w.fallbackEncoding()
		go func() {
			text, ok, err := showHistoryText(ctx, repo, hash, path, fallback)
			w.update(func() {
				switch {
				case gen != w.git.gen || !w.hasTab(t) || t.path != local:
					return
				case t.st == nil || t.st.Buffer != buffer || buffer.Version() != version || !t.canSaveOriginal() || w.savingTab(t) != nil || t.conflict:
					w.toast(locales.GitHistoryCannotReplace())
				case err != nil:
					w.gitFailed(err, "show")
				case !ok:
					w.toast(locales.DiffNotText())
				default:
					t.preview = false
					buffer.Edit(textEdit(buffer.String(), text))
					w.toast(locales.GitHistorySaveToApply())
				}
			})
		}()
	})
}

func historyDisplayDate(t time.Time) string {
	return t.Local().Format(locales.GitBlameLongDateLayout())
}

func historyIsMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist)
}
