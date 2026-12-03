package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestAISettingsCategoryAndControl(t *testing.T) {
	if got := categoryOf("ai.panelSide"); got != catAI {
		t.Fatalf("categoryOf(ai.panelSide) = %v, want %v", got, catAI)
	}
	if catAI != catLSP+1 || catKeys != catAI+1 {
		t.Fatalf("settings category order: lsp=%d, ai=%d, keys=%d", catLSP, catAI, catKeys)
	}

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.openSettingsPage()
	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()

	navInfo, ok := tt.AccessByRole(ui.RoleNavigation, locales.SettingsTitle())
	if !ok {
		t.Fatal("missing settings navigation region")
	}
	var catBtnBounds ui.Rect
	var foundCat bool
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleButton && a.Name == locales.SettingsCatAI() &&
			a.Bounds.X >= navInfo.Bounds.X && a.Bounds.X+a.Bounds.W <= navInfo.Bounds.X+navInfo.Bounds.W {
			catBtnBounds = a.Bounds
			foundCat = true
			break
		}
	}
	if !foundCat {
		t.Fatalf("missing settings category button %q", locales.SettingsCatAI())
	}
	tt.ClickAt(catBtnBounds.X+catBtnBounds.W/2, catBtnBounds.Y+catBtnBounds.H/2)
	if w.page.cat != catAI {
		t.Fatalf("w.page.cat = %v, want %v", w.page.cat, catAI)
	}

	sel, ok := tt.AccessByRole(ui.RolePopUpButton, locales.SettingAIPanelSide())
	if !ok {
		t.Fatalf("missing ai.panelSide dropdown (texts=%v)", tt.Texts())
	}
	if sel.Value != aiPanelSideRight || !tt.HasText(locales.SettingAIPanelSideRight()) {
		t.Fatalf("initial ai.panelSide dropdown value = %q, want %q (%q)", sel.Value, aiPanelSideRight, locales.SettingAIPanelSideRight())
	}

	tt.ClickAt(sel.Bounds.X+sel.Bounds.W/2, sel.Bounds.Y+sel.Bounds.H/2)
	if err := tt.Click(locales.SettingAIPanelSideLeft()); err != nil {
		t.Fatalf("Click(%q): %v", locales.SettingAIPanelSideLeft(), err)
	}
	if w.set.AIPanelSide != aiPanelSideLeft || w.applied.AIPanelSide != aiPanelSideLeft {
		t.Fatalf("after selecting Left: set=%q applied=%q", w.set.AIPanelSide, w.applied.AIPanelSide)
	}
}

func TestAITogglePanelSideAndMenu(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)

	if got := w.aiPanelSide(); got != aiPanelSideRight {
		t.Fatalf("default aiPanelSide = %q, want %q", got, aiPanelSideRight)
	}
	entries := w.aiMenuEntries()
	if _, ok := findMenuEntry(entries, locales.ActionAIMoveToLeft()); !ok {
		t.Fatal("right-docked AI menu missing Move to Left")
	}
	if _, ok := findMenuEntry(entries, locales.ActionAIMoveToRight()); ok {
		t.Fatal("right-docked AI menu unexpectedly showed Move to Right")
	}

	w.run("ai.togglePanelSide")
	if w.set.AIPanelSide != aiPanelSideLeft || w.applied.AIPanelSide != aiPanelSideLeft {
		t.Fatalf("ai.togglePanelSide did not update settings to left: set=%q applied=%q", w.set.AIPanelSide, w.applied.AIPanelSide)
	}
	entries = w.aiMenuEntries()
	if _, ok := findMenuEntry(entries, locales.ActionAIMoveToRight()); !ok {
		t.Fatal("left-docked AI menu missing Move to Right")
	}
	if _, ok := findMenuEntry(entries, locales.ActionAIMoveToLeft()); ok {
		t.Fatal("left-docked AI menu unexpectedly showed Move to Left")
	}

	settingsEntry, ok := findMenuEntry(entries, locales.ActionOpenAISettings())
	if !ok || settingsEntry.Do == nil {
		t.Fatal("AI menu missing AI Settings item")
	}
	w.page.filter = "stale"
	settingsEntry.Do()
	if w.page.cat != catAI || w.page.filter != "" || w.activeTab() == nil || w.activeTab().kind != kindSettings {
		t.Fatalf("AI Settings jump: cat=%v filter=%q activeTab=%v", w.page.cat, w.page.filter, w.activeTab())
	}

	w.run("ai.togglePanelSide")
	if w.set.AIPanelSide != aiPanelSideRight {
		t.Fatalf("second ai.togglePanelSide = %q, want %q", w.set.AIPanelSide, aiPanelSideRight)
	}
}

func TestAISessionPersistence(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.aiOpen = true
	w.aiWidth = 440

	st := w.sessionState()
	if !st.AIOpen || st.AIW != 440 {
		t.Fatalf("sessionState() = open:%v w:%v, want true, 440", st.AIOpen, st.AIW)
	}
	if !hasSavedSession(session.State{AIOpen: true}) {
		t.Fatal("hasSavedSession should recognize AIOpen")
	}
	if !hasSavedSession(session.State{AIW: 360}) {
		t.Fatal("hasSavedSession should recognize AIW")
	}
	if sessionEqual(st, session.State{AIOpen: false, AIW: 440}) {
		t.Fatal("sessionEqual failed to detect AIOpen difference")
	}
	if sessionEqual(st, session.State{AIOpen: true, AIW: 360}) {
		t.Fatal("sessionEqual failed to detect AIW difference")
	}

	w2 := New(Options{SkipOnboarding: true})
	t.Cleanup(w2.shutdown)
	w2.ws = ws
	w2.restoreSession(session.State{AIOpen: true, AIW: 9999})
	if !w2.aiOpen || w2.aiWidth != theme.AIPanelMax {
		t.Fatalf("restored max clamp = open:%v w:%v, want true, %v", w2.aiOpen, w2.aiWidth, theme.AIPanelMax)
	}
	w2.restoreSession(session.State{AIOpen: true, AIW: 40})
	if !w2.aiOpen || w2.aiWidth != theme.AIPanelMin {
		t.Fatalf("restored min clamp = open:%v w:%v, want true, %v", w2.aiOpen, w2.aiWidth, theme.AIPanelMin)
	}
	w2.restoreSession(session.State{SidebarOpen: true, AIOpen: false, AIW: 0})
	if w2.aiOpen || w2.aiWidth != theme.AIPanelWidth {
		t.Fatalf("restored zero width = open:%v w:%v, want false, %v", w2.aiOpen, w2.aiWidth, theme.AIPanelWidth)
	}
}

func TestAIRailViewMenuAndDocking(t *testing.T) {
	w := newMenuTestWorkbench("darwin")
	t.Cleanup(w.shutdown)

	viewEntries := w.appViewMenuEntries()
	aiEntry, ok := findMenuEntry(viewEntries, locales.ActionViewAI())
	if !ok {
		t.Fatal("View menu missing Toggle AI Assistant")
	}
	if aiEntry.Checked || aiEntry.Shortcut != w.shortcut("view.ai").Text || aiEntry.Shortcut == "" {
		t.Fatalf("View menu AI entry = %+v, want unchecked with shortcut %q", aiEntry, w.shortcut("view.ai").Text)
	}
	nativeAI := findNativeItem(w.nativeViewMenuItems(), locales.ActionViewAI())
	if nativeAI == nil || nativeAI.Checked || nativeAI.Accelerator != w.nativeMenuAccel("view.ai") || nativeAI.Accelerator == "" {
		t.Fatalf("Native View menu AI item = %+v, want unchecked with accelerator %q", nativeAI, w.nativeMenuAccel("view.ai"))
	}

	tt := ui.NewTester(w.View, 1280, 720)
	tt.Frame()

	// Clicking the rail AI button opens the AI panel without changing left panel state.
	origView, origLeft := w.view, w.leftOpen
	if err := tt.Click(locales.ViewAI()); err != nil {
		t.Fatalf("Click rail AI: %v", err)
	}
	if !w.aiOpen || w.view != origView || w.leftOpen != origLeft {
		t.Fatalf("after rail AI click: aiOpen=%v view=%v leftOpen=%v", w.aiOpen, w.view, w.leftOpen)
	}
	if _, ok := tt.Find(locales.AiNoFolderHint()); !ok {
		t.Fatalf("missing AI no-folder hint %q", locales.AiNoFolderHint())
	}

	// Default right docking places AI panel to the right of the main editor region.
	mainInfo, okMain := tt.AccessByRole(ui.RoleMain, "")
	aiInfo, okAI := tt.AccessByRole(ui.RoleComplementary, locales.ViewAI())
	if !okMain || !okAI {
		t.Fatalf("missing regions: main=%v ai=%v", okMain, okAI)
	}
	if aiInfo.Bounds.X < mainInfo.Bounds.X+mainInfo.Bounds.W-1 {
		t.Fatalf("right-docked AI panel X=%.1f should be >= main right=%.1f", aiInfo.Bounds.X, mainInfo.Bounds.X+mainInfo.Bounds.W)
	}

	// Switching to left docking via AI More menu places AI panel between left panel and main region.
	var aiMoreBounds ui.Rect
	var foundMore bool
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleButton && a.Name == locales.ActionMore() &&
			a.Bounds.X >= aiInfo.Bounds.X && a.Bounds.X+a.Bounds.W <= aiInfo.Bounds.X+aiInfo.Bounds.W {
			aiMoreBounds = a.Bounds
			foundMore = true
			break
		}
	}
	if !foundMore {
		t.Fatal("missing AI panel More button")
	}
	tt.ClickAt(aiMoreBounds.X+aiMoreBounds.W/2, aiMoreBounds.Y+aiMoreBounds.H/2)
	if err := tt.Click(locales.ActionAIMoveToLeft()); err != nil {
		t.Fatalf("Click Move to Left: %v", err)
	}
	if w.set.AIPanelSide != aiPanelSideLeft {
		t.Fatalf("AIPanelSide = %q, want left", w.set.AIPanelSide)
	}
	mainInfo, okMain = tt.AccessByRole(ui.RoleMain, "")
	aiInfo, okAI = tt.AccessByRole(ui.RoleComplementary, locales.ViewAI())
	if !okMain || !okAI {
		t.Fatalf("missing regions after move left: main=%v ai=%v", okMain, okAI)
	}
	if aiInfo.Bounds.X+aiInfo.Bounds.W > mainInfo.Bounds.X+1 {
		t.Fatalf("left-docked AI panel right=%.1f should be <= main X=%.1f", aiInfo.Bounds.X+aiInfo.Bounds.W, mainInfo.Bounds.X)
	}

	// Closing left panel keeps AI panel next to the rail.
	w.leftOpen = false
	tt.Frame()
	aiInfo, okAI = tt.AccessByRole(ui.RoleComplementary, locales.ViewAI())
	if !okAI || aiInfo.Bounds.X > theme.RailWidth+1 {
		t.Fatalf("with left panel closed, AI panel X=%.1f should sit beside rail (%.1f)", aiInfo.Bounds.X, theme.RailWidth)
	}

	// Closing AI panel via its close button hides it.
	if err := tt.Click(locales.ActionCloseAI()); err != nil {
		t.Fatalf("Click close AI: %v", err)
	}
	if w.aiOpen {
		t.Fatal("expected AI panel closed after clicking close button")
	}

	// Max width deducts rail, left panel, structure panel, and editor min width.
	w.leftOpen = true
	w.leftWidth = theme.LeftPanelWidth
	w.structureOpen = true
	w.structureWidth = theme.StructurePanelWidth
	gotMax := w.aiPanelMaxWidth(1280)
	wantMax := float32(1280) - w.railMetrics().Width - theme.LeftPanelWidth - theme.StructurePanelWidth - theme.AIPanelEditorMin
	if gotMax != wantMax {
		t.Fatalf("aiPanelMaxWidth(1280) = %.1f, want %.1f", gotMax, wantMax)
	}
}
