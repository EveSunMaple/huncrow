package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// aiCurrentEditorTab returns the active tab of the currently active editor group.
func (w *Workbench) aiCurrentEditorTab() *docTab {
	return w.activeTabIn(w.activeGroup)
}

// aiEditorRefWithOptions extracts a RefSelection (when tab has a non-empty
// selection) or RefFile for a named text editor tab. When includeText is false,
// selected text is omitted so per-frame UI rendering avoids slicing the buffer.
// When implicit is true and there is no selection, StartLine records the
// 1-based primary caret line.
func aiEditorRefWithOptions(t *docTab, includeText, implicit bool) (agents.Ref, bool) {
	if t == nil || t.kind != kindText || t.path == "" || t.isUntitled() || t.st == nil || t.st.Buffer == nil {
		return agents.Ref{}, false
	}
	buf := t.st.Buffer
	var parts []string
	minLine := buf.LineCount()
	maxLine := 0
	hasSel := false
	for _, sel := range t.st.Selections() {
		if sel.Anchor == sel.Head {
			continue
		}
		startOff, endOff := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		lo, hi := buf.Pos(startOff), buf.Pos(endOff)
		endLine := hi.Line + 1
		if hi.Col == 0 && hi.Line > lo.Line {
			endLine--
		}
		minLine = min(minLine, lo.Line+1)
		maxLine = max(maxLine, endLine)
		if includeText {
			parts = append(parts, buf.Slice(startOff, endOff))
		}
		hasSel = true
	}
	cleanPath := filepath.Clean(t.path)
	if hasSel {
		if maxLine < minLine {
			maxLine = minLine
		}
		var text string
		if includeText {
			text = strings.Join(parts, "\n")
		}
		return agents.Ref{
			Kind:      agents.RefSelection,
			Path:      cleanPath,
			StartLine: minLine,
			EndLine:   maxLine,
			Text:      text,
			Implicit:  implicit,
		}, true
	}
	ref := agents.Ref{
		Kind:     agents.RefFile,
		Path:     cleanPath,
		Implicit: implicit,
	}
	if implicit {
		ref.StartLine = max(1, t.st.CursorPos().Line+1)
	}
	return ref, true
}

// aiExplicitRefsCover reports whether refs already contain an explicit
// reference covering the same file or selection line range as implicit.
func aiExplicitRefsCover(refs []agents.Ref, implicit agents.Ref) bool {
	for _, ref := range refs {
		if sameAIRef(ref, implicit) {
			return true
		}
	}
	return false
}

// aiComposerImplicitContext returns the lightweight implicit editor context
// to show in the composer and whether the current session excludes sending it.
func (w *Workbench) aiComposerImplicitContext() (ref agents.Ref, excluded bool, ok bool) {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return agents.Ref{}, false, false
	}
	ref, ok = aiEditorRefWithOptions(w.aiCurrentEditorTab(), false, true)
	if !ok {
		return agents.Ref{}, false, false
	}
	if aiExplicitRefsCover(w.ai.refs, ref) {
		return agents.Ref{}, false, false
	}
	excluded = w.ai.chat != nil && w.ai.chat.excludeEditorContext
	return ref, excluded, true
}

// aiSendImplicitRef constructs the full implicit editor context ref to attach
// when sending from the composer, or returns ok=false when disabled, excluded
// for the active session, unavailable, or already covered by explicitRefs.
func (w *Workbench) aiSendImplicitRef(chat *aiChatSession, explicitRefs []agents.Ref) (agents.Ref, bool) {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return agents.Ref{}, false
	}
	if chat != nil && chat.excludeEditorContext {
		return agents.Ref{}, false
	}
	ref, ok := aiEditorRefWithOptions(w.aiCurrentEditorTab(), true, true)
	if !ok || aiExplicitRefsCover(explicitRefs, ref) {
		return agents.Ref{}, false
	}
	return ref, true
}

// aiToggleSessionEditorContext toggles whether the current conversation session
// skips attaching the implicit editor context on send, without touching settings.
func (w *Workbench) aiToggleSessionEditorContext() {
	if w.ai.chat == nil {
		return
	}
	w.ai.chat.excludeEditorContext = !w.ai.chat.excludeEditorContext
}

// aiPinImplicitEditorContext promotes the current editor context into an
// explicit reference in the composer so switching tabs no longer changes it.
func (w *Workbench) aiPinImplicitEditorContext() {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return
	}
	ref, ok := aiEditorRef(w.aiCurrentEditorTab())
	if !ok {
		return
	}
	w.aiAddRefs(ref)
}

func aiPathBase(path string) string {
	base := filepath.Base(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return path
	}
	return base
}

func aiRelDisplayPath(path, root string) string {
	if path != "" && root != "" {
		if rel, err := filepath.Rel(root, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return path
}

func aiLineRangeNumbers(startLine, endLine int) string {
	if startLine <= 0 {
		return ""
	}
	if endLine > startLine {
		return strconv.Itoa(startLine) + "-" + strconv.Itoa(endLine)
	}
	return strconv.Itoa(startLine)
}

func aiSelectionChipName(base string, startLine, endLine int) string {
	if rng := aiLineRangeNumbers(startLine, endLine); rng != "" {
		return base + ":" + rng
	}
	return base
}

func aiRefFileURI(ref agents.Ref) string {
	if ref.Path == "" {
		return ""
	}
	uri := acp.ResourceLinkBlock(ref.Path).URI
	if uri == "" || ref.StartLine <= 0 {
		return uri
	}
	uri += "#L" + strconv.Itoa(ref.StartLine)
	if ref.Kind == agents.RefSelection && ref.EndLine > ref.StartLine {
		uri += ":" + strconv.Itoa(ref.EndLine)
	}
	return uri
}

func (w *Workbench) aiImplicitComposerItem(ref agents.Ref, excluded bool, root string) aiAttachItem {
	base := aiPathBase(ref.Path)
	relDir := aiRelParentDir(ref.Path, root)
	relDisplay := aiRelDisplayPath(ref.Path, root)

	it := aiAttachItem{
		Key:     "implicit",
		Badge:   locales.AiContextAutoBadge(),
		Muted:   excluded,
		OnClick: w.aiPinImplicitEditorContext,
	}
	if ref.Kind == agents.RefSelection {
		rng := aiLineRangeNumbers(ref.StartLine, ref.EndLine)
		it.Name = aiSelectionChipName(base, ref.StartLine, ref.EndLine)
		it.Subtitle = relDir
		it.Icon = icons.CodeFile
		if rng != "" {
			relDisplay += ":" + rng
		}
		if excluded {
			it.Tooltip = locales.AiContextExcludedTip(relDisplay)
		} else {
			it.Tooltip = locales.AiContextSelectionTip(relDisplay)
		}
	} else {
		it.Name = base
		it.FileIconName = base
		if ref.StartLine > 0 {
			it.Subtitle = aiLineRangeText(ref.StartLine, 0)
			if relDir != "" {
				it.Subtitle += " · " + relDir
			}
			relDisplay += ":" + strconv.Itoa(ref.StartLine)
		} else {
			it.Subtitle = relDir
		}
		if excluded {
			it.Tooltip = locales.AiContextExcludedTip(relDisplay)
		} else {
			it.Tooltip = locales.AiContextFileTip(relDisplay)
		}
	}
	it.Tooltip += "\n" + locales.AiContextPinTip()

	if excluded {
		it.Action = &aiAttachAction{
			Icon:    icons.EyeOff,
			Label:   locales.AiContextIncludeSession(),
			Quiet:   true,
			OnClick: w.aiToggleSessionEditorContext,
		}
	} else {
		it.Action = &aiAttachAction{
			Icon:    icons.Eye,
			Label:   locales.AiContextExcludeSession(),
			OnClick: w.aiToggleSessionEditorContext,
		}
	}
	return it
}

// aiAttachItemForContextRef converts a parsed <ide_context> reference from a
// user transcript entry into a clickable attachment chip.
func aiAttachItemForContextRef(ref agents.Ref, root string) (aiAttachItem, bool) {
	if ref.Path == "" {
		return aiAttachItem{}, false
	}
	base := aiPathBase(ref.Path)
	relDir := aiRelParentDir(ref.Path, root)
	relDisplay := aiRelDisplayPath(ref.Path, root)
	badge := ""
	if ref.Implicit {
		badge = locales.AiContextAutoBadge()
	}
	uri := aiRefFileURI(ref)

	switch ref.Kind {
	case agents.RefSelection:
		tip := relDisplay
		if rng := aiLineRangeNumbers(ref.StartLine, ref.EndLine); rng != "" {
			tip += ":" + rng
		}
		return aiAttachItem{
			Name:     aiSelectionChipName(base, ref.StartLine, ref.EndLine),
			Subtitle: relDir,
			Tooltip:  tip,
			Icon:     icons.CodeFile,
			URI:      uri,
			Badge:    badge,
		}, true
	case agents.RefFile:
		sub := relDir
		tip := relDisplay
		if ref.StartLine > 0 {
			sub = aiLineRangeText(ref.StartLine, 0)
			if relDir != "" {
				sub += " · " + relDir
			}
			tip += ":" + strconv.Itoa(ref.StartLine)
		} else if sub == "" {
			if ext := strings.TrimPrefix(filepath.Ext(base), "."); ext != "" {
				sub = strings.ToUpper(ext)
			}
		}
		return aiAttachItem{
			Name:         base,
			Subtitle:     sub,
			Tooltip:      tip,
			FileIconName: base,
			URI:          uri,
			Badge:        badge,
		}, true
	case agents.RefDiff:
		sub := locales.AiContextDiff()
		if relDir != "" {
			sub += " · " + relDir
		}
		return aiAttachItem{
			Name:     base,
			Subtitle: sub,
			Tooltip:  relDisplay,
			Icon:     icons.Diff,
			URI:      uri,
		}, true
	default:
		return aiAttachItem{}, false
	}
}
