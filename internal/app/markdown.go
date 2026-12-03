package app

import (
	"image"
	"image/color"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// markdownMode selects how a Markdown-capable text tab is displayed.
type markdownMode int

const (
	mdModeEdit markdownMode = iota
	mdModeSplit
	mdModePreview
)

// isMarkdownTab reports whether t can use Markdown preview (by file extension
// or by manually selecting the Markdown language mode).
func isMarkdownTab(t *docTab) bool {
	if t == nil || t.kind != kindText || t.st == nil {
		return false
	}
	if mdpkg.IsMarkdownPath(t.path) {
		return true
	}
	if l := t.st.Buffer.Language(); l != nil && strings.EqualFold(l.Name, "Markdown") {
		return true
	}
	return false
}

// setMarkdownMode switches t to mode when t supports Markdown preview.
func (w *Workbench) setMarkdownMode(t *docTab, mode markdownMode) {
	if !isMarkdownTab(t) {
		return
	}
	if t.mdMode != mode {
		t.mdMode = mode
		t.mdSyncInit = false
		t.mdSyncSuppress = false
	}
}

// toggleMarkdownSplit toggles t between side-by-side split preview and source edit.
func (w *Workbench) toggleMarkdownSplit(t *docTab) {
	if !isMarkdownTab(t) {
		return
	}
	if t.mdMode == mdModeSplit {
		w.setMarkdownMode(t, mdModeEdit)
	} else {
		w.setMarkdownMode(t, mdModeSplit)
	}
}

// toggleMarkdownPreview toggles t between fullscreen preview and source edit.
func (w *Workbench) toggleMarkdownPreview(t *docTab) {
	if !isMarkdownTab(t) {
		return
	}
	if t.mdMode == mdModePreview {
		w.setMarkdownMode(t, mdModeEdit)
	} else {
		w.setMarkdownMode(t, mdModePreview)
	}
}

// markdownTheme returns a cached MyGo Markdown theme built from palette p and
// the user's editor font settings.
func (w *Workbench) markdownTheme(p *theme.Palette) *mygomd.Theme {
	cf := w.codeFont()
	bodySize := theme.FontMarkdownBody
	if w.set.EditorFontSize > 0 {
		bodySize = max(theme.FontUI, w.set.EditorFontSize+1.5)
	}
	if w.mdThemeCached != nil && w.mdThemeDark == p.Dark && w.mdThemeFont == cf.Family &&
		w.mdThemeSize == bodySize && w.themes.mdThemeVer == w.themes.version && w.themes.mdThemePal == *p {
		return w.mdThemeCached
	}
	w.mdThemeDark = p.Dark
	w.mdThemeFont = cf.Family
	w.mdThemeSize = bodySize
	w.themes.mdThemeVer = w.themes.version
	w.themes.mdThemePal = *p
	w.mdThemeCached = theme.Markdown(p, bodySize, cf.Family)
	return w.mdThemeCached
}

// markdownOptions returns the persistent MyGo markdown.Options for t, keeping
// the image cache alive across frames while refreshing theme and callbacks.
func (w *Workbench) markdownOptions(p *theme.Palette, t *docTab) *mygomd.Options {
	dir := ""
	if t.path != "" {
		dir = filepath.Dir(t.path)
	}
	if t.mdOpts == nil || t.mdDir != dir || t.mdImageRoot != w.ws {
		t.mdOpts = &mygomd.Options{}
		t.mdDir, t.mdImageRoot = dir, w.ws
		if t.path != "" && w.ws != nil && w.wsCtx != nil {
			images := mdpkg.NewPreviewImages(w.wsCtx, w.ws, t.path, markdownSVGParser(p))
			t.mdOpts.LoadImage = func(source string) (ui.ImageSource, error) {
				var bitmap ui.ImageSource
				err := images.Load(source, func(img image.Image) { bitmap = ui.NewBitmap(img) })
				return bitmap, err
			}
		}
	}
	opts := t.mdOpts
	opts.Theme = w.markdownTheme(p)
	opts.Anchor = t.mdAnchor
	opts.AnchorVersion = t.mdAnchorVer
	tab := t
	opts.AnchorBlock = func(d *parser.Document, name string) int {
		return w.resolveMarkdownAnchorBlock(tab, d, name)
	}
	opts.OnLink = func(rawURL string) {
		w.handleMarkdownLink(tab, rawURL)
	}
	opts.OnTask = func(line int, checked bool) {
		w.applyMarkdownTask(tab, line, checked)
	}
	opts.Code = w.mermaidCodeBlocks(p, "tab:"+strconv.Itoa(t.id)+":"+t.path)
	return opts
}

// setMarkdownAnchor requests scrolling t's Markdown preview to anchor on the
// next build of mygomd.View.
func (w *Workbench) setMarkdownAnchor(t *docTab, anchor string) {
	if t == nil || anchor == "" {
		return
	}
	t.mdAnchor = anchor
	t.mdAnchorVer++
	// MyGo reveals the anchor with ScrollNearest, which leaves a heading
	// already on screen where it is. Starting from the end puts every
	// heading above the view, so it lines up with the top (or the view stays
	// at the end when the heading is in the last screen).
	t.mdScroll.Y = t.mdScroll.MaxY
	if t.mdOpts != nil {
		t.mdOpts.Anchor = t.mdAnchor
		t.mdOpts.AnchorVersion = t.mdAnchorVer
	}
}

// scrollMarkdownPreviewToLine scrolls t's Markdown preview to the heading on
// 1-based line. When suppressSplitSync is true, split scroll synchronization
// aligns to the editor's post-jump scroll instead of overriding the preview.
func (w *Workbench) scrollMarkdownPreviewToLine(t *docTab, line int, suppressSplitSync bool) {
	if t == nil || line < 1 {
		return
	}
	if suppressSplitSync {
		t.mdSyncSuppress = true
	}
	w.setMarkdownAnchor(t, formatMarkdownLineAnchor(line))
}

func markdownSVGParser(p *theme.Palette) func([]byte) (mdpkg.SVGPreview, error) {
	dark, text := p.Dark, p.Text.SRGB()
	current := color.NRGBA{R: text.R, G: text.G, B: text.B, A: text.A}
	return func(data []byte) (mdpkg.SVGPreview, error) {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return mdpkg.SVGPreview{}, err
		}
		svg = svg.WithDark(dark)
		w, h := svg.Size()
		return mdpkg.SVGPreview{
			Width: w, Height: h,
			Rasterize: func(w, h int) image.Image { return svg.Image(w, h, current) },
		}, nil
	}
}

// handleMarkdownLink classifies and dispatches clicks on Markdown preview links
// via internal/markdown.ResolveAsset.
func (w *Workbench) handleMarkdownLink(t *docTab, rawURL string) {
	if t == nil || rawURL == "" {
		return
	}
	kind, resolved := mdpkg.ResolveAsset(t.path, rawURL)
	switch kind {
	case mdpkg.AssetAnchor:
		w.setMarkdownAnchor(t, resolved)
	case mdpkg.AssetRemote:
		if ui.SafeToOpen(resolved) {
			w.services.OpenURL(resolved)
		}
	case mdpkg.AssetLocal:
		if t.path == "" {
			return
		}
		if resolved != "" {
			if w.ws == nil {
				w.toast(locales.WorkspacePathOutside())
				return
			}
			w.openFile(resolved, false)
		}
	}
}

// applyMarkdownTask toggles the GFM task checkbox on 1-based line in t's buffer.
func (w *Workbench) applyMarkdownTask(t *docTab, line int, checked bool) {
	if t == nil || t.kind != kindText || t.st == nil || t.st.ReadOnly {
		return
	}
	old := t.st.Buffer.String()
	updated, ok := toggleMarkdownTask(old, line, checked)
	if !ok || updated == old {
		return
	}
	t.st.Buffer.Edit(textEdit(old, updated))
	t.preview = false
}

// toggleMarkdownTask updates the GFM task list checkbox on 1-based line in src.
// It returns the updated source and true if a task checkbox was found on that line.
func toggleMarkdownTask(src string, line int, checked bool) (string, bool) {
	if line < 1 || src == "" {
		return src, false
	}
	lines := strings.SplitAfter(src, "\n")
	if line > len(lines) {
		return src, false
	}
	l := lines[line-1]
	idx := findTaskCheckboxOffset(l)
	if idx < 0 {
		return src, false
	}
	mark := "[ ]"
	if checked {
		mark = "[x]"
	}
	if l[idx:idx+3] == mark {
		return src, false
	}
	lines[line-1] = l[:idx] + mark + l[idx+3:]
	return strings.Join(lines, ""), true
}

// findTaskCheckboxOffset locates the byte offset of a GFM task checkbox
// ("[ ]", "[x]", "[X]") after list markers (and optional blockquote prefixes) on line.
func findTaskCheckboxOffset(line string) int {
	i, n := 0, len(line)
	for {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i < n && line[i] == '>' {
			i++
			continue
		}
		break
	}
	if i >= n {
		return -1
	}
	switch line[i] {
	case '-', '*', '+':
		i++
	default:
		if line[i] < '0' || line[i] > '9' {
			return -1
		}
		for i < n && line[i] >= '0' && line[i] <= '9' {
			i++
		}
		if i >= n || (line[i] != '.' && line[i] != ')') {
			return -1
		}
		i++
	}
	if i >= n || (line[i] != ' ' && line[i] != '\t') {
		return -1
	}
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i+2 >= n || line[i] != '[' || line[i+2] != ']' {
		return -1
	}
	switch line[i+1] {
	case ' ', 'x', 'X':
		return i
	default:
		return -1
	}
}

// syncScrollTarget maps an editor vertical scroll position onto the preview
// scroll range [0, previewMax] proportionally.
func syncScrollTarget(editorY, editorMax float64, previewMax float32) float32 {
	if editorMax <= 0 || previewMax <= 0 {
		return 0
	}
	ratio := min(max(editorY/editorMax, 0), 1)
	return float32(ratio) * previewMax
}

// syncMarkdownSplitScroll drives the preview pane scroll position when the
// editor's vertical scroll changes, without feeding back into the editor.
func (w *Workbench) syncMarkdownSplitScroll(t *docTab) {
	if t == nil || t.st == nil {
		return
	}
	edY := t.st.ScrollY()
	if t.mdSyncSuppress {
		t.mdLastEditorScroll = edY
		t.mdSyncInit = true
		if t.mdAnchor == "" && t.st.ViewportHeight() > 0 {
			t.mdSyncSuppress = false
		}
		return
	}
	if !t.mdSyncInit {
		t.mdSyncInit = true
		t.mdLastEditorScroll = edY
		return
	}
	if math.Abs(edY-t.mdLastEditorScroll) <= 0.5 {
		return
	}
	t.mdLastEditorScroll = edY
	totalH := t.st.LineTop(t.st.Buffer.LineCount())
	viewH := t.st.ViewportHeight()
	edMax := max(0.0, totalH-viewH)
	if edMax <= 0 || t.mdScroll.MaxY <= 0 {
		return
	}
	t.mdScroll.Y = syncScrollTarget(edY, edMax, t.mdScroll.MaxY)
}

// markdownSplitView renders side-by-side source editing and live rendered
// Markdown preview using MyGo's native ui.SplitPercent.
func (w *Workbench) markdownSplitView(c *ui.Context, p *theme.Palette, t *docTab) {
	if w.mdSplitPct <= 0 || w.mdSplitPct >= 100 {
		w.mdSplitPct = theme.MarkdownSplitDefault
	}
	ui.SplitPercent(
		c.Key("md-split-"+strconv.Itoa(t.id)),
		&w.mdSplitPct,
		func() {
			w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id))
		},
		func() {
			w.syncMarkdownSplitScroll(t)
			w.markdownPreviewPane(c, p, t, false)
		},
	).SplitReset(theme.MarkdownSplitDefault).Grow(1).MinHeight(0)
}

// markdownPreviewPane renders the scrollable native MyGo Markdown view for t.
// In fullscreen mode it centers the content within a comfortable reading width.
func (w *Workbench) markdownPreviewPane(c *ui.Context, p *theme.Palette, t *docTab, fullscreen bool) {
	appliedAnchor, appliedVer := t.mdAnchor, t.mdAnchorVer
	opts := w.markdownOptions(p, t)
	src := t.st.Buffer.String()
	ui.Scroll(c.Key("md-scroll-"+strconv.Itoa(t.id))).TrackScroll(&t.mdScroll).
		Grow(1).MinHeight(0).MinWidth(0).Padding(0, theme.ScrollbarGutter, 0, 0).Background(p.Base).Children(func() {
		if fullscreen {
			ui.Column(c).WidthPercent(100).AlignItems(ui.Center).
				Padding(theme.MarkdownPadY, theme.MarkdownPadX).Children(func() {
				ui.Column(c).WidthPercent(100).MaxWidth(theme.MarkdownMaxWidth).AlignItems(ui.Stretch).Children(func() {
					mygomd.View(c.Key("md-view-"+strconv.Itoa(t.id)), src, opts)
				})
			})
			return
		}
		ui.Column(c).WidthPercent(100).AlignItems(ui.Stretch).
			Padding(theme.Space20, theme.Space24).Children(func() {
			mygomd.View(c.Key("md-view-"+strconv.Itoa(t.id)), src, opts)
		})
	})
	if appliedAnchor != "" && t.mdAnchorVer == appliedVer {
		t.mdAnchor = ""
		opts.Anchor = ""
		if t.mdSyncSuppress {
			c.Services().Invalidate()
		}
	}
}
