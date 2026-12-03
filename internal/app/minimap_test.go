package app

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/minimap"
	"github.com/Licoy/huncrow/locales"
)

func TestMinimapCacheInvalidationStaleGenAndLineLimit(t *testing.T) {
	buf := editor.NewBuffer("package main\nfunc hello() {}\n")
	buf.SetLanguage(editor.LanguageFor("main.go"))

	var cache minimapCache
	cache.sync(buf, 4, 80, nil)
	if !cache.syntaxUsed {
		t.Fatal("expected syntax highlighting to be used for Go file under line limit")
	}
	if cache.lineCount != buf.LineCount() || cache.version != buf.Version() {
		t.Fatalf("unexpected cache state: lines=%d ver=%d", cache.lineCount, cache.version)
	}
	hasKeyword := false
	for _, run := range cache.lineRuns(0) {
		if editor.TokenKind(run.Kind) == editor.TokenKeyword {
			hasKeyword = true
			break
		}
	}
	if !hasKeyword {
		t.Fatalf("expected keyword token run on line 0, got %+v", cache.lineRuns(0))
	}

	// Edit buffer -> version changes -> cache recomputes on sync.
	oldVer := cache.version
	buf.Edit(editor.Edit{Start: buf.Len(), End: buf.Len(), Text: "var x = 1\n"})
	cache.sync(buf, 4, 80, nil)
	if cache.version == oldVer || cache.lineCount != buf.LineCount() {
		t.Fatalf("cache did not refresh after edit: ver=%d oldVer=%d lines=%d", cache.version, oldVer, cache.lineCount)
	}

	// Stale generation result must be discarded.
	var asyncCache minimapCache
	largeText := strings.Repeat("func f() {}\n", minimapAsyncThreshold+20)
	largeBuf := editor.NewBuffer(largeText)
	largeBuf.SetLanguage(editor.LanguageFor("main.go"))

	published := make(chan func(), 4)
	publish := func(fn func()) { published <- fn }

	asyncCache.sync(largeBuf, 4, 80, publish)
	if !asyncCache.pending {
		t.Fatal("expected large buffer sync to run asynchronously")
	}
	staleGen := asyncCache.gen

	// Mutate buffer and start a newer job before applying the first job.
	largeBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "// top\n"})
	asyncCache.sync(largeBuf, 4, 80, publish)
	if asyncCache.gen == staleGen {
		t.Fatal("expected generation to increment on re-sync")
	}

	// Apply a manually-constructed stale generation callback; must be ignored.
	asyncCache.apply(staleGen, largeBuf, largeBuf.Version(), largeBuf.Language(), 4, 80, nil, nil, 999999, false)
	if asyncCache.lineCount == 999999 {
		t.Fatal("stale generation result should have been discarded")
	}

	// Drain published callbacks and verify latest generation applies cleanly.
	deadline := time.After(5 * time.Second)
	for asyncCache.pending {
		select {
		case fn := <-published:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for async minimap computation")
		}
	}
	if asyncCache.lineCount != largeBuf.LineCount() || asyncCache.version != largeBuf.Version() {
		t.Fatalf("expected latest async result: got lines=%d ver=%d, want lines=%d ver=%d",
			asyncCache.lineCount, asyncCache.version, largeBuf.LineCount(), largeBuf.Version())
	}

	// File exceeding minimapMaxSyntaxLines skips tokenizer and uses Kind 0.
	hugeText := strings.Repeat("func a() {}\n", minimapMaxSyntaxLines+5)
	hugeBuf := editor.NewBuffer(hugeText)
	hugeBuf.SetLanguage(editor.LanguageFor("main.go"))
	var hugeCache minimapCache
	hugeCache.sync(hugeBuf, 4, 80, nil)
	if hugeCache.syntaxUsed {
		t.Fatal("expected syntax tokenization to be skipped above minimapMaxSyntaxLines")
	}
	if hugeCache.lineCount != hugeBuf.LineCount() {
		t.Fatalf("lineCount=%d, want %d", hugeCache.lineCount, hugeBuf.LineCount())
	}
	for _, run := range hugeCache.lineRuns(0) {
		if run.Kind != 0 {
			t.Fatalf("expected Kind 0 above line limit, got %d", run.Kind)
		}
	}
}

func TestMinimapDragStateMachineEditorAndDiff(t *testing.T) {
	// Real editor.State laid out in ui.Tester.
	lines := strings.Repeat("line of code\n", 200)
	buf := editor.NewBuffer(lines)
	st := &editor.State{Buffer: buf, NoScrollPastEnd: true}

	tt := ui.NewTester(func(c *ui.Context) {
		editor.View(c, st).Size(400, 200)
	}, 400, 200)
	tt.Frame()

	var tr minimapTrack
	tr.geom = editorMinimapGeometry(st, 200)
	layout := tr.geom.Layout()
	if layout.SliderHeight <= 0 {
		t.Fatalf("expected positive slider height, got %+v", layout)
	}

	now := time.Now()
	// 1. Press inside slider -> starts dragging without jumping, records start scroll.
	st.SetScrollY(100)
	tt.Frame()
	tr.geom = editorMinimapGeometry(st, 200)
	layout = tr.geom.Layout()
	insideY := float32(layout.SliderTop + layout.SliderHeight/2)
	if !tr.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Y: insideY}, now, st.ScrollY, st.SetScrollY) {
		t.Fatal("expected PointerDown on slider to be consumed")
	}
	if !tr.dragging {
		t.Fatal("expected dragging=true after PointerDown")
	}
	if math.Abs(tr.dragStartScroll-100) > 1e-3 {
		t.Fatalf("dragStartScroll=%v, want 100", tr.dragStartScroll)
	}

	// Drag by +30 DIPs and verify SetScrollY matches Geometry.DragScroll.
	wantDrag := tr.geom.DragScroll(tr.dragStartScroll, 30)
	if !tr.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, Button: 0, Y: insideY + 30}, now, st.ScrollY, st.SetScrollY) {
		t.Fatal("expected PointerMove during drag to be consumed")
	}
	if math.Abs(st.ScrollY()-wantDrag) > 1e-3 {
		t.Fatalf("ScrollY=%v, want %v", st.ScrollY(), wantDrag)
	}

	// PointerUp ends drag.
	if !tr.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, Y: insideY + 30}, now, st.ScrollY, st.SetScrollY) {
		t.Fatal("expected PointerUp to end drag")
	}
	if tr.dragging {
		t.Fatal("expected dragging=false after PointerUp")
	}

	// 2. Press outside slider -> jumps via ScrollToCenter, then continues dragging.
	st.SetScrollY(0)
	tt.Frame()
	tr.geom = editorMinimapGeometry(st, 200)
	outsideY := float32(160)
	wantJump := tr.geom.ScrollToCenter(float64(outsideY))
	if !tr.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Y: outsideY}, now, st.ScrollY, st.SetScrollY) {
		t.Fatal("expected PointerDown outside slider to be consumed")
	}
	if !tr.dragging {
		t.Fatal("expected dragging=true after click outside slider")
	}
	if math.Abs(st.ScrollY()-wantJump) > 1e-3 {
		t.Fatalf("jump ScrollY=%v, want %v", st.ScrollY(), wantJump)
	}
	wantAfterDrag := tr.geom.DragScroll(wantJump, -20)
	tr.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, Button: 0, Y: outsideY - 20}, now, st.ScrollY, st.SetScrollY)
	if math.Abs(st.ScrollY()-wantAfterDrag) > 1e-3 {
		t.Fatalf("post-jump drag ScrollY=%v, want %v", st.ScrollY(), wantAfterDrag)
	}
	tr.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, Y: outsideY - 20}, now, st.ScrollY, st.SetScrollY)

	// 3. Wheel scroll adds DY to ScrollY.
	beforeWheel := st.ScrollY()
	if !tr.handleInput(ui.InputEvent{Kind: ui.InputScroll, DY: 40}, now, st.ScrollY, st.SetScrollY) {
		t.Fatal("expected InputScroll to be consumed")
	}
	if st.ScrollY() <= beforeWheel {
		t.Fatalf("expected wheel scroll to increase ScrollY: before=%v after=%v", beforeWheel, st.ScrollY())
	}

	// 4. Same drag state machine with real editor.DiffState.
	oldBuf := editor.NewBuffer(strings.Repeat("old line\n", 120))
	newBuf := editor.NewBuffer(strings.Repeat("new line\n", 120))
	diffSt := &editor.DiffState{Old: oldBuf, New: newBuf, ExpandUnchanged: true}
	dtt := ui.NewTester(func(c *ui.Context) {
		editor.DiffView(c, diffSt).Size(600, 200)
	}, 600, 200)
	dtt.Frame()

	var dtr minimapTrack
	dtr.geom = diffOverviewGeometry(diffSt, 200)
	wantDiffJump := dtr.geom.ScrollToCenter(150)
	dtr.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Y: 150}, now, diffSt.ScrollY, diffSt.SetScrollY)
	if math.Abs(diffSt.ScrollY()-wantDiffJump) > 1e-3 {
		t.Fatalf("diff ScrollY=%v, want %v", diffSt.ScrollY(), wantDiffJump)
	}
}

func TestMinimapHoverPreviewLifecycleAndFoldedLineAt(t *testing.T) {
	// Build a Go file with a foldable function block.
	var sb strings.Builder
	sb.WriteString("package main\n\n")
	sb.WriteString("func alpha() {\n")
	for range 10 {
		sb.WriteString("\tx := 1\n")
	}
	sb.WriteString("}\n")
	for range 20 {
		sb.WriteString("var tail = 0\n")
	}
	buf := editor.NewBuffer(sb.String())
	buf.SetLanguage(editor.LanguageFor("main.go"))
	st := &editor.State{Buffer: buf}

	var tr minimapTrack
	hovered := true
	tt := ui.NewTester(func(c *ui.Context) {
		editor.View(c, st).Size(400, 200)
		tr.syncHover(c, hovered, st.ScrollY(), buf.Version())
	}, 400, 200)

	// Fold lines inside func alpha (line 2).
	st.Fold(2)
	tt.Frame()

	// Preview should NOT be open immediately.
	if tr.previewOpen {
		t.Fatal("preview should not open before hover delay")
	}

	// Advance clock by 200ms (< 300ms): still closed.
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if tr.previewOpen {
		t.Fatal("preview should still be closed before minimapHoverDelay")
	}

	// Advance another 150ms (>= 300ms): preview opens.
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if !tr.previewOpen {
		t.Fatal("expected preview to open after minimapHoverDelay")
	}

	// Verify LineAt skips folded lines.
	foldedTop := st.LineTop(2)
	afterFoldTop := st.LineTop(14)
	if afterFoldTop <= foldedTop {
		t.Fatalf("expected line after fold to be below fold start: foldedTop=%v afterFoldTop=%v", foldedTop, afterFoldTop)
	}
	gotLine := minimap.LineAt(buf.LineCount(), st.LineTop, afterFoldTop+1)
	if gotLine < 14 {
		t.Fatalf("expected LineAt below fold to be >= 14, got %d", gotLine)
	}

	// External scroll hides preview.
	st.SetScrollY(40)
	tt.Frame()
	if tr.previewOpen {
		t.Fatal("preview should hide when editor scrolls")
	}

	// Re-open preview, then pointer leaves -> hides.
	tt.Advance(minimapHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if !tr.previewOpen {
		t.Fatal("expected preview to re-open after resting")
	}
	hovered = false
	tt.Frame()
	if tr.previewOpen {
		t.Fatal("preview should hide when pointer leaves")
	}

	// Re-open preview, then start dragging -> hides.
	hovered = true
	tt.Frame()
	tt.Advance(minimapHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if !tr.previewOpen {
		t.Fatal("expected preview to open before drag")
	}
	tr.geom = editorMinimapGeometry(st, 200)
	tr.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Y: 50}, time.Now(), st.ScrollY, st.SetScrollY)
	if tr.previewOpen {
		t.Fatal("preview should hide on PointerDown/drag")
	}
}

func TestDiffOverviewMarksSplitAndUnified(t *testing.T) {
	// Contains: pure deletion (hunk 0), modification (hunk 1), pure addition (hunk 2).
	oldText := strings.Join([]string{
		"a", "del1", "del2", "b", "c", "d", "e", "f", "g", "modOld", "h", "i", "j", "k", "l", "m",
	}, "\n") + "\n"
	newText := strings.Join([]string{
		"a", "b", "c", "d", "e", "f", "g", "modNew", "h", "i", "j", "k", "l", "add1", "add2", "m",
	}, "\n") + "\n"

	for _, layoutMode := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
		st := &editor.DiffState{
			Old:             editor.NewBuffer(oldText),
			New:             editor.NewBuffer(newText),
			Layout:          layoutMode,
			ExpandUnchanged: true,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			editor.DiffView(c, st).Size(600, 300)
		}, 600, 300)
		tt.Frame()

		geom := diffOverviewGeometry(st, 300)
		layout := geom.Layout()
		marks := diffOverviewMarks(st, layout, 2)

		// Expected marks:
		// - pure delete: 1 Deleted mark
		// - modify: 1 Deleted mark + 1 Added mark
		// - pure add: 1 Added mark
		// Total = 4 marks.
		if len(marks) != 4 {
			t.Fatalf("layout=%v: got %d marks (%+v), want 4", layoutMode, len(marks), marks)
		}
		deletedCount, addedCount := 0, 0
		for _, mk := range marks {
			if mk.Height < 2 {
				t.Fatalf("mark height %v < minHeight 2", mk.Height)
			}
			if mk.Kind == diffMarkDeleted {
				deletedCount++
				if layoutMode == editor.DiffSplit && mk.Column != diffMarkLeft {
					t.Fatalf("split deleted mark should be in left column, got %v", mk.Column)
				}
				if layoutMode == editor.DiffUnified && mk.Column != diffMarkFull {
					t.Fatalf("unified deleted mark should be full width, got %v", mk.Column)
				}
			} else {
				addedCount++
				if layoutMode == editor.DiffSplit && mk.Column != diffMarkRight {
					t.Fatalf("split added mark should be in right column, got %v", mk.Column)
				}
				if layoutMode == editor.DiffUnified && mk.Column != diffMarkFull {
					t.Fatalf("unified added mark should be full width, got %v", mk.Column)
				}
			}
		}
		if deletedCount != 2 || addedCount != 2 {
			t.Fatalf("layout=%v: deleted=%d added=%d, want 2 and 2", layoutMode, deletedCount, addedCount)
		}

		// Verify preview side selection.
		if layoutMode == editor.DiffSplit {
			leftSide, _ := diffOverviewPreviewTarget(st, geom, 2, 50, 16)
			rightSide, _ := diffOverviewPreviewTarget(st, geom, 12, 50, 16)
			if leftSide != editor.DiffOld || rightSide != editor.DiffNew {
				t.Fatalf("split preview sides: left=%v right=%v, want Old/New", leftSide, rightSide)
			}
		} else {
			// Pointing at deleted hunk block selects Old side.
			h0 := st.Hunks()[0]
			delY := (st.LineTop(editor.DiffOld, h0.OldStart)+1)*layout.Scale - layout.Offset
			side, line := diffOverviewPreviewTarget(st, geom, 8, delY, 16)
			if side != editor.DiffOld || line < h0.OldStart || line >= h0.OldEnd {
				t.Fatalf("unified deleted block preview: side=%v line=%d, want Old in [%d,%d)", side, line, h0.OldStart, h0.OldEnd)
			}
		}
	}
}

func TestMinimapSettingMenuToggleAndDisabledState(t *testing.T) {
	dir := t.TempDir()
	w := New(Options{UserData: dir})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	// Settings are written in the background; finish those writes before
	// TempDir cleanup so it does not race with the staging directory.
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	t.Cleanup(func() {
		for w.settingsSaving {
			select {
			case fn := <-updates:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for settings to be saved")
			}
		}
	})

	// Default is true.
	if !w.set.EditorMinimap {
		t.Fatal("expected EditorMinimap default to be true")
	}

	// Open a text tab and render one frame with minimap enabled.
	tab := &docTab{
		id:   1,
		kind: kindText,
		path: "main.go",
		st:   &editor.State{Buffer: editor.NewBuffer("package main\nfunc main() {}\n")},
	}
	tab.st.Buffer.SetLanguage(editor.LanguageFor("main.go"))
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id

	tt := ui.NewTester(w.View, 1000, 600)
	tt.Frame()
	if tab.minimap.cache.lineCount == 0 {
		t.Fatal("expected minimap cache to be populated when EditorMinimap is true")
	}

	// Toggle off via in-app View menu.
	viewEntries := w.appViewMenuEntries()
	entry, ok := findMenuEntry(viewEntries, locales.SettingEditorMinimap())
	if !ok || !entry.Checked {
		t.Fatalf("expected Minimap item in View menu to be checked: ok=%v checked=%v", ok, entry.Checked)
	}
	entry.Do()
	if w.set.EditorMinimap {
		t.Fatal("expected EditorMinimap to become false after menu toggle")
	}

	// Render frame after disabling: minimap cache must be cleared and not rebuilt.
	tt.Frame()
	if tab.minimap.cache.lineCount != 0 || tab.minimap.cache.runs != nil {
		t.Fatalf("expected minimap cache to be cleared when disabled, got lineCount=%d", tab.minimap.cache.lineCount)
	}

	// Verify native menu reflects unchecked state and toggles back on.
	nativeItems := w.nativeViewMenuItems()
	var nativeMinimap *struct{ checked bool }
	for _, it := range nativeItems {
		if it != nil && it.Label == locales.SettingEditorMinimap() {
			nativeMinimap = &struct{ checked bool }{checked: it.Checked}
			it.Click(it, nil)
			break
		}
	}
	if nativeMinimap == nil {
		t.Fatal("expected Minimap item in native View menu")
	}
	if nativeMinimap.checked {
		t.Fatal("expected native Minimap item to be unchecked when EditorMinimap is false")
	}
	if !w.set.EditorMinimap {
		t.Fatal("expected native Minimap click to toggle EditorMinimap back to true")
	}
}
