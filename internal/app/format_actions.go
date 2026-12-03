package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionFormatDocument  = "editor.format"
	actionFormatSelection = "editor.formatSelection"
	actionFormatWith      = "editor.formatWith"
)

func (w *Workbench) formatMenuEntries(t *docTab) []menuEntry {
	var resolution format.Resolution
	var support lsp.FormatSupport
	eligible := formatEligible(t)
	if eligible {
		resolution, support = w.formatResolution(t)
	}
	blocked := !eligible || resolution.Off || resolution.Err != nil
	entry := func(action string, icon *ui.SVG, disabled bool) menuEntry {
		return menuEntry{Action: action, Icon: icon, Label: actionName(action),
			Shortcut: w.shortcut(action).Text, Disabled: disabled,
			Do: func() { w.runFormatAction(t, action) }}
	}
	entries := []menuEntry{entry(actionFormatDocument, icons.List, blocked || resolution.Chosen == nil)}
	if support.Range {
		sel := t.st.Selection()
		entries = append(entries, entry(actionFormatSelection, icons.KindText, blocked || sel.Anchor == sel.Head))
	}
	if len(resolution.Candidates) > 1 {
		entries = append(entries, entry(actionFormatWith, icons.Wrench, blocked))
	}
	return entries
}

func (w *Workbench) runFormatAction(t *docTab, action string) {
	if !w.hasTab(t) {
		w.toast(locales.FormatErrorNoFile())
		return
	}
	resolution, support, ok := w.manualFormatResolution(t)
	if !ok {
		return
	}
	switch action {
	case actionFormatDocument:
		if resolution.Chosen == nil {
			w.toast(formatNoFormatter(t))
			return
		}
		w.startFormat(t, *resolution.Chosen, nil, nil)
	case actionFormatSelection:
		w.formatSelection(t, support)
	case actionFormatWith:
		switch len(resolution.Candidates) {
		case 0:
			w.toast(formatNoFormatter(t))
		case 1:
			w.toast(locales.FormatErrorNoAlternative())
		default:
			w.openFormatPicker(t, resolution)
		}
	}
}

func (w *Workbench) manualFormatResolution(t *docTab) (format.Resolution, lsp.FormatSupport, bool) {
	if !formatEligible(t) {
		w.toast(formatTargetError(t))
		return format.Resolution{}, lsp.FormatSupport{}, false
	}
	resolution, support := w.formatResolution(t)
	switch {
	case resolution.Off:
		w.toast(locales.FormatErrorOff())
	case resolution.Err != nil:
		w.reportFormatResolutionError(t, resolution, false)
	default:
		return resolution, support, true
	}
	return resolution, support, false
}

func formatTargetError(t *docTab) string {
	switch {
	case t == nil || t.path == "":
		return locales.FormatErrorNoFile()
	case t.preview || t.mdMode == mdModePreview || (t.st != nil && t.st.ReadOnly):
		return locales.FormatErrorReadOnly()
	case t.lossy:
		return locales.FormatErrorLossy()
	default:
		return locales.FormatErrorUnavailable()
	}
}

func formatNoFormatter(t *docTab) string {
	// Keys puts the basename first, including for WSL paths.
	return locales.FormatErrorNoFormatter(format.Keys(t.path, "")[0])
}

func (w *Workbench) formatSelection(t *docTab, support lsp.FormatSupport) {
	if !support.Range {
		w.toast(locales.FormatErrorNoRange())
		return
	}
	sel := t.st.Selection()
	if sel.Anchor == sel.Head {
		w.toast(locales.FormatErrorNoSelection())
		return
	}
	selection := lsp.Range{Start: min(sel.Anchor, sel.Head), End: max(sel.Anchor, sel.Head)}
	w.startFormat(t, format.Candidate{Kind: format.KindLSP}, &selection, nil)
}

func (w *Workbench) formatterName(t *docTab, candidate format.Candidate) string {
	if candidate.Kind == format.KindExternal {
		return candidate.Name
	}
	if st, ok := selectLSPStatusForLang(w.lsp.statuses, w.lspLanguageForPath(t.path)); ok {
		return locales.FormatLanguageServerNamed(st.Name)
	}
	return locales.FormatLanguageServer()
}

func sameFormatter(a, b format.Candidate) bool {
	return a.Kind == b.Kind && a.Name == b.Name
}

func (w *Workbench) openFormatPicker(t *docTab, resolution format.Resolution) {
	path, pathGen := t.path, t.pathGen
	items := make([]omniItem, 0, len(resolution.Candidates))
	for _, candidate := range resolution.Candidates {
		title := w.formatterName(t, candidate)
		icon := icons.Wrench
		if candidate.Kind == format.KindLSP {
			icon = icons.Code
		}
		items = append(items, omniItem{
			title: title, icon: icon,
			on: resolution.Chosen != nil && sameFormatter(*resolution.Chosen, candidate),
			run: func(bool) {
				if !w.hasTab(t) || t.path != path || t.pathGen != pathGen {
					w.toast(locales.FormatErrorTargetChanged())
					return
				}
				w.chooseFormatter(t, candidate, title)
			},
		})
	}
	w.openPicker(pickFormatter)
	w.omni.formatChoices = items
}

func (w *Workbench) chooseFormatter(t *docTab, candidate format.Candidate, title string) {
	resolution, _, ok := w.manualFormatResolution(t)
	if !ok {
		return
	}
	for _, current := range resolution.Candidates {
		if sameFormatter(current, candidate) && w.formatterName(t, current) == title {
			w.startFormat(t, current, nil, nil)
			return
		}
	}
	w.toast(locales.FormatErrorChoiceUnavailable(title))
}

func (w *Workbench) formatPickerItems(query string) []omniItem {
	var items []omniItem
	for _, item := range w.omni.formatChoices {
		if hl, _, ok := fuzzy(query, item.title); ok {
			item.hl = hl
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		items = append(items, omniItem{title: locales.FormatPickerNoMatches(), icon: icons.Info, disabled: true})
	}
	return items
}
