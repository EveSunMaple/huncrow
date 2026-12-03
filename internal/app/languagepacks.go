package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/langpack"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Capture the embedded languages before main adds the external catalogs.
var builtinLocaleTags = locales.Catalog.Languages()

type localeChoice struct {
	tag         string
	selected    bool
	unavailable bool
}

func (w *Workbench) localeChoices() []localeChoice {
	tags := append([]string{""}, builtinLocaleTags...)
	tags = append(tags, w.opts.LangPacks.Tags()...)
	current := w.set.Locale
	normalized := i18n.Normalize(current)
	choices := make([]localeChoice, 0, len(tags)+1)
	found := false
	for _, tag := range tags {
		selected := tag == normalized && (tag != "" || current == "")
		choices = append(choices, localeChoice{tag: tag, selected: selected})
		found = found || selected
	}
	if !found {
		choices = append(choices, localeChoice{tag: current, selected: true, unavailable: true})
	}
	return choices
}

func (choice localeChoice) label() string {
	if choice.unavailable {
		return locales.LocaleUnavailable(choice.tag)
	}
	return localeName(choice.tag)
}

// localeName uses the name readers of tag know their own language by.
func localeName(tag string) string {
	if tag == "" {
		return locales.LocaleSystem()
	}
	if name := i18n.Autonym(tag); name != "" {
		return name
	}
	return tag
}

func (w *Workbench) localeMenuEntries() []menuEntry {
	choices := w.localeChoices()
	entries := make([]menuEntry, 0, len(choices))
	for _, choice := range choices {
		entries = append(entries, menuEntry{
			Label: choice.label(), Checked: choice.selected, Disabled: choice.unavailable,
			Do: func() { w.setLocaleSetting(choice.tag) },
		})
	}
	return entries
}

func (w *Workbench) localeSelect(c *ui.Context, p *theme.Palette) {
	entries := w.localeMenuEntries()
	var current string
	for _, entry := range entries {
		if entry.Checked {
			current = entry.Label
			break
		}
	}
	b := ui.ButtonBase(c).Width(theme.SettingControl).Height(theme.ButtonHeight).Padding(0, theme.Space10).
		Gap(theme.Space6).Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(locales.SettingWorkbenchLocale()).Tooltip(current).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Text(c, current).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        w.settingsMenuID("settings-locale"),
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MinWidth:  theme.SettingControl,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.MenuMaxHeight,
	}, func() []menuEntry { return entries })
}

func (w *Workbench) languagePacksSection(c *ui.Context, p *theme.Palette) {
	packs := w.opts.LangPacks
	ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).Wrap().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.LangPacksTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text).Grow(1)
			setButtonDisabled(textButton(c.Key("open-folder"), p, locales.LangPacksOpenFolder(), buttonNormal), w.opts.LangPackDir == "").
				OnClick(w.openLanguagePackFolder)
		})
		ui.Text(c, locales.LangPacksRestartHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
		if len(packs.Packs) == 0 && len(packs.Problems) == 0 && w.opts.LangPackErr == nil {
			ui.Text(c, locales.LangPacksEmpty()).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
		for _, pack := range packs.Packs {
			languagePackRow(c.Key(pack.Tag), p, pack)
		}
		for _, problem := range packs.Problems {
			message := locales.LangPacksLoadFailed
			if localized := langPackProblemMessages[problem.Kind]; localized != nil {
				message = localized
			}
			languagePackProblemRow(c, p, problem, message())
		}
		if err := w.opts.LangPackErr; err != nil {
			languagePackProblemRow(c, p, langpack.Problem{File: ".", Detail: err.Error()}, locales.LangPacksLoadFailed())
		}
	})
}

func languagePackRow(c *ui.Context, p *theme.Palette, pack langpack.Pack) {
	ui.Row(c).Wrap().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, localeName(pack.Tag)).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text)
		ui.Text(c, pack.Tag).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text2)
		ui.Text(c, pack.File).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text2)
		if pack.Missing > 0 {
			ui.Text(c, locales.LangPackMissing(pack.Missing)).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
	})
}

func languagePackProblemRow(c *ui.Context, p *theme.Palette, problem langpack.Problem, message string) {
	ui.Column(c).Gap(theme.Space3).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).Wrap().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, problem.File).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text)
			if problem.Key != "" {
				ui.Text(c, problem.Key).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text)
			}
			ui.Text(c, message).FontSize(theme.FontSmall).TextColor(p.Deleted)
		})
		if problem.Detail != "" {
			ui.Text(c, problem.Detail).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text2)
		}
	})
}

var langPackProblemMessages = map[langpack.Kind]func() string{
	langpack.ReadFailed:     locales.LangPackReadFailed,
	langpack.TooLarge:       locales.LangPackTooLarge,
	langpack.InvalidJSON:    locales.LangPackInvalidJSON,
	langpack.InvalidTag:     locales.LangPackInvalidTag,
	langpack.BuiltinTag:     locales.LangPackBuiltinTag,
	langpack.DuplicateTag:   locales.LangPackDuplicateTag,
	langpack.TagMismatch:    locales.LangPackTagMismatch,
	langpack.UnknownKey:     locales.LangPackUnknownKey,
	langpack.InvalidMessage: locales.LangPackInvalidMessage,
	langpack.ArgMismatch:    locales.LangPackArgMismatch,
}

func (w *Workbench) openLanguagePackFolder() {
	dir := w.opts.LangPackDir
	go func() {
		err := langpack.EnsureDir(dir)
		w.update(func() {
			if err == nil {
				err = mygo.Shell.OpenPath(dir)
			}
			if err != nil {
				w.toast(locales.LangPacksOpenFailed(err.Error()))
			}
		})
	}()
}
