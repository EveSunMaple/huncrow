package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimRealDiffSides(t *testing.T) {
	source := makeEditorTab(1, "source", "same\nnew\nend\n")
	d := &editor.DiffState{
		Old: editor.NewBuffer("same\nold\nend\n"), New: source.st.Buffer,
		Editable: true, ExpandUnchanged: true,
	}
	tab := &docTab{id: 2, kind: kindDiff, diff: &diffDoc{st: d, linked: d.New}}
	w, _ := vimTestWorkbench(source, tab)
	w.activate(tab.id, false)
	tt := ui.NewTester(func(c *ui.Context) { editor.DiffView(c, d).Fill() }, 720, 240)
	tt.ClickAt(100, 32)
	assertVimSuspended(t, w, tab, VimSuspendedDiff)
	if d.ActiveSide() != editor.DiffOld || w.vimViewFor(tab) != nil {
		t.Fatal("split Old side did not retain native focus with Vim suspended")
	}
	if d.Run(editor.NewlineBelow) || d.Old.Modified() {
		t.Fatal("native split Old side became editable")
	}
	tt.ClickAt(525, 32)
	if d.ActiveSide() != editor.DiffNew || w.vimViewFor(tab) != nil {
		t.Fatal("split New side did not retain native focus with Vim suspended")
	}
	d.GoToHunk(0)
	tt.Frame()
	before := d.New.String()
	if err := vimEx(w, tab, "wq"); err == nil || !d.Editable || d.New.String() != before {
		t.Fatal("Vim interacted with the linked New buffer")
	}
	if !d.Run(editor.NewlineBelow) || d.New.String() == before || !source.dirty() {
		t.Fatal("native diff edit did not reach the linked source document")
	}
	tt.TypeKey(0, ui.KeyI, "i")
	if !strings.Contains(d.New.String(), "i") {
		t.Fatal("split diff New did not receive the native i key")
	}
	d.Layout = editor.DiffUnified
	d.Focus()
	tt.Frame()
	assertVimSuspended(t, w, tab, VimSuspendedDiff)
	if d.ActiveSide() != editor.DiffNew || w.vimViewFor(tab) != nil {
		t.Fatal("unified viewer acquired a Vim binding")
	}
	tt.TypeKey(0, ui.KeyY, "y")
	if !strings.Contains(d.New.String(), "y") || w.vim.register.Kind != vim.RegisterEmpty {
		t.Fatal("unified diff did not receive the native y key")
	}
	tab.kind = kindSelectionHistory
	assertVimSuspended(t, w, tab, VimSuspendedSelectionHistory)
	w.set.EditorVimMode = false
	if status := w.vimStatus(w.vimViewID(tab)); status.Enabled || status.SuspendedReason != VimNotSuspended {
		t.Fatalf("disabled Vim was reported as suspended: %+v", status)
	}
}

func TestVimMergeViewIsolation(t *testing.T) {
	m := &gitMergeTab{model: newMergeModel("base\n", "ours\n", "theirs\n", "\n")}
	for side, text := range m.model.text {
		buf := editor.NewBuffer(text)
		if side == mergeResult {
			buf = m.buffer()
		}
		m.views[side] = &editor.DiffState{
			Old: buf, New: buf, Layout: editor.DiffUnified,
			Editable: side == mergeResult, ExpandUnchanged: true,
		}
	}
	tab := &docTab{id: 1, kind: kindMerge, merge: m}
	w, _ := vimTestWorkbench(tab)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Children(func() {
			for side, d := range m.views {
				editor.DiffView(c.Key(side), d).Grow(1).MinWidth(0)
			}
		})
	}, 720, 240)
	tt.Frame()
	m.views[mergeResult].Focus()
	tt.Frame()
	assertVimSuspended(t, w, tab, VimSuspendedMerge)
	before := m.buffer().String()
	if w.vimViewFor(tab) != nil || vimEx(w, tab, "wq") == nil || !w.hasTab(tab) {
		t.Fatal("merge acquired a Vim write/close path")
	}
	if !m.views[mergeResult].Run(editor.NewlineBelow) || m.buffer().String() == before ||
		m.views[mergeOurs].New.String() != "ours\n" || m.views[mergeTheirs].New.String() != "theirs\n" {
		t.Fatal("native Result edit did not stay isolated to Result")
	}
	tt.TypeKey(0, ui.KeyI, "i")
	if !strings.Contains(m.buffer().String(), "i") || w.vim.register.Kind != vim.RegisterEmpty {
		t.Fatal("merge Result did not receive the native i key")
	}
}

func assertVimSuspended(t *testing.T, w *Workbench, tab *docTab, want VimSuspendedReason) {
	t.Helper()
	status := w.vimStatus(w.vimViewID(tab))
	if !status.Enabled || status.Active || status.SuspendedReason != want || tab.vim != nil {
		t.Fatalf("suspended Vim status = %+v, want reason %v", status, want)
	}
	var rejected *vim.CommandError
	err := w.executeVim(tab, vim.Request{Kind: vim.RequestMove, Motion: vim.MotionFirstLine})
	if !errors.As(err, &rejected) || rejected.Code != vim.Suspended {
		t.Fatalf("suspended execution = %v", err)
	}
}
