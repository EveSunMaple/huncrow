package app

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/locales"
)

type vsCodeImportState struct {
	open, started, reading, running, closing, focus bool
	gen                                             uint64
	readCancel, runCancel                           context.CancelFunc
	installs                                        []vscodeimport.Install
	selected                                        string
	source                                          *vscodeimport.Source
	preview                                         vscodeimport.Preview
	parts                                           vscodeimport.Parts
	readErr                                         error
	result                                          *vsCodeImportResult
}

type vsCodeImportResult struct {
	parts vscodeimport.Parts
	data  vscodeimport.Result
}

func (w *Workbench) openVSCodeImport() {
	if w.shutDown || w.hasModalDialog() {
		return
	}
	w.closePopupMenu()
	w.vscode.open, w.vscode.focus = true, true
	w.detectVSCodeInstalls()
}

func (w *Workbench) closeVSCodeImport() { w.vscode.open = w.cancelVSCodeDialog() }

// cancelVSCodeDialog reports whether a partially completed import is still
// being applied. The modal stays up until that data has been loaded, so a
// new settings write cannot start with stale settings.
func (w *Workbench) cancelVSCodeDialog() bool {
	v := &w.vscode
	v.cancelJobs()
	if v.running {
		v.closing = true
		return true
	}
	w.clearVSCodeImport()
	return false
}

func (v *vsCodeImportState) cancelJobs() {
	if v.readCancel != nil {
		v.readCancel()
		v.readCancel = nil
	}
	if v.runCancel != nil {
		v.runCancel()
		v.runCancel = nil
	}
}

func (w *Workbench) clearVSCodeImport() {
	w.vscode = vsCodeImportState{gen: w.vscode.gen + 1}
}

func (v *vsCodeImportState) beginPreview() (context.Context, uint64) {
	if v.readCancel != nil {
		v.readCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.readCancel = cancel
	v.gen++
	v.started, v.reading = true, true
	v.source, v.readErr, v.result = nil, nil, nil
	v.preview, v.parts = vscodeimport.Preview{}, vscodeimport.Parts{}
	return ctx, v.gen
}

func (w *Workbench) detectVSCodeInstalls() {
	ctx, gen := w.vscode.beginPreview()
	home, goos := w.opts.HomeDir, w.goos
	go func() {
		env := w.processEnv()
		installs := vscodeimport.Detect(home, goos, func(key string) string {
			for _, entry := range env {
				name, value, found := strings.Cut(entry, "=")
				if found && (name == key || goos == "windows" && strings.EqualFold(name, key)) {
					return value
				}
			}
			return ""
		})
		var install vscodeimport.Install
		if len(installs) > 0 {
			install = installs[0]
		}
		src, err := vscodeimport.Read(ctx, install, goos)
		w.update(func() {
			if w.vscode.acceptPreview(ctx, gen, src, err) {
				w.vscode.installs, w.vscode.selected = installs, install.Name
			}
		})
	}()
}

func (w *Workbench) readVSCodeInstall() {
	v := &w.vscode
	for _, install := range v.installs {
		if install.Name == v.selected {
			ctx, gen := v.beginPreview()
			goos := w.goos
			go func() {
				src, err := vscodeimport.Read(ctx, install, goos)
				w.update(func() { v.acceptPreview(ctx, gen, src, err) })
			}()
			return
		}
	}
}

func (v *vsCodeImportState) acceptPreview(ctx context.Context, gen uint64, src *vscodeimport.Source, err error) bool {
	if ctx.Err() != nil || gen != v.gen {
		return false
	}
	v.readCancel()
	v.readCancel = nil
	v.reading, v.focus = false, true
	v.source, v.readErr = src, err
	if src != nil {
		v.preview = src.Preview()
		v.parts = availableImportParts(v.preview)
	}
	return true
}

func availableImportParts(preview vscodeimport.Preview) vscodeimport.Parts {
	return vscodeimport.Parts{
		Recent: preview.Recent > 0, Settings: preview.Settings > 0,
		Keybindings: preview.Keybindings > 0, Theme: preview.ThemeAvailable,
		Snippets: preview.Snippets > 0,
	}
}

func (v *vsCodeImportState) selectedParts() vscodeimport.Parts {
	available, selected := availableImportParts(v.preview), v.parts
	return vscodeimport.Parts{
		Recent: available.Recent && selected.Recent, Settings: available.Settings && selected.Settings,
		Keybindings: available.Keybindings && selected.Keybindings, Theme: available.Theme && selected.Theme,
		Snippets: available.Snippets && selected.Snippets,
	}
}

func (v *vsCodeImportState) canImport() bool {
	return !v.reading && !v.running && v.result == nil && v.source != nil && v.selectedParts() != (vscodeimport.Parts{})
}

func (w *Workbench) beginVSCodeImport() {
	v := &w.vscode
	if !v.canImport() || w.settingsSaving {
		return
	}
	dst := vscodeimport.Targets{
		KeybindingsPath: w.keybindingsPath(),
		StateDir:        w.stateDir(),
		ThemesDir:       w.themesDir(),
		SnippetsDir:     w.snippetsDir(),
	}
	if w.opts.UserData != "" {
		dst.SettingsPath = w.settingsPath()
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.runCancel = cancel
	v.running, v.focus = true, true
	v.gen++
	gen := v.gen
	w.settingsGen++ // A reload started before the import has an older snapshot.
	src, parts, goos := v.source, v.selectedParts(), w.goos
	go func() {
		result := vscodeimport.Import(ctx, src, parts, dst, goos)
		w.update(func() {
			if gen == w.vscode.gen {
				w.applyVSCodeImport(vsCodeImportResult{parts, result})
			}
		})
	}()
}

func (w *Workbench) applyVSCodeImport(result vsCodeImportResult) {
	if w.shutDown {
		return
	}
	finish := func() {
		w.loadUserThemes()
		w.rebuildKeymap()
		w.loadRecent(false)
		w.watchSettings()
		w.reloadSnippets()
		v := &w.vscode
		if v.closing {
			w.onboarding.open = false
			w.clearVSCodeImport()
			return
		}
		v.cancelJobs()
		v.running, v.focus, v.result = false, true, &result
		if w.onboarding.open {
			w.recordOnboardingDone()
		}
	}
	if w.opts.UserData != "" {
		w.reloadSettingsAfter(finish)
		return
	}
	finish()
}

func (w *Workbench) vsCodeImportDialog(c *ui.Context, p *theme.Palette) {
	v := &w.vscode
	if !v.open {
		return
	}
	open := true
	ui.DialogBase(c.Key("vscode-import"), &open, func(backdrop, panel ui.Element) {
		styleSetupDialog(backdrop, panel, p, locales.VsCodeImportTitle())
		panel.Children(func() {
			setupHeading(c, p, locales.VsCodeImportTitle(), locales.GuideImportHint())
			focusFooter := false
			setupDialogScroll(c.Key("preview")).MaxHeight(theme.SetupDialogBodyMax).
				Children(func() { focusFooter = !w.vsCodeImportPanel(c, p, false) })
			w.vsCodeImportFooter(c, p, focusFooter && v.focus)
		})
	})
	v.focus = false
	if !open {
		w.closeVSCodeImport()
	}
}

func (w *Workbench) vsCodeImportFooter(c *ui.Context, p *theme.Palette, focus bool) {
	v := &w.vscode
	ui.Row(c).Gap(theme.Space8).Justify(ui.End).Children(func() {
		closeButton := setButtonDisabled(textButton(c.Key("close"), p, locales.ActionClose(), buttonNormal), v.closing)
		closeButton.OnClick(w.closeVSCodeImport)
		if v.result != nil {
			b := textButton(c.Key("finish"), p, locales.OnboardingFinish(), buttonPrimary).OnClick(w.closeVSCodeImport)
			if focus {
				b.Focus()
			}
			return
		}
		if focus && !v.closing {
			closeButton.Focus()
		}
		setButtonDisabled(textButton(c.Key("import"), p, locales.VsCodeImportButton(), buttonPrimary),
			!v.canImport() || w.settingsSaving).OnClick(w.beginVSCodeImport)
	})
}

// vsCodeImportPanel returns whether the panel has an actionable control,
// so its host can move focus to the footer when there is none.
func (w *Workbench) vsCodeImportPanel(c *ui.Context, p *theme.Palette, focus bool) bool {
	v := &w.vscode
	if v.running {
		msg := locales.VsCodeImportRunning()
		if v.closing {
			msg = locales.VsCodeImportStopping()
		}
		ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Text2)
		return false
	}
	if v.result != nil {
		w.renderVSCodeImportResult(c, p)
		return false
	}
	if !v.reading && len(v.installs) == 0 {
		ui.Text(c, locales.VsCodeImportNoInstall()).FontSize(theme.FontUI).TextColor(p.Text2)
		return false
	}
	first := false
	ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space8).Children(func() {
		first = w.vsCodeInstallSelect(c, p, focus || v.focus)
		switch {
		case v.reading:
			ui.Text(c, locales.VsCodeImportReading()).FontSize(theme.FontUI).TextColor(p.Text2)
		case v.readErr != nil:
			ui.Text(c, locales.VsCodeImportReadFailed(v.readErr.Error())).FontSize(theme.FontUI).TextColor(p.Deleted)
		case v.source != nil:
			first = v.renderOptions(c, p, !first && (focus || v.focus)) || first
		}
	})
	return first
}

func (w *Workbench) vsCodeInstallSelect(c *ui.Context, p *theme.Palette, focus bool) bool {
	v := &w.vscode
	if len(v.installs) < 2 {
		return false
	}
	names := make([]string, len(v.installs))
	for i, install := range v.installs {
		names[i] = install.Name
	}
	trigger := selectControl(c.Key("install"), p, locales.VsCodeImportSource(), &v.selected, names, func(name string) string { return name }, false)
	trigger.OnChange(w.readVSCodeInstall)
	if focus {
		trigger.Focus()
	}
	return true
}

func (v *vsCodeImportState) renderOptions(c *ui.Context, p *theme.Palette, focus bool) bool {
	preview := v.preview
	themeLabel := locales.VsCodeImportNoTheme()
	if preview.ThemeLabel != "" {
		themeLabel = locales.VsCodeImportThemeName(preview.ThemeLabel)
		if !preview.ThemeAvailable {
			themeLabel = locales.VsCodeImportUnsupportedTheme(preview.ThemeLabel)
		}
	}
	available := availableImportParts(preview)
	first := false
	for _, option := range []struct {
		part    vscodeimport.Part
		label   string
		checked *bool
		enabled bool
	}{
		{vscodeimport.PartRecent, locales.VsCodeImportRecentCount(preview.Recent), &v.parts.Recent, available.Recent},
		{vscodeimport.PartSettings, locales.VsCodeImportSettingsCount(preview.Settings), &v.parts.Settings, available.Settings},
		{vscodeimport.PartKeybindings, locales.VsCodeImportKeybindingsCount(preview.Keybindings), &v.parts.Keybindings, available.Keybindings},
		{vscodeimport.PartSnippets, locales.VsCodeImportSnippetsCount(preview.Snippets), &v.parts.Snippets, available.Snippets},
		{vscodeimport.PartTheme, themeLabel, &v.parts.Theme, available.Theme},
	} {
		ui.Row(c.Key(option.part)).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			color := p.Text
			if !option.enabled {
				color = p.Text2
			}
			ui.Text(c, option.label).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0)
			toggle := setButtonDisabled(ui.Switch(c, option.checked).Label(option.label), !option.enabled)
			if option.enabled && !first {
				if focus {
					toggle.Focus()
				}
				first = true
			}
		})
	}
	for _, problem := range preview.Problems {
		ui.Text(c, problem).FontSize(theme.FontSmall).TextColor(p.Text2)
	}
	return first
}

func (w *Workbench) renderVSCodeImportResult(c *ui.Context, p *theme.Palette) {
	v := &w.vscode
	res := v.result
	data := res.data
	settingsChanged := len(data.SettingsKeys)
	if slices.Contains(data.SettingsKeys, "workbench.colorTheme") {
		settingsChanged--
	}
	ui.Column(c).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, locales.VsCodeImportResultTitle()).FontSize(theme.FontUI).
			FontWeight(theme.WeightSemibold).TextColor(p.Text)
		for _, row := range []struct {
			part           vscodeimport.Part
			selected       bool
			added, skipped int
		}{
			{vscodeimport.PartRecent, res.parts.Recent, data.RecentAdded, data.RecentSkipped},
			{vscodeimport.PartSettings, res.parts.Settings, settingsChanged, max(v.preview.Settings-settingsChanged, 0)},
			{vscodeimport.PartKeybindings, res.parts.Keybindings, data.BindingsAdded, data.BindingsSkipped},
			{vscodeimport.PartSnippets, res.parts.Snippets, data.SnippetsAdded, data.SnippetsSkipped},
			{vscodeimport.PartTheme, res.parts.Theme, 0, 0},
		} {
			if !row.selected {
				continue
			}
			msg := vsCodeImportPartLabel(row.part)
			if row.part != vscodeimport.PartTheme {
				msg = locales.VsCodeImportPartResult(msg, row.added, row.skipped)
			} else if data.ThemeID != "" {
				name := v.preview.ThemeLabel
				if applied, ok := w.themeRegistry().Lookup(data.ThemeID); ok {
					name = applied.Name
				}
				msg = locales.VsCodeImportThemeApplied(name)
			}
			color := p.Text
			i := slices.IndexFunc(data.Errors, func(f vscodeimport.PartError) bool { return f.Part == row.part })
			if i >= 0 {
				msg = locales.VsCodeImportPartFailed(msg, data.Errors[i].Err.Error())
				color = p.Deleted
			}
			ui.Text(c, msg).FontSize(theme.FontUI).TextColor(color)
		}
	})
}

func vsCodeImportPartLabel(part vscodeimport.Part) string {
	switch part {
	case vscodeimport.PartRecent:
		return locales.VsCodeImportRecent()
	case vscodeimport.PartSettings:
		return locales.VsCodeImportSettings()
	case vscodeimport.PartKeybindings:
		return locales.SettingsCatKeys()
	case vscodeimport.PartSnippets:
		return locales.VsCodeImportSnippets()
	case vscodeimport.PartTheme:
		return locales.VsCodeImportTheme()
	}
	return string(part)
}
