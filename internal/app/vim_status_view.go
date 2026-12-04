package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) statusVimMode(c *ui.Context, p *theme.Palette) {
	status := w.vimStatus(w.vimViewID(w.activeTab()))
	if !status.Enabled {
		return
	}
	label := vimStatusLabel(status)
	tip := w.vimStatusTooltip(status)
	btn := statusButton(c.Key("status-vim-mode"), p, label, tip, func() {
		ui.Text(c, label).SingleLine()
	})
	if !btn.Hovered() && !btn.Pressed() {
		if status.Active {
			btn.Background(p.Select).TextColor(p.AccentText)
		} else {
			btn.TextColor(p.Text3)
		}
	}
	btn.OnClick(func() { w.run(actionToggleVimMode) })
	if status.Active && status.PendingKeys != "" && (len(w.pending) == 0 || w.chordExpired()) {
		pending := status.PendingKeys
		statusItem(c.Key("status-vim-pending"), p, locales.StatusVimPending(pending), func() {
			ui.Text(c, pending).TextColor(p.Text2).SingleLine()
		})
	}
}

func vimStatusLabel(status VimStatus) string {
	if !status.Active {
		return locales.StatusVimPaused()
	}
	switch status.Mode {
	case vim.Insert:
		return locales.StatusVimInsert()
	case vim.Visual:
		return locales.StatusVimVisual()
	case vim.VisualLine:
		return locales.StatusVimVisualLine()
	default:
		return locales.StatusVimNormal()
	}
}

func (w *Workbench) vimStatusTooltip(status VimStatus) string {
	tip := locales.StatusTooltipVimMode()
	if shortcut := w.shortcut(actionToggleVimMode); !shortcut.IsZero() {
		tip = locales.TooltipWithShortcut(tip, shortcut.Text)
	}
	if !status.Active {
		if reason := vimPausedReasonText(status.SuspendedReason); reason != "" {
			return tip + "\n" + reason
		}
		return tip
	}
	if status.MultiSelection && status.Mode == vim.Normal {
		return tip + "\n" + locales.StatusVimMultiSelectionHint()
	}
	return tip
}

func vimPausedReasonText(reason VimSuspendedReason) string {
	switch reason {
	case VimSuspendedDiff:
		return locales.StatusVimPausedDiff()
	case VimSuspendedMerge:
		return locales.StatusVimPausedMerge()
	case VimSuspendedSelectionHistory:
		return locales.StatusVimPausedSelectionHistory()
	case VimSuspendedNonEditor:
		return locales.StatusVimPausedNonEditor()
	case VimSuspendedColumnMode:
		return locales.StatusVimPausedColumnMode()
	default:
		return ""
	}
}
