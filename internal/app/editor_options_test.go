package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/textcol"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vim"
)

func makeColumnTestWorkbench(text string, mode string) (*Workbench, *docTab) {
	w := New(Options{})
	w.set.EditorSelectionMode = mode
	w.set.EditorWordWrap = false
	w.wrap = false
	w.set.EditorTabSize = 4
	w.set.EditorInsertSpaces = true
	w.set.EditorLineNumbers = true

	buf := editor.NewBuffer(text)
	tab := &docTab{
		id:       1,
		path:     "/tmp/sample.txt",
		kind:     kindText,
		enc:      document.UTF8,
		eol:      document.LF,
		savedEnc: document.UTF8,
		savedEOL: document.LF,
	}
	tab.st = &editor.State{
		Buffer:  buf,
		OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) },
		Label:   tab.name(),
	}
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id
	return w, tab
}

func TestEditorOptionsConfigure(t *testing.T) {
	w, tab := makeColumnTestWorkbench("hello world\n", "line")

	// Verify defaults map cleanly.
	w.set = settings.Defaults()
	w.wrap = w.set.EditorWordWrap
	w.configure(tab, &theme.Light)
	if tab.st.SoftWrap != false {
		t.Fatalf("default SoftWrap = %v; want false", tab.st.SoftWrap)
	}
	if tab.st.WrapColumn != 0 {
		t.Fatalf("default WrapColumn = %d; want 0", tab.st.WrapColumn)
	}
	if tab.st.Whitespace != editor.WhitespaceSelection {
		t.Fatalf("default Whitespace = %v; want WhitespaceSelection", tab.st.Whitespace)
	}
	if tab.st.CursorShape != editor.CursorBar {
		t.Fatalf("default CursorShape = %v; want CursorBar", tab.st.CursorShape)
	}
	if tab.st.NoIndentGuides != false {
		t.Fatalf("default NoIndentGuides = %v; want false", tab.st.NoIndentGuides)
	}
	if tab.st.NoScrollPastEnd != false {
		t.Fatalf("default NoScrollPastEnd = %v; want false", tab.st.NoScrollPastEnd)
	}

	// Verify all whitespace modes.
	wsCases := []struct {
		setting string
		want    editor.Whitespace
	}{
		{"selection", editor.WhitespaceSelection},
		{"none", editor.WhitespaceNone},
		{"all", editor.WhitespaceAll},
		{"trailing", editor.WhitespaceTrailing},
		{"boundary", editor.WhitespaceBoundary},
		{"unknown", editor.WhitespaceSelection},
	}
	for _, tc := range wsCases {
		w.set.EditorRenderWhitespace = tc.setting
		w.configure(tab, &theme.Dark)
		if tab.st.Whitespace != tc.want {
			t.Errorf("EditorRenderWhitespace=%q -> %v; want %v", tc.setting, tab.st.Whitespace, tc.want)
		}
	}

	// Verify all cursor shapes.
	csCases := []struct {
		setting string
		want    editor.CursorShape
	}{
		{"bar", editor.CursorBar},
		{"block", editor.CursorBlock},
		{"underline", editor.CursorUnderline},
		{"unknown", editor.CursorBar},
	}
	for _, tc := range csCases {
		w.set.EditorCursorShape = tc.setting
		w.configure(tab, &theme.Light)
		if tab.st.CursorShape != tc.want {
			t.Errorf("EditorCursorShape=%q -> %v; want %v", tc.setting, tab.st.CursorShape, tc.want)
		}
	}

	// Verify wrap, wrap column, indent guides, scroll past end, and column-mode state reset.
	w.set.EditorWordWrap = true
	w.wrap = true
	w.set.EditorWordWrapColumn = 80
	w.set.EditorIndentGuides = false
	w.set.EditorScrollPastEnd = false
	w.set.EditorSelectionMode = "column"
	tab.colSel.active = true
	w.configure(tab, &theme.Dark)

	if !tab.st.SoftWrap || tab.st.WrapColumn != 80 {
		t.Fatalf("SoftWrap=%v WrapColumn=%d; want true, 80", tab.st.SoftWrap, tab.st.WrapColumn)
	}
	if !tab.st.NoIndentGuides {
		t.Fatalf("NoIndentGuides = false; want true when EditorIndentGuides=false")
	}
	if !tab.st.NoScrollPastEnd {
		t.Fatalf("NoScrollPastEnd = false; want true when EditorScrollPastEnd=false")
	}
	if !tab.colSel.active {
		t.Fatalf("colSel.active should stay true while EditorSelectionMode=column")
	}

	// Switching selection mode back to "line" resets colSel state.
	w.set.EditorSelectionMode = "line"
	w.configure(tab, &theme.Dark)
	if tab.colSel.active {
		t.Fatalf("colSel.active should be cleared when EditorSelectionMode=line")
	}
}

func TestColumnSelectionKeyboard(t *testing.T) {
	text := "abcdef\n123456\nxyzuvw\n"
	w, tab := makeColumnTestWorkbench(text, "column")
	tt := ui.NewTester(w.View, 900, 600)

	// Focus editor and place caret at (0, 1).
	tt.ClickAt(tab.editorBounds.X+120, tab.editorBounds.Y+20)
	tab.st.GoTo(editor.Pos{Line: 0, Col: 1})
	tt.Frame()

	// Shift+Down -> vertical carets at col 1 on lines 0 and 1.
	tt.Key(ui.Shift, ui.KeyDown)
	sels := tab.st.Selections()
	if len(sels) != 2 {
		t.Fatalf("after Shift+Down: len(sels) = %d; want 2", len(sels))
	}
	if !sels[0].Empty() || !sels[1].Empty() {
		t.Fatalf("expected vertical empty carets, got %+v", sels)
	}

	// Shift+Right twice -> selects col 1..3 ("bc" and "23").
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Key(ui.Shift, ui.KeyRight)
	if got := tab.st.SelectedText(); got != "bc\n23" {
		t.Fatalf("after Shift+Right x2: SelectedText = %q; want %q", got, "bc\n23")
	}

	// Shift+Down -> extends to line 2 ("bc", "23", "yz").
	tt.Key(ui.Shift, ui.KeyDown)
	if got := tab.st.SelectedText(); got != "bc\n23\nyz" {
		t.Fatalf("after Shift+Down: SelectedText = %q; want %q", got, "bc\n23\nyz")
	}

	// Shift+Up -> contracts back to lines 0..1 ("bc", "23").
	tt.Key(ui.Shift, ui.KeyUp)
	if got := tab.st.SelectedText(); got != "bc\n23" {
		t.Fatalf("after Shift+Up: SelectedText = %q; want %q", got, "bc\n23")
	}

	// Escape resets column selection tracking cleanly.
	tt.Key(0, ui.KeyEscape)
	if tab.colSel.active {
		t.Fatalf("Escape should clear colSel.active")
	}

	// Typing into a zero-width vertical column selection edits every selected line.
	tab.st.GoTo(editor.Pos{Line: 0, Col: 0})
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Type("> ")
	if got := tab.st.Buffer.String(); got != "> abcdef\n> 123456\n> xyzuvw\n" {
		t.Fatalf("typing into column carets gave %q", got)
	}
	if tab.colSel.active {
		t.Fatalf("typing should clear colSel.active")
	}

	// Virtual column width is preserved when stepping Shift+Down across a short line.
	tab.st.Buffer.Reset("0123456789\na\nABCDEFGHIJ\n")
	tab.st.GoTo(editor.Pos{Line: 0, Col: 3})
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Key(ui.Shift, ui.KeyDown)
	if got := tab.st.SelectedText(); got != "34\nDE" {
		t.Fatalf("Shift+Down across short line: SelectedText = %q; want %q", got, "34\nDE")
	}

	// Switch to line mode and verify Shift+Down produces a single linear selection.
	tab.st.Buffer.Reset(text)
	w.set.EditorSelectionMode = "line"
	tab.st.GoTo(editor.Pos{Line: 0, Col: 1})
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyDown)
	sels = tab.st.Selections()
	if len(sels) != 1 {
		t.Fatalf("line mode Shift+Down: len(sels) = %d; want 1", len(sels))
	}
	if got := tab.st.SelectedText(); got != "bcdef\n1" {
		t.Fatalf("line mode Shift+Down: SelectedText = %q; want %q", got, "bcdef\n1")
	}
}

func TestColumnSelectionMouseDrag(t *testing.T) {
	lines := []string{
		"alpha_0123456789",
		"bravo_0123456789",
		"charl_0123456789",
		"delta_0123456789",
	}
	text := strings.Join(lines, "\n") + "\n"
	w, tab := makeColumnTestWorkbench(text, "column")
	tt := ui.NewTester(w.View, 900, 600)

	b := tab.editorBounds
	if b.W <= 0 || b.H <= 0 {
		t.Fatalf("expected non-empty editorBounds, got %+v", b)
	}

	// Drag diagonally across lines 0..2 inside the text region (past the gutter),
	// moving through an intermediate point to verify live multi-step updates.
	startX := b.X + 80
	startY := b.Y + 10
	midX := b.X + 100
	midY := b.Y + 30
	endX := b.X + 120
	endY := b.Y + 50

	tt.Press(startX, startY)
	tt.Move(midX, midY)
	tt.Move(endX, endY)
	tt.Release(endX, endY)

	sels := tab.st.Selections()
	if len(sels) < 2 {
		t.Fatalf("column mode mouse drag produced %d selections; want >= 2 (rectangular block)", len(sels))
	}
	// Every selection must stay on a single line and share the same column span.
	firstA := tab.st.Buffer.Pos(sels[0].Start())
	firstE := tab.st.Buffer.Pos(sels[0].End())
	for i, s := range sels {
		pa := tab.st.Buffer.Pos(s.Start())
		pe := tab.st.Buffer.Pos(s.End())
		if pa.Line != pe.Line {
			t.Errorf("sel[%d] crossed lines: %+v -> %+v", i, pa, pe)
		}
		if pa.Col != firstA.Col || pe.Col != firstE.Col {
			t.Errorf("sel[%d] cols [%d..%d] differ from first [%d..%d]", i, pa.Col, pe.Col, firstA.Col, firstE.Col)
		}
	}

	// After releasing the mouse drag, Shift+Down should extend the rectangular block by one more line.
	beforeCount := len(sels)
	tt.Key(ui.Shift, ui.KeyDown)
	if after := len(tab.st.Selections()); after != beforeCount+1 {
		t.Fatalf("Shift+Down after mouse column drag: len(sels) = %d; want %d", after, beforeCount+1)
	}

	// Verify line mode mouse drag produces a single normal linear selection.
	w.set.EditorSelectionMode = "line"
	tt.Frame()
	tt.Press(startX, startY)
	tt.Move(endX, endY)
	tt.Release(endX, endY)
	lineSels := tab.st.Selections()
	if len(lineSels) != 1 {
		t.Fatalf("line mode mouse drag produced %d selections; want 1", len(lineSels))
	}
	if !strings.Contains(tab.st.SelectedText(), "\n") {
		t.Fatalf("line mode mouse drag should span lines linearly, got %q", tab.st.SelectedText())
	}
}

func TestColumnWideSelection(t *testing.T) {
	for _, gesture := range []string{"keyboard", "drag"} {
		t.Run(gesture, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench("ab你z\n12😀!\nq\nabcdef", "column")
			st := tab.st
			start := st.Buffer.Offset(editor.Pos{Line: 0, Col: 2})
			switch gesture {
			case "keyboard":
				st.Select(start, start)
				w.stepColumnSelection(tab, ui.KeyRight)
				for range 3 {
					w.stepColumnSelection(tab, ui.KeyDown)
				}
			case "drag":
				w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputPointerDown, Clicks: 1})
				st.Select(start, start) // The caret MyGo places on pointer down.
				w.syncColumnDrag(tab)
				w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputPointerMove})
				st.Select(start, st.Buffer.Offset(editor.Pos{Line: 3, Col: 4}))
				w.syncColumnDrag(tab)
			}
			want := []textcol.Span{
				{Line: 0, Anchor: 2, Head: 5},
				{Line: 1, Anchor: 2, Head: 6},
				{Line: 2, Anchor: 1, Head: 1, Pad: 1},
				{Line: 3, Anchor: 2, Head: 4},
			}
			if spans := tab.colSel.validSpans(st); !slices.Equal(spans, want) {
				t.Fatalf("spans = %+v, want %+v", spans, want)
			}
			sels := st.Selections()
			if len(sels) != 4 || !sels[2].Empty() || st.Buffer.Pos(sels[2].Head) != (editor.Pos{Line: 2, Col: 1}) {
				t.Fatalf("short line should have a caret at EOL, got %+v", sels)
			}
		})
	}
}

func TestColumnSpanInvalidation(t *testing.T) {
	for _, change := range []string{"selection", "buffer"} {
		t.Run(change, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench("abcdef\nx", "column")
			st := tab.st
			st.Select(3, 3)
			w.stepColumnSelection(tab, ui.KeyDown)
			if change == "selection" {
				st.Select(0, 0)
			} else {
				st.Buffer.Edit(editor.Edit{Start: 0, End: 1, Text: "A"})
			}
			if spans := tab.colSel.validSpans(st); spans != nil || tab.colSel.active {
				t.Fatalf("cached spans survived %s change: %+v", change, spans)
			}
		})
	}
}

func TestColumnVirtualInput(t *testing.T) {
	const original = "ab你z\n12😀!\nq\nabcdef"
	w, tab := makeColumnTestWorkbench(original, "column")
	st := tab.st
	tt := ui.NewTester(w.View, 900, 600)
	tt.ClickAt(tab.editorBounds.X+110, tab.editorBounds.Y+10)
	st.Select(2, 2)
	tt.Key(ui.Shift, ui.KeyRight)
	for range 3 {
		tt.Key(ui.Shift, ui.KeyDown)
	}
	tt.Type("界")
	if got := st.Buffer.String(); got != "ab界z\n12界!\nq 界\nab界ef" {
		t.Fatalf("virtual input = %q", got)
	}
	for line, sel := range st.Selections() {
		if !sel.Empty() || st.Buffer.Pos(sel.Head) != (editor.Pos{Line: line, Col: 5}) {
			t.Fatalf("caret %d = %+v", line, sel)
		}
	}
	if st.CursorPos().Line != 3 || tab.colSel.active {
		t.Fatalf("cursor = %+v, rectangle active = %v", st.CursorPos(), tab.colSel.active)
	}
	st.Buffer.Undo()
	if got := st.Buffer.String(); got != original || st.Buffer.CanUndo() {
		t.Fatalf("undo = %q, can undo again = %v", got, st.Buffer.CanUndo())
	}

	for _, text := range []string{"a\nb", "a\rb", ""} {
		st.Select(2, 2)
		for range 3 {
			w.stepColumnSelection(tab, ui.KeyDown)
		}
		if w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputText, Text: text}) || st.Buffer.String() != original {
			t.Fatalf("virtual input should leave %q for the native editor", text)
		}
	}
	st.Select(0, 0)
	w.stepColumnSelection(tab, ui.KeyDown)
	if w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputText, Text: "x"}) || st.Buffer.String() != original {
		t.Fatal("input without virtual space should go to the native editor")
	}

	st.Select(2, 2)
	for range 3 {
		w.stepColumnSelection(tab, ui.KeyDown)
	}
	if w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputCompose, Text: "未"}) ||
		!tab.colSel.active || st.Buffer.String() != original {
		t.Fatal("composition should stay with the native editor")
	}
}

func TestMultiBlockSelection(t *testing.T) {
	for _, mode := range []string{"line", "column"} {
		t.Run(mode, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench("abcd\nefgh\nijkl\nmnop", mode)
			st := tab.st
			original := []editor.Selection{{Anchor: 0, Head: 1}, {Anchor: 5, Head: 6}}
			begin := func() {
				st.SetSelections(original...)
				e := ui.InputEvent{Kind: ui.InputPointerDown, Clicks: 1, Mods: modFor(w.goos) | ui.Alt | ui.Shift}
				if w.columnSelectionInput(tab, e) {
					t.Fatal("MyGo should receive the pointer down event")
				}
			}
			begin()
			// MyGo places the head row last on upward drags.
			st.SetSelections(editor.Selection{Anchor: 17, Head: 18}, editor.Selection{Anchor: 12, Head: 13})
			w.syncColumnDrag(tab)
			want := append(slices.Clone(original), editor.Selection{Anchor: 12, Head: 13}, editor.Selection{Anchor: 17, Head: 18})
			if got := st.Selections(); !slices.Equal(got, want) || st.Selection() != want[2] {
				t.Fatalf("combined selections = %+v, primary = %+v", got, st.Selection())
			}

			st.SetSelections(editor.Selection{Anchor: 12, Head: 13})
			w.syncColumnDrag(tab)
			if got := st.Selections(); !slices.Equal(got, want[:3]) {
				t.Fatalf("old drag rows should be replaced, got %+v", got)
			}
			w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputPointerUp, Canceled: true})
			if tab.multiBlock.before != nil || !slices.Equal(st.Selections(), original) {
				t.Fatalf("canceled drag didn't restore the snapshot: %+v", st.Selections())
			}

			begin()
			w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
			if tab.multiBlock.before != nil {
				t.Fatal("Escape did not clear the drag snapshot")
			}

			begin()
			st.SetSelections(editor.Selection{Anchor: 12, Head: 13})
			w.columnSelectionInput(tab, ui.InputEvent{Kind: ui.InputPointerUp})
			if tab.multiBlock.before != nil || !slices.Equal(st.Selections(), want[:3]) {
				t.Fatal("release did not commit the last selection and clear the snapshot")
			}

			begin()
			st.Buffer.Edit(editor.Edit{Start: 0, End: 1, Text: "A"})
			st.SetSelections(editor.Selection{Anchor: 12, Head: 13})
			w.syncColumnDrag(tab)
			if tab.multiBlock.before != nil || len(st.Selections()) != 1 {
				t.Fatal("buffer version change should drop the snapshot")
			}
		})
	}
}

func TestVimEditorCursorShape(t *testing.T) {
	for _, tc := range []struct {
		name      string
		userShape string
		status    VimStatus
		want      editor.CursorShape
	}{
		{name: "vim disabled bar", userShape: "line", status: VimStatus{}, want: editor.CursorBar},
		{name: "vim disabled underline", userShape: "underline", status: VimStatus{}, want: editor.CursorUnderline},
		{name: "vim disabled block", userShape: "block", status: VimStatus{}, want: editor.CursorBlock},
		{name: "vim paused column mode", userShape: "line", status: VimStatus{Enabled: true, SuspendedReason: VimSuspendedColumnMode}, want: editor.CursorBar},
		{name: "vim paused diff", userShape: "underline", status: VimStatus{Enabled: true, SuspendedReason: VimSuspendedDiff}, want: editor.CursorUnderline},
		{name: "vim normal overrides bar", userShape: "line", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.Normal}}, want: editor.CursorBlock},
		{name: "vim visual overrides underline", userShape: "underline", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.Visual}}, want: editor.CursorBlock},
		{name: "vim visual line overrides bar", userShape: "line", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.VisualLine}}, want: editor.CursorBlock},
		{name: "vim insert follows bar", userShape: "line", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.Insert}}, want: editor.CursorBar},
		{name: "vim insert follows underline", userShape: "underline", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.Insert}}, want: editor.CursorUnderline},
		{name: "vim insert follows block", userShape: "block", status: VimStatus{Enabled: true, Active: true, Status: vim.Status{Mode: vim.Insert}}, want: editor.CursorBlock},
	} {
		if got := editorCursorShape(tc.userShape, tc.status); got != tc.want {
			t.Errorf("%s: editorCursorShape(%q, %+v) = %v; want %v", tc.name, tc.userShape, tc.status, got, tc.want)
		}
	}

	w, tab := makeColumnTestWorkbench("hello world\n", "line")
	w.set = settings.Defaults()
	w.set.EditorCursorShape = "underline"
	w.set.EditorVimMode = true
	w.applySettings(w.set)

	// Normal mode forces CursorBlock.
	w.configure(tab, &theme.Light)
	if tab.st.CursorShape != editor.CursorBlock {
		t.Fatalf("Normal mode CursorShape = %v; want CursorBlock", tab.st.CursorShape)
	}

	// Insert mode uses user setting (underline).
	insert := vim.Insert
	tab.vim.session.Finish(vim.Result{Success: true, Mode: &insert})
	w.configure(tab, &theme.Light)
	if tab.st.CursorShape != editor.CursorUnderline {
		t.Fatalf("Insert mode CursorShape = %v; want CursorUnderline", tab.st.CursorShape)
	}

	// Visual and VisualLine force CursorBlock again.
	for _, mode := range []vim.Mode{vim.Visual, vim.VisualLine} {
		m := mode
		tab.vim.session.Finish(vim.Result{Success: true, Mode: &m})
		w.configure(tab, &theme.Light)
		if tab.st.CursorShape != editor.CursorBlock {
			t.Fatalf("mode %v CursorShape = %v; want CursorBlock", mode, tab.st.CursorShape)
		}
	}

	// Column mode suspends Vim and restores user setting.
	col := w.set
	col.EditorSelectionMode = "column"
	w.applySettings(col)
	w.configure(tab, &theme.Light)
	if tab.st.CursorShape != editor.CursorUnderline {
		t.Fatalf("Column mode suspended CursorShape = %v; want CursorUnderline", tab.st.CursorShape)
	}

	// Returning to line selection restores Normal CursorBlock.
	line := w.set
	line.EditorSelectionMode = "line"
	w.applySettings(line)
	w.configure(tab, &theme.Light)
	if tab.st.CursorShape != editor.CursorBlock {
		t.Fatalf("Resumed Normal mode CursorShape = %v; want CursorBlock", tab.st.CursorShape)
	}

	// Disabling Vim restores user setting.
	off := w.set
	off.EditorVimMode = false
	w.applySettings(off)
	w.configure(tab, &theme.Light)
	if tab.st.CursorShape != editor.CursorUnderline {
		t.Fatalf("Vim disabled CursorShape = %v; want CursorUnderline", tab.st.CursorShape)
	}
}
