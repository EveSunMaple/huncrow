package app

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestMenuFormatShortcut(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"⌘⌫", "⌘\u2009⌫"},
		{"⇧⌘P", "⇧\u2009⌘\u2009P"},
		{"⌃⌥⇧⌘⌫", "⌃\u2009⌥\u2009⇧\u2009⌘\u2009⌫"},
		{"⌘K ⌘S", "⌘\u2009K ⌘\u2009S"},
		{"⌘\u2009⌫", "⌘\u2009⌫"},
		{"Ctrl+K S", "Ctrl+K S"},
		{"Ctrl+Shift+P", "Ctrl+Shift+P"},
		{"F12", "F12"},
	}
	for _, tc := range cases {
		if got := formatMenuShortcut(tc.in); got != tc.want {
			t.Errorf("formatMenuShortcut(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestPopupMenuHoverAndKeyboardHandoff(t *testing.T) {
	w := New(Options{})
	var chosen string
	entries := []menuEntry{
		{Label: "First", Shortcut: "⌘X", Do: func() { chosen = "First" }},
		{Label: "Second", Shortcut: "⌘C", Do: func() { chosen = "Second" }},
		{Label: "Third", Shortcut: "⌘⌫", Do: func() { chosen = "Third" }},
	}

	view := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Children(func() {
			ui.Box(c).Fill()
		})
		w.contextMenuView(c, p)
	}

	tt := ui.NewTester(view, 600, 400)
	w.openContextMenu(40, 40, entries)
	tt.Frame()

	r0, ok0 := tt.Find("First")
	r1, ok1 := tt.Find("Second")
	if !ok0 || !ok1 {
		t.Fatalf("expected menu items visible, ok0=%v ok1=%v texts=%v", ok0, ok1, tt.Texts())
	}

	// Hover item 0: pointer mode highlights item 0 only.
	tt.Move(r0.X+r0.W/2, r0.Y+r0.H/2)
	if w.menu.kbNav {
		t.Fatal("pointer hover should keep kbNav false")
	}
	if w.menu.lastPtrHover != 0 || w.menu.hi != 0 {
		t.Fatalf("after hovering item 0: lastPtrHover=%d hi=%d; want 0, 0", w.menu.lastPtrHover, w.menu.hi)
	}
	if !menuItemActive(&w.menu, 0, false, false, false, true) || menuItemActive(&w.menu, 1, false, false, false, false) {
		t.Fatal("expected only item 0 active when hovering item 0")
	}

	// Move pointer from item 0 to item 1: item 0 must clear immediately with zero retention.
	tt.Move(r1.X+r1.W/2, r1.Y+r1.H/2)
	if w.menu.kbNav {
		t.Fatal("moving pointer between items should keep kbNav false")
	}
	if w.menu.lastPtrHover != 1 || w.menu.hi != 1 {
		t.Fatalf("after hovering item 1: lastPtrHover=%d hi=%d; want 1, 1", w.menu.lastPtrHover, w.menu.hi)
	}
	if menuItemActive(&w.menu, 0, false, false, false, false) {
		t.Fatal("item 0 must not remain active after pointer moved to item 1")
	}
	if !menuItemActive(&w.menu, 1, false, false, false, true) {
		t.Fatal("item 1 must be active while hovered")
	}

	// Move pointer outside the menu: zero items remain highlighted.
	tt.Move(5, 5)
	if w.menu.kbNav || w.menu.lastPtrHover != -1 || w.menu.hi != -1 {
		t.Fatalf("after pointer leave: kbNav=%v lastPtrHover=%d hi=%d; want false, -1, -1",
			w.menu.kbNav, w.menu.lastPtrHover, w.menu.hi)
	}
	for i := range entries {
		if menuItemActive(&w.menu, i, false, false, false, false) {
			t.Fatalf("item %d must not remain active after pointer leaves menu", i)
		}
	}

	// Keyboard navigation enters kbNav mode and highlights m.hi.
	tt.Key(0, ui.KeyDown)
	if !w.menu.kbNav || w.menu.hi != 0 {
		t.Fatalf("after KeyDown: kbNav=%v hi=%d; want true, 0", w.menu.kbNav, w.menu.hi)
	}
	if !menuItemActive(&w.menu, 0, false, false, false, false) || menuItemActive(&w.menu, 1, false, false, false, false) {
		t.Fatal("keyboard mode should highlight only m.hi=0")
	}

	tt.Key(0, ui.KeyDown)
	if !w.menu.kbNav || w.menu.hi != 1 {
		t.Fatalf("after second KeyDown: kbNav=%v hi=%d; want true, 1", w.menu.kbNav, w.menu.hi)
	}

	// Moving pointer onto item 0 hands off cleanly from keyboard mode to pointer mode.
	tt.Move(r0.X+r0.W/2, r0.Y+r0.H/2)
	if w.menu.kbNav || w.menu.hi != 0 || w.menu.lastPtrHover != 0 {
		t.Fatalf("after pointer handoff to item 0: kbNav=%v hi=%d lastPtrHover=%d; want false, 0, 0",
			w.menu.kbNav, w.menu.hi, w.menu.lastPtrHover)
	}

	// Pressing KeyDown while pointer still rests on item 0 switches back to keyboard mode
	// without the resting pointer stealing highlight back to item 0.
	tt.Key(0, ui.KeyDown)
	if !w.menu.kbNav || w.menu.hi != 1 {
		t.Fatalf("after KeyDown with pointer resting on item 0: kbNav=%v hi=%d; want true, 1",
			w.menu.kbNav, w.menu.hi)
	}
	if menuItemActive(&w.menu, 0, false, false, false, true) {
		t.Fatal("resting pointer on item 0 must not highlight item 0 while kbNav highlights item 1")
	}
	if !menuItemActive(&w.menu, 1, false, false, false, false) {
		t.Fatal("item 1 must be active in kbNav mode")
	}

	// Pressing Enter runs the keyboard-highlighted item and closes the menu.
	tt.Key(0, ui.KeyEnter)
	if chosen != "Second" {
		t.Fatalf("chosen = %q; want Second", chosen)
	}
	if w.menu.ctx {
		t.Fatal("menu should close after activating item with Enter")
	}
}

func TestPopupMenuSubmenuAndVirtualListHover(t *testing.T) {
	w := New(Options{})
	var subChosen string
	entries := []menuEntry{
		{
			Label: "Parent",
			Sub: []menuEntry{
				{Label: "Child A", Do: func() { subChosen = "Child A" }},
				{Label: "Child B", Do: func() { subChosen = "Child B" }},
			},
		},
		{Label: "After Parent"},
	}

	view := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Children(func() { ui.Box(c).Fill() })
		w.contextMenuView(c, p)
	}

	tt := ui.NewTester(view, 600, 400)
	w.openContextMenu(40, 40, entries)
	tt.Frame()

	rParent, ok := tt.Find("Parent")
	if !ok {
		t.Fatal("expected Parent item")
	}
	rAfter, ok := tt.Find("After Parent")
	if !ok {
		t.Fatal("expected After Parent item")
	}

	// Hovering Parent opens its submenu; moving to Child B highlights only Child B.
	tt.Move(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	if w.menu.subIdx != 0 || !tt.HasText("Child A") || !tt.HasText("Child B") {
		t.Fatalf("hovering Parent should open submenu, subIdx=%d texts=%v", w.menu.subIdx, tt.Texts())
	}
	rChildB, ok := tt.Find("Child B")
	if !ok {
		t.Fatal("expected Child B in open submenu")
	}
	tt.Move(rChildB.X+rChildB.W/2, rChildB.Y+rChildB.H/2)
	if !w.menu.inSub || w.menu.lastSubPtrHover != 1 {
		t.Fatalf("hovering Child B: inSub=%v lastSubPtrHover=%d; want true, 1", w.menu.inSub, w.menu.lastSubPtrHover)
	}

	// Moving to sibling After Parent closes the submenu and clears parent highlight.
	tt.Move(rAfter.X+rAfter.W/2, rAfter.Y+rAfter.H/2)
	if w.menu.subIdx != -1 || w.menu.inSub || tt.HasText("Child A") {
		t.Fatalf("hovering sibling should close submenu, subIdx=%d inSub=%v", w.menu.subIdx, w.menu.inSub)
	}
	if menuItemActive(&w.menu, 0, false, true, false, false) {
		t.Fatal("Parent must not remain active after moving to sibling After Parent")
	}

	// Re-open submenu and click Child B.
	tt.Move(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	if err := tt.Click("Child B"); err != nil {
		t.Fatalf("Click(Child B): %v", err)
	}
	if subChosen != "Child B" || w.menu.ctx {
		t.Fatalf("subChosen=%q ctx=%v; want Child B, false", subChosen, w.menu.ctx)
	}

	// Searchable virtualized menu: filtering enters kbNav on first match; pointer leave clears hover.
	query := ""
	virtEntries := func() []menuEntry {
		return []menuEntry{
			{Search: &query, Label: "Filter…"},
			{Label: "Alpha"},
			{Label: "Beta"},
			{Label: "Gamma"},
		}
	}
	virtView := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		btn := ui.ButtonBase(c.Key("virt-trigger")).Size(80, 24).Label("Open")
		w.popupMenu(c, p, btn, popupMenuOptions{
			ID:        "virt-test",
			MaxHeight: theme.MenuMaxHeight,
		}, virtEntries)
	}
	vt := ui.NewTester(virtView, 600, 400)
	if err := vt.Click("Open"); err != nil {
		t.Fatalf("Click(Open): %v", err)
	}
	rAlpha, okA := vt.Find("Alpha")
	rBeta, okB := vt.Find("Beta")
	if !okA || !okB {
		t.Fatalf("expected Alpha and Beta in virtual list, okA=%v okB=%v", okA, okB)
	}
	vt.Move(rAlpha.X+rAlpha.W/2, rAlpha.Y+rAlpha.H/2)
	if w.menu.lastPtrHover != 0 {
		t.Fatalf("virtual list hover Alpha: lastPtrHover=%d; want 0", w.menu.lastPtrHover)
	}
	vt.Move(rBeta.X+rBeta.W/2, rBeta.Y+rBeta.H/2)
	if w.menu.lastPtrHover != 1 || menuItemActive(&w.menu, 0, false, false, false, false) {
		t.Fatalf("virtual list hover Beta: lastPtrHover=%d; want 1 and Alpha cleared", w.menu.lastPtrHover)
	}
	vt.Move(550, 350)
	if w.menu.lastPtrHover != -1 || w.menu.hi != -1 {
		t.Fatalf("virtual list pointer leave: lastPtrHover=%d hi=%d; want -1, -1", w.menu.lastPtrHover, w.menu.hi)
	}

	// Large virtualized list (> menuVirtualListThreshold) filters down cleanly and back up.
	manyQuery := ""
	manyEntries := func() []menuEntry {
		out := []menuEntry{{Search: &manyQuery, Label: "Search…"}}
		for i := range 40 {
			out = append(out, menuEntry{
				Key:   "item-" + strconv.Itoa(i),
				Label: "Option " + strconv.Itoa(i),
			})
		}
		return out
	}
	manyView := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		btn := ui.ButtonBase(c.Key("many-trigger")).Size(80, 24).Label("Open Many")
		w.popupMenu(c, p, btn, popupMenuOptions{
			ID:        "many-test",
			MaxHeight: theme.MenuMaxHeight,
		}, manyEntries)
	}
	mt := ui.NewTester(manyView, 600, 400)
	if err := mt.Click("Open Many"); err != nil {
		t.Fatalf("Click(Open Many): %v", err)
	}
	if !mt.HasText("Option 0") {
		t.Fatalf("expected Option 0 in virtualized menu, texts=%v", mt.Texts())
	}
	mt.Type("39")
	if !mt.HasText("Option 39") || mt.HasText("Option 0") || w.menu.scrollState.MaxY != 0 {
		t.Fatalf("filtered menu should fit without overflow: texts=%v maxY=%v", mt.Texts(), w.menu.scrollState.MaxY)
	}
}

func TestPopupMenuDynamicAsyncRemeasure(t *testing.T) {
	w := New(Options{})
	loading := true
	settingsClicked := false
	view := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Children(func() {
			btn := ui.ButtonBase(c.Key("dyn-trigger")).Size(80, 24).Label("Open Shells")
			w.popupMenu(c, p, btn, popupMenuOptions{
				ID:        "dyn-test",
				At:        ui.AnchorBottomStart,
				Self:      ui.AnchorTopStart,
				MarginTop: theme.Space4,
				MaxHeight: theme.MenuMaxHeight,
			}, func() []menuEntry {
				if loading {
					return []menuEntry{
						{Key: "loading", Label: "Detecting…", Disabled: true},
						{Sep: true},
						{Key: "settings", Label: "Settings", Do: func() { settingsClicked = true }},
					}
				}
				return []menuEntry{
					{Key: "zsh", Label: "zsh", Subtitle: "/bin/zsh"},
					{Key: "bash", Label: "bash", Subtitle: "/bin/bash"},
					{Key: "sh", Label: "sh", Subtitle: "/bin/sh"},
					{Sep: true},
					{Key: "settings", Label: "Settings", Do: func() { settingsClicked = true }},
				}
			})
		})
	}

	tt := ui.NewTester(view, 800, 600)
	if err := tt.Click("Open Shells"); err != nil {
		t.Fatalf("Click(Open Shells): %v", err)
	}
	if !tt.HasText("Detecting…") || !tt.HasText("Settings") {
		t.Fatalf("initial loading menu incomplete: texts=%v", tt.Texts())
	}

	// Simulate async resolution replacing single-line loading row with taller Subtitle rows.
	loading = false
	tt.Frame()
	if tt.HasText("Detecting…") || !tt.HasText("zsh") || !tt.HasText("Settings") {
		t.Fatalf("updated menu missing expected items: texts=%v", tt.Texts())
	}
	if w.menu.scrollState.MaxY != 0 {
		t.Fatalf("menu should expand to fit 5 rows under MaxHeight without clipping, got MaxY=%v", w.menu.scrollState.MaxY)
	}
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("Click(Settings) after growth failed (likely clipped): %v", err)
	}
	if !settingsClicked || w.menu.id != "" {
		t.Fatalf("settings action did not trigger cleanly: clicked=%v menu=%q", settingsClicked, w.menu.id)
	}
}

func TestEditorContextMenuRightClickAndCommands(t *testing.T) {
	w := New(Options{})
	w.goos = "darwin"
	w.leftOpen = false

	buf := editor.NewBuffer("hello world")
	tab := &docTab{
		id:       1,
		path:     "/tmp/demo.go",
		kind:     kindText,
		enc:      document.UTF8,
		eol:      document.LF,
		savedEnc: document.UTF8,
		savedEOL: document.LF,
	}
	tab.st = &editor.State{
		Buffer:  buf,
		OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) },
		Label:   "demo.go",
	}
	w.tabs = []*docTab{tab}
	w.active = tab.id

	tt := ui.NewTester(w.View, 900, 600)
	if tab.editorBounds.W <= 0 || tab.editorBounds.H <= 0 {
		t.Fatalf("expected non-zero committed editorBounds, got %+v", tab.editorBounds)
	}

	clickX := tab.editorBounds.X + 40
	clickY := tab.editorBounds.Y + 30

	// Right-click opens custom context menu and suppresses MyGo's native menu.
	tt.RightClickAt(clickX, clickY)
	if !w.menu.ctx {
		t.Fatal("right-clicking editor should open custom context menu")
	}
	if native := tt.Menu(); native != nil {
		t.Fatalf("native context menu should be suppressed, got %v", native)
	}
	if !tt.HasText(editorMenuSelectAll()) || !tt.HasText(editorMenuTransform()) {
		t.Fatalf("custom editor menu missing expected items, texts=%v", tt.Texts())
	}

	// Invoking Select All executes on t.st and closes the menu.
	if err := tt.Click(editorMenuSelectAll()); err != nil {
		t.Fatalf("Click(%q): %v", editorMenuSelectAll(), err)
	}
	if w.menu.ctx {
		t.Fatal("menu should close after clicking Select All")
	}
	if got := tab.st.SelectedText(); got != "hello world" {
		t.Fatalf("SelectedText() = %q; want %q", got, "hello world")
	}

	// Right-click again, open Transform submenu, and invoke Uppercase.
	tt.RightClickAt(clickX, clickY)
	if !w.menu.ctx {
		t.Fatal("second right-click should open custom context menu")
	}
	transformRect, ok := tt.Find(editorMenuTransform())
	if !ok {
		t.Fatal("expected Transform submenu trigger in editor context menu")
	}
	tt.Move(transformRect.X+transformRect.W/2, transformRect.Y+transformRect.H/2)
	if !tt.HasText(editorMenuUppercase()) {
		t.Fatalf("hovering Transform should open submenu with Uppercase, texts=%v", tt.Texts())
	}
	if err := tt.Click(editorMenuUppercase()); err != nil {
		t.Fatalf("Click(%q): %v", editorMenuUppercase(), err)
	}
	if got := tab.st.Buffer.String(); got != "HELLO WORLD" {
		t.Fatalf("Buffer after Uppercase = %q; want %q", got, "HELLO WORLD")
	}

	// macOS Ctrl+click also opens the custom menu without triggering native menu.
	tt.ClickAtWith(ui.Ctrl, clickX, clickY)
	if !w.menu.ctx || tt.Menu() != nil {
		t.Fatalf("Ctrl+click on darwin should open custom menu only, ctx=%v native=%v", w.menu.ctx, tt.Menu())
	}
	tt.Key(0, ui.KeyEscape)
	if w.menu.ctx {
		t.Fatal("Escape should close custom context menu")
	}

	// Focus editor and press Shift+F10 to open the custom context menu via keyboard.
	tt.ClickAt(clickX, clickY)
	tt.Key(ui.Shift, ui.KeyF10)
	if !w.menu.ctx || tt.Menu() != nil {
		t.Fatalf("Shift+F10 in editor should open custom menu only, ctx=%v native=%v", w.menu.ctx, tt.Menu())
	}
}

func TestEditorContextMenuEntriesConditions(t *testing.T) {
	w := New(Options{})
	w.goos = "darwin"
	tab := makeEditorTab(1, "/tmp/sample.go", "alpha\nbeta\n")
	tab.st.OnDefinition = func(int) {}

	findEntry := func(entries []menuEntry, label string) (menuEntry, bool) {
		for _, e := range entries {
			if e.Label == label {
				return e, true
			}
		}
		return menuEntry{}, false
	}

	entries := w.editorContextMenuEntries(tab)
	if e, ok := findEntry(entries, locales.ActionEditorDefinition()); !ok || e.Shortcut == "" {
		t.Fatalf("expected Go to Definition entry when OnDefinition is set, got %+v", entries)
	}
	selMenu, ok := findEntry(entries, editorMenuSelection())
	if !ok {
		t.Fatal("missing Selection submenu")
	}
	splitLines, ok := findEntry(selMenu.Sub, editorMenuSplitIntoLines())
	if !ok || !splitLines.Disabled {
		t.Fatalf("Split Into Lines should be disabled when selection is empty, got %+v", splitLines)
	}

	// Non-empty selection enables Split Into Lines.
	tab.st.Select(0, 5)
	entries = w.editorContextMenuEntries(tab)
	selMenu, _ = findEntry(entries, editorMenuSelection())
	splitLines, _ = findEntry(selMenu.Sub, editorMenuSplitIntoLines())
	if splitLines.Disabled {
		t.Fatal("Split Into Lines should be enabled when selection is non-empty")
	}

	// Read-only disables Cut/Paste and omits Toggle Comment and Transform.
	tab.st.ReadOnly = true
	entries = w.editorContextMenuEntries(tab)
	cut, ok := findEntry(entries, editorMenuCut())
	if !ok || !cut.Disabled {
		t.Fatalf("Cut should be disabled when ReadOnly, got %+v", cut)
	}
	paste, ok := findEntry(entries, editorMenuPaste())
	if !ok || !paste.Disabled {
		t.Fatalf("Paste should be disabled when ReadOnly, got %+v", paste)
	}
	if _, ok := findEntry(entries, editorMenuToggleComment()); ok {
		t.Fatal("Toggle Comment should be omitted when ReadOnly")
	}
	if _, ok := findEntry(entries, editorMenuTransform()); ok {
		t.Fatal("Transform submenu should be omitted when ReadOnly")
	}

	// File items and Split Right are present for tabs with a file path.
	if _, ok := findEntry(entries, editorMenuSplitRight()); !ok {
		t.Fatal("missing Split Right entry")
	}
	if _, ok := findEntry(entries, locales.ActionCopyPath()); !ok {
		t.Fatal("missing Copy Path entry")
	}
}

func TestPopupMenuVirtualListClickAndSameFrameSwitch(t *testing.T) {
	w := New(Options{})
	var chosen string
	manyEntries := func() []menuEntry {
		out := make([]menuEntry, 0, menuVirtualListThreshold+8)
		for i := range menuVirtualListThreshold + 8 {
			label := "Option " + strconv.Itoa(i)
			out = append(out, menuEntry{
				Key:   "item-" + strconv.Itoa(i),
				Label: label,
				Do:    func() { chosen = label },
			})
		}
		return out
	}
	otherEntries := func() []menuEntry {
		return []menuEntry{{Key: "other", Label: "Other Action", Do: func() { chosen = "Other Action" }}}
	}

	view := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Row(c).Gap(theme.Space8).Padding(theme.Space8).Children(func() {
			btnA := ui.ButtonBase(c.Key("trigger-a")).Size(90, 24).Label("Menu A")
			w.popupMenu(c, p, btnA, popupMenuOptions{
				ID:        "menu-a",
				MaxHeight: theme.MenuMaxHeight,
			}, manyEntries)

			btnB := ui.ButtonBase(c.Key("trigger-b")).Size(90, 24).Label("Menu B")
			w.popupMenu(c, p, btnB, popupMenuOptions{
				ID:        "menu-b",
				MaxHeight: theme.MenuMaxHeight,
			}, otherEntries)
		})
	}

	tt := ui.NewTester(view, 600, 400)
	if err := tt.Click("Menu A"); err != nil {
		t.Fatalf("Click(Menu A): %v", err)
	}
	if w.menu.id != "menu-a" || !tt.HasText("Option 0") {
		t.Fatalf("expected virtualized Menu A open with Option 0, menu.id=%q texts=%v", w.menu.id, tt.Texts())
	}

	// Clicking the first item of a >32-item virtualized menu must close cleanly
	// without resetting listState mid-buildList.
	if err := tt.Click("Option 0"); err != nil {
		t.Fatalf("Click(Option 0): %v", err)
	}
	if chosen != "Option 0" || w.menu.id != "" {
		t.Fatalf("after clicking virtualized item: chosen=%q menu.id=%q; want Option 0, empty", chosen, w.menu.id)
	}

	// Same-frame coalesced switch: Menu A stays open in the exact pass Menu B receives Click.
	if err := tt.Click("Menu A"); err != nil {
		t.Fatalf("re-open Menu A: %v", err)
	}
	rB, ok := tt.AccessByRole(ui.RoleButton, "Menu B")
	if !ok {
		t.Fatal("missing Menu B button")
	}
	bx, by := rB.Bounds.X+rB.Bounds.W/2, rB.Bounds.Y+rB.Bounds.H/2
	tt.Press(bx, by)
	w.openAnchoredMenu("menu-a", nil)
	tt.Release(bx, by)
	if w.menu.id != "menu-b" || !tt.HasText("Other Action") {
		t.Fatalf("same-frame switch to Menu B failed: menu.id=%q texts=%v", w.menu.id, tt.Texts())
	}
}

func TestPopupMenuSameFrameRowClickAndEnterRunsOnce(t *testing.T) {
	w := New(Options{})
	runs := 0
	keepOpenRuns := 0
	var activeEntries []menuEntry
	var enterBeforeActions bool
	var reopenBeforeActions bool

	view := func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Padding(theme.Space8).Children(func() {
			btn := ui.ButtonBase(c.Key("shell-trigger")).Size(100, 24).Label("Open Shell")
			w.popupMenu(c, p, btn, popupMenuOptions{
				ID:        "shell-menu",
				MaxHeight: theme.MenuMaxHeight,
			}, func() []menuEntry {
				return activeEntries
			})
		})
		if enterBeforeActions && w.menu.id == "shell-menu" && w.menu.hi >= 0 {
			enterBeforeActions = false
			// Mirrors handleMenuKeys processing Enter in the same build pass
			// after row.OnClick was registered and before runActions runs.
			w.activateHighlightedMenuItem(c, activeEntries, nil)
		}
		if reopenBeforeActions && w.menu.id == "shell-menu" {
			reopenBeforeActions = false
			w.openAnchoredMenu("shell-menu", nil)
		}
	}

	activeEntries = []menuEntry{
		{Key: "zsh", Label: "Launch zsh", Do: func() { runs++ }},
		{Key: "pin", Label: "Toggle Pin", KeepOpen: true, Do: func() { keepOpenRuns++ }},
	}

	tt := ui.NewTester(view, 600, 400)
	if err := tt.Click("Open Shell"); err != nil {
		t.Fatalf("Click(Open Shell): %v", err)
	}
	rLaunch, ok := tt.Find("Launch zsh")
	if !ok {
		t.Fatalf("missing Launch zsh item, texts=%v", tt.Texts())
	}
	lx, ly := rLaunch.X+rLaunch.W/2, rLaunch.Y+rLaunch.H/2

	// 1. Coalesced mouse release + Enter in the same build pass must execute Do only once.
	tt.Move(lx, ly)
	tt.Press(lx, ly)
	enterBeforeActions = true
	tt.Release(lx, ly)
	if runs != 1 || w.menu.id != "" {
		t.Fatalf("same-frame click+Enter on normal item: runs=%d menu.id=%q; want 1, empty", runs, w.menu.id)
	}

	// 2. Reopening the same menu ID before runActions invalidates the stale row OnClick via openGen.
	if err := tt.Click("Open Shell"); err != nil {
		t.Fatalf("re-open Shell menu: %v", err)
	}
	rLaunch, ok = tt.Find("Launch zsh")
	if !ok {
		t.Fatal("missing Launch zsh on reopen")
	}
	lx, ly = rLaunch.X+rLaunch.W/2, rLaunch.Y+rLaunch.H/2
	tt.Move(lx, ly)
	tt.Press(lx, ly)
	reopenBeforeActions = true
	tt.Release(lx, ly)
	if runs != 1 || w.menu.id != "shell-menu" {
		t.Fatalf("stale OnClick after same-ID reopen: runs=%d menu.id=%q; want 1, shell-menu", runs, w.menu.id)
	}

	// 3. Coalesced mouse release + Enter on a KeepOpen item also executes only once,
	//    and subsequent normal clicks still work on later frames.
	rPin, ok := tt.Find("Toggle Pin")
	if !ok {
		t.Fatal("missing Toggle Pin item")
	}
	px, py := rPin.X+rPin.W/2, rPin.Y+rPin.H/2
	tt.Move(px, py)
	tt.Press(px, py)
	enterBeforeActions = true
	tt.Release(px, py)
	if keepOpenRuns != 1 || w.menu.id != "shell-menu" {
		t.Fatalf("same-frame click+Enter on KeepOpen item: runs=%d menu.id=%q; want 1, shell-menu", keepOpenRuns, w.menu.id)
	}
	if err := tt.Click("Toggle Pin"); err != nil {
		t.Fatalf("subsequent Click(Toggle Pin): %v", err)
	}
	if keepOpenRuns != 2 {
		t.Fatalf("subsequent click on KeepOpen item: keepOpenRuns=%d; want 2", keepOpenRuns)
	}

	// 4. Holding mouse down on row, pressing Enter, then releasing executes only once.
	tt.Move(lx, ly)
	tt.Press(lx, ly)
	tt.Key(0, ui.KeyEnter)
	tt.Release(lx, ly)
	if runs != 2 || w.menu.id != "" {
		t.Fatalf("press + Enter + release: runs=%d menu.id=%q; want 2, empty", runs, w.menu.id)
	}
}

func TestSplitSettingsAndSnippetsRightPaneMenuAnchor(t *testing.T) {
	t.Run("SettingsFontFamilyRightSplit", func(t *testing.T) {
		w := New(Options{UserData: t.TempDir(), SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		w.fontsLoaded = true
		w.fonts = []ui.FontFamily{
			{Name: "JetBrains Mono", Monospaced: true},
		}

		w.openSettingsPage()
		w.page.cat = catEditor
		tt := ui.NewTester(w.View, 1400, 800)
		leftTab := w.activeTab()
		w.splitTab(leftTab.id)
		rightTab := w.activeTabIn(1)
		if leftTab == nil || rightTab == nil || leftTab.id == rightTab.id {
			t.Fatalf("expected distinct split settings tabs, got left=%v right=%v", leftTab, rightTab)
		}
		tt.Frame()
		label := settingName("editor.fontFamily")
		var triggers []ui.AccessInfo
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleButton && a.Name == label {
				triggers = append(triggers, a)
			}
		}
		if len(triggers) != 2 {
			t.Fatalf("expected 2 font family triggers in split settings, got %d", len(triggers))
		}
		leftBtn, rightBtn := triggers[0], triggers[1]
		if leftBtn.Bounds.X > rightBtn.Bounds.X {
			leftBtn, rightBtn = rightBtn, leftBtn
		}
		if rightBtn.Bounds.X <= leftBtn.Bounds.X+100 {
			t.Fatalf("expected right trigger strictly to the right of left trigger: left=%+v right=%+v", leftBtn.Bounds, rightBtn.Bounds)
		}

		// Click the right-pane trigger: menu must belong to rightTab, anchor at rightBtn, and stop requesting frames.
		tt.ClickAt(rightBtn.Bounds.X+rightBtn.Bounds.W/2, rightBtn.Bounds.Y+rightBtn.Bounds.H/2)
		wantID := "settings-font-family-" + strconv.Itoa(rightTab.id)
		if w.menu.id != wantID {
			t.Fatalf("menu.id = %q, want %q", w.menu.id, wantID)
		}
		if !tt.HasText("JetBrains Mono") {
			t.Fatalf("expected font menu open with JetBrains Mono, texts=%v", tt.Texts())
		}
		if tt.FramePending() {
			t.Fatal("right-pane split settings menu must settle without continuously requesting redraws")
		}
		var menuBounds ui.Rect
		foundMenu := false
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleMenu {
				menuBounds = a.Bounds
				foundMenu = true
				break
			}
		}
		if !foundMenu {
			t.Fatal("expected open popup menu with RoleMenu")
		}
		rightEdgeDiff := (menuBounds.X + menuBounds.W) - (rightBtn.Bounds.X + rightBtn.Bounds.W)
		if rightEdgeDiff < 0 {
			rightEdgeDiff = -rightEdgeDiff
		}
		if menuBounds.X < leftBtn.Bounds.X+leftBtn.Bounds.W || rightEdgeDiff > 8 {
			t.Fatalf("menu anchored at wrong position: menu=%+v leftBtn=%+v rightBtn=%+v", menuBounds, leftBtn.Bounds, rightBtn.Bounds)
		}
	})

	t.Run("SnippetsLangFilterRightSplit", func(t *testing.T) {
		w := New(Options{UserData: t.TempDir(), SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		w.reloadSnippets()
		w.openSnippetsPage()
		leftTab := w.activeTab()
		w.splitTab(leftTab.id)
		rightTab := w.activeTabIn(1)
		if leftTab == nil || rightTab == nil || leftTab.id == rightTab.id {
			t.Fatalf("expected distinct split snippets tabs, got left=%v right=%v", leftTab, rightTab)
		}

		tt := ui.NewTester(w.View, 1400, 800)
		label := locales.SnippetsLangFilterAccessible()
		var triggers []ui.AccessInfo
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleButton && a.Name == label {
				triggers = append(triggers, a)
			}
		}
		if len(triggers) != 2 {
			t.Fatalf("expected 2 snippet language filter triggers in split view, got %d", len(triggers))
		}
		leftBtn, rightBtn := triggers[0], triggers[1]
		if leftBtn.Bounds.X > rightBtn.Bounds.X {
			leftBtn, rightBtn = rightBtn, leftBtn
		}

		tt.ClickAt(rightBtn.Bounds.X+rightBtn.Bounds.W/2, rightBtn.Bounds.Y+rightBtn.Bounds.H/2)
		wantID := "snippets-lang-filter-" + strconv.Itoa(rightTab.id)
		if w.menu.id != wantID {
			t.Fatalf("menu.id = %q, want %q", w.menu.id, wantID)
		}
		if tt.FramePending() {
			t.Fatal("right-pane split snippets menu must settle without continuously requesting redraws")
		}
		var menuBounds ui.Rect
		foundMenu := false
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleMenu {
				menuBounds = a.Bounds
				foundMenu = true
				break
			}
		}
		if !foundMenu {
			t.Fatal("expected open snippet language menu with RoleMenu")
		}
		leftEdgeDiff := menuBounds.X - rightBtn.Bounds.X
		if leftEdgeDiff < 0 {
			leftEdgeDiff = -leftEdgeDiff
		}
		if menuBounds.X < leftBtn.Bounds.X+leftBtn.Bounds.W || leftEdgeDiff > 8 {
			t.Fatalf("snippets menu anchored at wrong position: menu=%+v leftBtn=%+v rightBtn=%+v", menuBounds, leftBtn.Bounds, rightBtn.Bounds)
		}
	})
}
