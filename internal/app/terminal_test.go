package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestBlankInherited(t *testing.T) {
	t.Run("unix", func(t *testing.T) {
		env := []string{"PATH=/usr/bin", "TERM=xterm-256color"}
		inherited := []string{
			"PATH=/bin",
			"TERM_SESSION_ID=abc",
			"VSCODE_IPC_HOOK=/tmp/v",
			"ITERM_SESSION_ID=w0t0p0",
			"ELECTRON_RUN_AS_NODE=1",
		}
		got := blankInherited(env, inherited, "darwin")
		want := []string{
			"PATH=/usr/bin",
			"TERM=xterm-256color",
			"TERM_SESSION_ID=",
			"VSCODE_IPC_HOOK=",
			"ITERM_SESSION_ID=",
			"ELECTRON_RUN_AS_NODE=",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("blankInherited = %v; want %v", got, want)
		}
	})

	t.Run("windows case-insensitive and drive entries", func(t *testing.T) {
		env := []string{"PATH=C:\\Windows", "=C:=C:\\work"}
		original := slices.Clone(env)
		inherited := []string{
			"Path=C:\\Old",
			"=c:=C:\\other",
			"Vscode_Pid=42",
			"TERM_SESSION_ID=xyz",
		}
		got := blankInherited(env, inherited, "windows")
		want := []string{
			"Path=C:\\Windows",
			"=c:=C:\\work",
			"Vscode_Pid=",
			"TERM_SESSION_ID=",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("blankInherited windows = %v; want %v", got, want)
		}
		if !slices.Equal(env, original) {
			t.Fatalf("blankInherited changed its input: %v; want %v", env, original)
		}
	})
}

func TestTerminalZshEnvironment(t *testing.T) {
	env := terminalEnvironment{
		goos:      "darwin",
		inherited: []string{"ZDOTDIR=/inherited", "HUNCROW_ZDOTDIR=/stale", "VSCODE_IPC_HOOK=/tmp/v"},
	}
	effective := env.resolve([]string{"PATH=/usr/bin"}, nil)
	got, cleanup, err := env.prepare(t.Context(), termsvc.Shell{Path: "zsh"}, effective)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup == nil {
		t.Fatal("local zsh has no integration directory")
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	if !slices.Contains(got, "HUNCROW_ZDOTDIR=") || !slices.Contains(got, "VSCODE_IPC_HOOK=") {
		t.Fatalf("zsh environment = %q, want unset ZDOTDIR backup and blank inherited variables", got)
	}
	for _, entry := range got {
		if dir, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok && dir != "" && dir != "/inherited" {
			return
		}
	}
	t.Fatalf("zsh environment = %q, want an integration directory in ZDOTDIR", got)
}

func TestTildePath(t *testing.T) {
	home := filepath.FromSlash("/Users/ada")
	cases := []struct {
		in, home, want string
	}{
		{home, home, "~"},
		{filepath.Join(home, "dev", "huncrow"), home, filepath.Join("~", "dev", "huncrow")},
		{filepath.FromSlash("/Users/ada2/proj"), home, filepath.FromSlash("/Users/ada2/proj")},
		{filepath.FromSlash("/tmp/x"), home, filepath.FromSlash("/tmp/x")},
		{filepath.FromSlash("/Users/ada/x"), "", filepath.FromSlash("/Users/ada/x")},
	}
	for _, tc := range cases {
		if got := tildePath(tc.in, tc.home); got != tc.want {
			t.Errorf("tildePath(%q, %q) = %q; want %q", tc.in, tc.home, got, tc.want)
		}
	}
}

func TestOutputState(t *testing.T) {
	var o outputState
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	o.append(outputApp, now, false, "started")
	o.append(outputGit, now, true, "git push failed")
	if !o.tail {
		t.Fatal("append to active channel did not mark tail")
	}
	o.tail = false
	o.append(outputGit, now, false, "git status")
	if o.tail {
		t.Fatal("append to inactive channel marked tail")
	}
	if len(o.lines(outputApp)) != 1 || len(o.lines(outputGit)) != 2 {
		t.Fatalf("line counts = %d, %d; want 1, 2", len(o.lines(outputApp)), len(o.lines(outputGit)))
	}

	o.clear(outputApp)
	if len(o.lines(outputApp)) != 0 || len(o.lines(outputGit)) != 2 {
		t.Fatalf("after clear(app): %d, %d; want 0, 2", len(o.lines(outputApp)), len(o.lines(outputGit)))
	}

	for i := range outputLogLimit + 25 {
		o.append(outputApp, now.Add(time.Duration(i)*time.Second), false, "line")
	}
	if got := len(o.lines(outputApp)); got != outputLogLimit {
		t.Fatalf("bounded length = %d; want %d", got, outputLogLimit)
	}
}

func TestSessionSnapshotAndEqual(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	w := New(Options{})
	w.ws = ws
	w.leftWidth = 310
	w.leftOpen = true
	w.view = viewSearch
	w.bottomHeight = 240
	w.bottomOpen = true
	w.section = sectionOutput
	w.search.query = "WatchFiles"

	dirB := filepath.Join(ws.Root(), "b")
	dirA := filepath.Join(ws.Root(), "a", "nested")
	w.tree.state.Open.Add(dirB)
	w.tree.state.Open.Add(dirA)

	fileA := filepath.Join(ws.Root(), "a.go")
	fileB := filepath.Join(ws.Root(), "b.go")
	buf := editor.NewBuffer("line0\nline1\nline2\n")
	edSt := &editor.State{Buffer: buf}
	edSt.GoTo(editor.Pos{Line: 1, Col: 3})

	posB := editor.Pos{Line: 4, Col: 2}
	w.tabs = []*docTab{
		{id: 1, path: settingsPagePath, kind: kindSettings},
		{id: 2, path: fileA, kind: kindText, preview: false, st: edSt},
		{id: 3, path: fileB, kind: kindLoading, preview: true, goTo: &posB, goScroll: 48, hasScroll: true},
		{id: 4, path: "diff:a.go", kind: kindDiff},
	}
	w.active = 3

	st := w.sessionState()
	if st.Root != ws.Root() {
		t.Fatalf("Root = %q; want %q", st.Root, ws.Root())
	}
	if len(st.Tabs) != 2 {
		t.Fatalf("len(Tabs) = %d; want 2 (settings/diff excluded)", len(st.Tabs))
	}
	if st.Tabs[0].Path != fileA || !st.Tabs[0].Pinned || st.Tabs[0].Line != 1 || st.Tabs[0].Col != 3 {
		t.Errorf("Tabs[0] = %+v", st.Tabs[0])
	}
	if st.Tabs[1].Path != fileB || st.Tabs[1].Pinned || st.Tabs[1].Line != 4 || st.Tabs[1].Col != 2 || st.Tabs[1].Scroll != 48 {
		t.Errorf("Tabs[1] = %+v", st.Tabs[1])
	}
	if st.Active != [2]int{1, -1} {
		t.Errorf("Active = %v; want [1 -1]", st.Active)
	}
	if st.View != "search" || st.PanelView != "output" || st.SidebarW != 310 || st.PanelH != 240 || !st.PanelOpen || st.SearchQuery != "WatchFiles" {
		t.Errorf("layout/view = %+v", st)
	}
	if !slices.Equal(st.Expanded, []string{"a/nested", "b"}) {
		t.Errorf("Expanded = %v; want [a/nested b]", st.Expanded)
	}
	if !sessionEqual(st, st) {
		t.Error("sessionEqual(st, st) = false")
	}
	changed := st
	changed.Expanded = []string{"b"}
	if sessionEqual(st, changed) {
		t.Error("sessionEqual missed Expanded change")
	}
	if hasSavedSession(session.State{Root: root, Version: 1, Active: [2]int{-1, -1}}) {
		t.Error("empty state reported as saved")
	}
	if !hasSavedSession(session.State{Root: root, Version: 1, SidebarW: 280, SidebarOpen: false, View: "files"}) {
		t.Error("explicitly closed sidebar state reported as unsaved")
	}
}

func TestTermKeyPassToAppAndExited(t *testing.T) {
	w := New(Options{})
	w.goos = "darwin"
	w.rebuildKeymap()
	s := &termSession{id: 1, dir: "/tmp"}
	w.term.sessions = []*termSession{s}
	w.term.active = 1
	w.bottomOpen = true
	w.section = sectionTerminal
	w.termHasFocus = true

	// Ctrl+C goes to shell (not PassToApp).
	if w.termKey(s, ui.Ctrl, ui.KeyC) {
		t.Fatal("Ctrl+C was intercepted instead of reaching terminal")
	}
	// Ctrl+G goes to shell (omnibar.line is not PassToApp).
	if w.termKey(s, ui.Ctrl, ui.KeyG) {
		t.Fatal("Ctrl+G was intercepted instead of reaching terminal")
	}
	// Mod+P (PassToApp) opens omnibar.
	if !w.termKey(s, ui.Super, ui.KeyP) {
		t.Fatal("Mod+P was not intercepted by PassToApp")
	}
	if !w.omni.open {
		t.Fatal("Mod+P did not open omnibar")
	}
	w.omni.open = false

	// Ctrl+` (PassToApp) hides focused terminal.
	if !w.termKey(s, ui.Ctrl, ui.KeyBackquote) {
		t.Fatal("Ctrl+` was not intercepted by PassToApp")
	}
	if w.bottomOpen {
		t.Fatal("Ctrl+` did not hide focused terminal")
	}

	// Once exited: Super+C does not close, PassToApp still runs, any other key closes.
	w.bottomOpen = true
	s.exited = true
	if w.termKey(s, ui.Super, ui.KeyC) {
		t.Fatal("Super+C on exited session was swallowed")
	}
	if len(w.term.sessions) != 1 {
		t.Fatal("Super+C closed exited session")
	}
	if !w.termKey(s, ui.Super, ui.KeyP) || !w.omni.open || len(w.term.sessions) != 1 {
		t.Fatal("PassToApp on exited session did not preserve session and open omnibar")
	}
	w.omni.open = false
	if !w.termKey(s, 0, ui.KeyEnter) {
		t.Fatal("Enter on exited session was not consumed")
	}
	if len(w.term.sessions) != 0 {
		t.Fatal("Enter on exited session did not close it")
	}
}

func TestMenuAccel(t *testing.T) {
	if got := menuAccel(Shortcut{Mods: ui.Super, Key: ui.KeyO, Single: true}); got != "Cmd+O" {
		t.Errorf("menuAccel(Cmd+O) = %q", got)
	}
	if got := menuAccel(Shortcut{Mods: ui.Alt | ui.Super, Key: ui.KeyS, Single: true}); got != "Alt+Cmd+S" {
		t.Errorf("menuAccel(Alt+Cmd+S) = %q", got)
	}
	if got := menuAccel(Shortcut{Mods: ui.Ctrl, Key: ui.KeyK, Single: false}); got != "" {
		t.Errorf("menuAccel(chord) = %q; want empty", got)
	}
}

func TestTerminalConsumesBlockedLinks(t *testing.T) {
	w := newTestWorkbench(t, "")
	tt := ui.NewTester(func(c *ui.Context) { w.services = c.Services() }, 400, 300)
	want := []string{"https://example.test/help?q=one%20two", "mailto:help@example.test"}
	for _, link := range append(slices.Clone(want), "file:///notes.txt", "ftp://example.test/file", "javascript://alert") {
		if !w.openTerminalLink(nil, link) {
			t.Fatalf("terminal link event leaked to default handling: %q", link)
		}
	}
	if opened := tt.OpenedURLs(); !slices.Equal(opened, want) {
		t.Fatalf("opened links = %q, want %q", opened, want)
	}
}

func TestTerminalLinkOpensFiles(t *testing.T) {
	w := newTestWorkbench(t, "")
	w.openWait = 0
	root := attachTestWorkspace(t, w, map[string]string{
		"main.go":        "package root\n// comment\n",
		"sub/main.go":    "package sub\n// comment\n",
		"repo/nested.go": "package nested\n// comment\n",
	})
	repo := filepath.Join(root, "repo")
	w.git.discovery.Repos = []gitx.DiscoveredRepo{{Kind: gitx.RepoSubmodule, Root: repo, Rel: "repo"}}
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outDir, "outside.txt"), []byte("first\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.opts.HomeDir = outDir
	updates := make(chan func(), 16)
	w.updateFn = func(fn func()) { updates <- fn }
	active, clicked := &termSession{id: 1, dir: root}, &termSession{id: 2, dir: filepath.Join(root, "sub")}
	w.term.sessions, w.term.active = []*termSession{active, clicked}, active.id
	for _, tc := range []struct {
		link, path string
		access     documentAccess
	}{
		{"main.go:2:3", filepath.Join(root, "sub", "main.go"), workspaceDocument},
		{"../main.go:2:3", filepath.Join(root, "main.go"), workspaceDocument},
		{"nested.go:2:3", filepath.Join(repo, "nested.go"), workspaceDocument},
		{"~/outside.txt:2:3", filepath.Join(outDir, "outside.txt"), standaloneDocument},
	} {
		t.Run(tc.link, func(t *testing.T) {
			if !w.openTerminalLink(clicked, tc.link) {
				t.Fatal("terminal did not consume file link")
			}
			waitUpdateUntil(t, updates, func() bool {
				tab := w.activeTab()
				return tab != nil && tab.path == tc.path
			}, tc.link)
			tab := w.activeTab()
			doc, err := tab.documentFile().Load(document.LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			w.loaded(tab, doc, nil, false, nil, false)
			if tab.kind != kindText || tab.access != tc.access || tab.st.CursorPos() != (editor.Pos{Line: 1, Col: 2}) {
				t.Fatalf("link %q opened tab %+v", tc.link, tab)
			}
		})
	}
}

func TestTerminalLinkRevealsDirectory(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"parent/child/file.txt": "text"})
	updates := make(chan func(), 1)
	w.updateFn = func(fn func()) { updates <- fn }
	parent := filepath.Join(root, "parent")
	child := filepath.Join(parent, "child")
	s := &termSession{id: 1, dir: parent}
	w.term.sessions = []*termSession{s}
	w.leftOpen, w.view = false, viewSearch
	if !w.openTerminalLink(s, "./child") {
		t.Fatal("terminal did not consume directory link")
	}
	waitUpdateUntil(t, updates, func() bool { return w.tree.reveal != "" }, "directory reveal")
	if !w.leftOpen || w.view != viewFiles || w.tree.reveal != child || !w.tree.state.Open.Has(parent) || !w.tree.state.Open.Has(child) {
		t.Fatalf("directory reveal = %q, open folders = %v", w.tree.reveal, slices.Collect(w.tree.state.Open.All()))
	}
	if !w.openTerminalLink(s, "../") {
		t.Fatal("terminal did not consume workspace root link")
	}
	waitUpdateUntil(t, updates, func() bool { return w.tree.reveal == "" }, "workspace root reveal")
	if w.tree.selected != -1 || len(w.tabs) != 0 {
		t.Fatal("workspace root link did not select the root")
	}
}

func TestTerminalLinkIgnoresMissingAndOutsideDirectories(t *testing.T) {
	outside := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		w := newTestWorkbench(t, "")
		root := attachTestWorkspace(t, w, nil)
		s := &termSession{id: 1, dir: root}
		w.term.sessions = []*termSession{s}
		updates := make(chan func(), 2)
		w.updateFn = func(fn func()) { updates <- fn }
		for _, link := range []string{"missing/file.go", outside} {
			if !w.openTerminalLink(s, link) {
				t.Fatalf("terminal did not consume %q", link)
			}
		}
		synctest.Wait()
		if len(updates) != 0 || len(w.tabs) != 0 || len(w.toasts) != 0 || w.tree.reveal != "" {
			t.Fatal("an unresolved link or outside directory produced an update")
		}
	})
}

func TestTerminalLinkDropsStaleResults(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidate func(*Workbench, *termSession)
	}{
		{"closed session", (*Workbench).dropSession},
		{"changed workspace", func(w *Workbench, _ *termSession) { w.wsGen++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTestWorkbench(t, "")
			root := attachTestWorkspace(t, w, map[string]string{"dir/file.txt": "text"})
			s := &termSession{id: 1, dir: root}
			w.term.sessions = []*termSession{s}
			updates := make(chan func(), 1)
			w.updateFn = func(fn func()) { updates <- fn }
			w.openTerminalLink(s, "./dir")
			select {
			case apply := <-updates:
				tc.invalidate(w, s)
				apply()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for terminal link resolution")
			}
			if w.tree.reveal != "" || w.tree.state.Open.Has(filepath.Join(root, "dir")) {
				t.Fatal("a stale terminal link changed the tree")
			}
		})
	}
}
