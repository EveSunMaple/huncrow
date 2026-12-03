package app

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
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

func TestNumberedSessionLabels(t *testing.T) {
	if got := numberedSessionLabels(nil); got != nil {
		t.Fatalf("numberedSessionLabels(nil) = %v, want nil", got)
	}
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "unique",
			in:   []string{"zsh", "bash", "fish"},
			want: []string{"zsh", "bash", "fish"},
		},
		{
			name: "duplicates",
			in:   []string{"zsh", "zsh", "zsh"},
			want: []string{"zsh", locales.TerminalSessionNumbered("zsh", 2), locales.TerminalSessionNumbered("zsh", 3)},
		},
		{
			name: "interleaved and renamed",
			in:   []string{"zsh", "bash", "zsh", "API", "API", "zsh"},
			want: []string{"zsh", "bash", locales.TerminalSessionNumbered("zsh", 2), "API", locales.TerminalSessionNumbered("API", 2), locales.TerminalSessionNumbered("zsh", 3)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := numberedSessionLabels(tc.in); !slices.Equal(got, tc.want) {
				t.Fatalf("numberedSessionLabels(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}

	ts := termState{
		sessions: []*termSession{
			{id: 1, shell: "zsh"},
			{id: 2, shell: "zsh"},
			{id: 3, shell: "zsh", title: "vim"},
			{id: 4, shell: "bash", name: "vim"},
		},
	}
	wantDisplay := []string{
		"zsh",
		locales.TerminalSessionNumbered("zsh", 2),
		"vim",
		locales.TerminalSessionNumbered("vim", 2),
	}
	if got := ts.displayLabels(); !slices.Equal(got, wantDisplay) {
		t.Fatalf("displayLabels() = %v, want %v", got, wantDisplay)
	}
	if got := ts.displayLabel(4); got != locales.TerminalSessionNumbered("vim", 2) {
		t.Fatalf("displayLabel(4) = %q, want %q", got, locales.TerminalSessionNumbered("vim", 2))
	}
}

func TestTermShellDetectionAndStaleGeneration(t *testing.T) {
	w := newTestWorkbench(t, "")
	w.opts.Environ = func() []string { return nil }
	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }

	w.detectTermShells()
	if !w.term.shellsLoading || w.term.shellsLoaded || w.term.shellsGen != 1 {
		t.Fatalf("after first detect: loading=%v loaded=%v gen=%d", w.term.shellsLoading, w.term.shellsLoaded, w.term.shellsGen)
	}
	loadingEntries := w.termShellMenuEntries()
	if len(loadingEntries) != 3 || !loadingEntries[0].Disabled || loadingEntries[0].Label != locales.TerminalShellsDetecting() ||
		!loadingEntries[1].Sep || loadingEntries[2].Label != locales.TerminalSettings() {
		t.Fatalf("loading menu entries = %+v", loadingEntries)
	}

	var first, second func()
	select {
	case first = <-updates:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first shell detection")
	}

	// Start a second detection before applying the first update; gen 1 must be ignored.
	w.detectTermShells()
	if w.term.shellsGen != 2 {
		t.Fatalf("shellsGen = %d, want 2", w.term.shellsGen)
	}
	select {
	case second = <-updates:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second shell detection")
	}

	first()
	if !w.term.shellsLoading || w.term.shellsLoaded {
		t.Fatal("stale detection update was not ignored")
	}
	second()
	if w.term.shellsLoading || !w.term.shellsLoaded {
		t.Fatal("latest detection update did not finish loading")
	}
}

func TestTermShellMenuEntriesAndActions(t *testing.T) {
	t.Run("empty after detection", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		w.term.shellsLoaded = true
		entries := w.termShellMenuEntries()
		if len(entries) != 3 || !entries[0].Disabled || entries[0].Label != locales.TerminalShellsEmpty() ||
			!entries[1].Sep || entries[2].Label != locales.TerminalSettings() {
			t.Fatalf("empty menu entries = %+v", entries)
		}
		entries[2].Do()
		if w.page.cat != catTerminal || w.page.filter != "" || w.activeTab() == nil || w.activeTab().kind != kindSettings {
			t.Fatalf("Terminal Settings action failed: cat=%v filter=%q tab=%+v", w.page.cat, w.page.filter, w.activeTab())
		}
	})

	t.Run("unix selection and default check", func(t *testing.T) {
		w := newTestWorkbench(t, "darwin")
		w.set.TerminalShell = "/bin/zsh"
		var started []*termSession
		w.term.startFn = func(s *termSession, _ func() error) {
			started = append(started, s)
		}
		w.term.shellsLoaded = true
		w.term.shells = []termsvc.Shell{
			{ID: "zsh", Name: "zsh", Path: "/bin/zsh", Args: []string{"-l"}},
			{ID: "bash", Name: "bash", Path: "/bin/bash", Args: []string{"-l"}},
		}
		w.term.defaultShell = w.term.shells[0]

		entries := w.termShellMenuEntries()
		if len(entries) != 4 {
			t.Fatalf("len(entries) = %d, want 4", len(entries))
		}
		if !entries[0].Checked || entries[1].Checked {
			t.Fatalf("checked state = (%v, %v), want (true, false)", entries[0].Checked, entries[1].Checked)
		}
		if entries[1].Subtitle != "/bin/bash" || entries[1].Tooltip != "/bin/bash" {
			t.Fatalf("bash path metadata = (%q, %q)", entries[1].Subtitle, entries[1].Tooltip)
		}

		entries[1].Do()
		if len(started) != 1 || started[0].shellOverride != "/bin/bash" || w.set.TerminalShell != "/bin/zsh" {
			t.Fatalf("started=%+v setting=%q", started, w.set.TerminalShell)
		}
		if !w.bottomOpen || w.section != sectionTerminal || w.term.active != started[0].id || !w.term.focus {
			t.Fatalf("panel/focus state = open:%v section:%d active:%d focus:%v", w.bottomOpen, w.section, w.term.active, w.term.focus)
		}
	})

	t.Run("windows case-insensitive check and wsl picker", func(t *testing.T) {
		w := newTestWorkbench(t, "windows")
		w.term.shellsLoaded = true
		w.term.shells = []termsvc.Shell{
			{ID: "cmd", Name: "Command Prompt", Path: `C:\Windows\System32\cmd.exe`},
			{ID: "gitbash", Name: "Git Bash", Path: `C:\Program Files\Git\bin\bash.exe`, Args: []string{"--login", "-i"}},
			{ID: "wsl", Name: "WSL", Path: `C:\Windows\System32\wsl.exe`},
		}
		w.term.defaultShell = termsvc.Shell{ID: "cmd", Name: "Command Prompt", Path: `c:\windows\system32\CMD.EXE`}

		entries := w.termShellMenuEntries()
		if len(entries) != 5 {
			t.Fatalf("len(entries) = %d, want 5", len(entries))
		}
		if !entries[0].Checked {
			t.Fatal("cmd should be checked with case-insensitive path match on Windows")
		}
		if entries[2].Label != locales.TerminalWSLDistros() {
			t.Fatalf("WSL entry label = %q, want %q", entries[2].Label, locales.TerminalWSLDistros())
		}
		entries[2].Do()
		if !w.omni.open || w.omni.picker != pickWSL || w.wsl.mode != wslPickNewTerminal {
			t.Fatalf("WSL menu item did not open new terminal picker: open=%v picker=%v mode=%v", w.omni.open, w.omni.picker, w.wsl.mode)
		}
	})
}

func TestNewTerminalWithShellAndWSLTerminal(t *testing.T) {
	w := newTestWorkbench(t, "windows")
	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}
	dir := t.TempDir()
	s1 := w.newTerminalWithShell(dir, "bash")
	s2 := w.newWSLTerminal("Ubuntu")
	if len(started) != 2 || s1.dir != dir || s1.shellOverride != "bash" || s2.shellOverride != "wsl:Ubuntu" {
		t.Fatalf("sessions = (%+v, %+v)", s1, s2)
	}
	if w.term.active != s2.id || !w.term.focus || !w.bottomOpen || w.section != sectionTerminal {
		t.Fatalf("active=%d focus=%v open=%v section=%d", w.term.active, w.term.focus, w.bottomOpen, w.section)
	}
}

func TestSwitchTerminalAndShortcuts(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.cmds = w.commands()

	// No sessions: switching is a no-op.
	w.run("terminal.next")
	w.run("terminal.previous")
	if w.bottomOpen || w.term.active != 0 || w.term.focus {
		t.Fatal("switching with no sessions mutated workbench state")
	}

	s1 := &termSession{id: 1, dir: "/tmp", shell: "zsh"}
	s2 := &termSession{id: 2, dir: "/tmp", shell: "bash"}
	s3 := &termSession{id: 3, dir: "/tmp", shell: "fish"}
	w.term.sessions = []*termSession{s1, s2, s3}
	w.term.active = s1.id
	w.bottomOpen = false
	w.section = sectionOutput

	w.run("terminal.next")
	if w.term.active != s2.id || !w.term.focus || !w.bottomOpen || w.section != sectionTerminal {
		t.Fatalf("after terminal.next: active=%d focus=%v open=%v section=%d", w.term.active, w.term.focus, w.bottomOpen, w.section)
	}
	w.term.focus = false
	w.run("terminal.next")
	if w.term.active != s3.id || !w.term.focus {
		t.Fatalf("after second terminal.next: active=%d focus=%v", w.term.active, w.term.focus)
	}
	w.run("terminal.next")
	if w.term.active != s1.id {
		t.Fatalf("wrap terminal.next: active=%d, want %d", w.term.active, s1.id)
	}
	w.run("terminal.previous")
	if w.term.active != s3.id {
		t.Fatalf("wrap terminal.previous: active=%d, want %d", w.term.active, s3.id)
	}
	w.run("terminal.previous")
	if w.term.active != s2.id {
		t.Fatalf("second terminal.previous: active=%d, want %d", w.term.active, s2.id)
	}

	for _, preset := range keymap.Presets() {
		for _, tc := range []struct {
			goos     string
			nextMods ui.Modifiers
			nextKey  ui.Key
			prevMods ui.Modifiers
			prevKey  ui.Key
		}{
			{"darwin", ui.Super | ui.Shift, ui.KeyBracketRight, ui.Super | ui.Shift, ui.KeyBracketLeft},
			{"linux", ui.Ctrl, ui.KeyPageDown, ui.Ctrl, ui.KeyPageUp},
			{"windows", ui.Ctrl, ui.KeyPageDown, ui.Ctrl, ui.KeyPageUp},
		} {
			t.Run(string(preset)+"/"+tc.goos, func(t *testing.T) {
				tw := newTestWorkbench(t, tc.goos)
				tw.set.WorkbenchKeymap = string(preset)
				tw.rebuildKeymap()
				tw.cmds = tw.commands()

				ts1 := &termSession{id: 1, dir: "/tmp"}
				ts2 := &termSession{id: 2, dir: "/tmp"}
				tw.term.sessions = []*termSession{ts1, ts2}
				tw.term.active = ts1.id
				tw.bottomOpen = true
				tw.section = sectionTerminal

				// Outside terminal focus, shortcuts must not switch terminals.
				tw.termHasFocus = false
				kNext, ok := chordKey(tc.nextMods, tc.nextKey)
				if !ok {
					t.Fatal("chordKey failed for next shortcut")
				}
				if tw.press(kNext, false) || tw.press(kNext, true) || tw.term.active != ts1.id {
					t.Fatal("terminal.next fired without terminalFocus")
				}

				// Inside terminal focus, termKey intercepts PassToApp shortcuts and cycles sessions.
				tw.termHasFocus = true
				if !tw.termKey(ts1, tc.nextMods, tc.nextKey) || tw.term.active != ts2.id {
					t.Fatalf("termKey next failed: active=%d", tw.term.active)
				}
				if !tw.termKey(ts2, tc.prevMods, tc.prevKey) || tw.term.active != ts1.id {
					t.Fatalf("termKey previous failed: active=%d", tw.term.active)
				}
			})
		}
	}

	// Command palette exposes both actions.
	cmds := w.omniCommands()
	var seenNext, seenPrev bool
	for _, cmd := range cmds {
		switch cmd.action {
		case "terminal.next":
			seenNext = cmd.name == locales.ActionTerminalNext()
		case "terminal.previous":
			seenPrev = cmd.name == locales.ActionTerminalPrevious()
		}
	}
	if !seenNext || !seenPrev {
		t.Fatalf("command palette missing terminal switch commands: next=%v prev=%v", seenNext, seenPrev)
	}
}

func TestTermCapsulesDropdownAndNumberingUI(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.opts.Environ = func() []string { return nil }
	w.bottomOpen = true
	w.section = sectionTerminal
	w.term.sessions = []*termSession{
		{id: 1, shell: "zsh", dir: "/tmp/a"},
		{id: 2, shell: "zsh", dir: "/tmp/b"},
	}
	w.term.active = 1
	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }

	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Height(theme.PanelHeadHeight).Padding(0, theme.Space8).Gap(theme.Space8).Children(func() {
				w.termCapsules(c, p)
			})
			ui.Box(c).Grow(1)
		})
	}, 900, 480)
	tt.Frame()

	if !tt.HasText("zsh") || !tt.HasText(locales.TerminalSessionNumbered("zsh", 2)) {
		t.Fatalf("expected numbered capsules in UI, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.TerminalNewWithShell()); !ok {
		t.Fatal("missing shell picker dropdown button")
	}
	if err := tt.Click(locales.TerminalNewWithShell()); err != nil {
		t.Fatalf("click shell dropdown: %v", err)
	}
	if w.menu.id != termShellMenuID || !tt.HasText(locales.TerminalShellsDetecting()) || !tt.HasText(locales.TerminalSettings()) {
		t.Fatalf("shell dropdown did not open with loading row: menu=%q texts=%v", w.menu.id, tt.Texts())
	}
	waitUpdateUntil(t, updates, func() bool { return w.term.shellsLoaded }, "shell detection")
	tt.Frame()
	if tt.HasText(locales.TerminalShellsDetecting()) {
		t.Fatalf("loading row still visible after detection finished: texts=%v", tt.Texts())
	}
	if !tt.HasText(locales.TerminalSettings()) {
		t.Fatalf("missing Terminal Settings after detection finished: texts=%v", tt.Texts())
	}
}

func TestTerminalFocusOnSwitchAndCreate(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.set.WorkbenchKeymap = string(keymap.PresetVSCode)
	w.rebuildKeymap()
	w.cmds = w.commands()

	ready := map[int]bool{1: true, 2: true}
	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}
	w.term.viewFn = func(c *ui.Context, _ *theme.Palette, s *termSession, label string) ui.Element {
		if !ready[s.id] {
			return ui.Element{}
		}
		el := ui.Box(c.Key("term-" + strconv.Itoa(s.id))).Grow(1).MinHeight(0).Focusable().
			Label(locales.TerminalLabel(label))
		el.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown && ev.Key != ui.KeyUnknown {
				return w.termKey(s, ev.Mods, ev.Key)
			}
			return false
		})
		return el
	}
	w.term.shellsLoaded = true
	w.term.shells = []termsvc.Shell{
		{ID: "sh", Name: "sh", Path: "/bin/sh"},
	}
	w.term.defaultShell = w.term.shells[0]

	s1 := &termSession{id: 1, shell: "zsh", dir: "/tmp/a"}
	s2 := &termSession{id: 2, shell: "bash", dir: "/tmp/b"}
	w.term.sessions = []*termSession{s1, s2}
	w.term.active = s1.id
	w.term.nextID = 2
	w.bottomOpen = true
	w.section = sectionTerminal

	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()

	assertTerminalFocused := func(wantID int, wantLabel string) {
		t.Helper()
		if w.term.active != wantID {
			t.Fatalf("active session = %d, want %d", w.term.active, wantID)
		}
		if !w.termHasFocus {
			t.Fatalf("w.termHasFocus = false after switching to %q (session %d)", wantLabel, wantID)
		}
		info, ok := tt.Access(locales.TerminalLabel(wantLabel))
		if !ok || !info.Focused {
			t.Fatalf("terminal %q focused = (%v, %v), want (true, true)", wantLabel, ok, info.Focused)
		}
	}

	// Click terminal 1 body to focus it, then cycle consecutively with ⌘⇧] and ⌘⇧[.
	if err := tt.Click(locales.TerminalLabel("zsh")); err != nil {
		t.Fatalf("click terminal 1: %v", err)
	}
	assertTerminalFocused(s1.id, "zsh")

	tt.Key(ui.Super|ui.Shift, ui.KeyBracketRight)
	assertTerminalFocused(s2.id, "bash")

	// Extra frame must not drop focus back to rootHandle.
	tt.Frame()
	assertTerminalFocused(s2.id, "bash")

	tt.Key(ui.Super|ui.Shift, ui.KeyBracketRight)
	assertTerminalFocused(s1.id, "zsh")

	tt.Key(ui.Super|ui.Shift, ui.KeyBracketLeft)
	assertTerminalFocused(s2.id, "bash")

	// Clicking a capsule switches and keeps focus in the terminal body.
	if err := tt.Click("zsh"); err != nil {
		t.Fatalf("click capsule zsh: %v", err)
	}
	assertTerminalFocused(s1.id, "zsh")

	// Clicking + creates a new session and focuses it once its view becomes ready.
	if err := tt.Click(locales.ActionTerminalNew()); err != nil {
		t.Fatalf("click + new terminal: %v", err)
	}
	if len(started) != 1 {
		t.Fatalf("started count = %d, want 1", len(started))
	}
	s3 := started[0]
	s3.shell = "fish"
	ready[s3.id] = true
	tt.Frame()
	assertTerminalFocused(s3.id, "fish")

	// Choosing a shell from the dropdown menu creates and focuses the new session.
	if err := tt.Click(locales.TerminalNewWithShell()); err != nil {
		t.Fatalf("click shell dropdown: %v", err)
	}
	if err := tt.Click("sh"); err != nil {
		t.Fatalf("click shell entry sh: %v", err)
	}
	if len(started) != 2 {
		t.Fatalf("started count = %d, want 2", len(started))
	}
	s4 := started[1]
	if s4.shellOverride != "/bin/sh" {
		t.Fatalf("shellOverride = %q, want /bin/sh", s4.shellOverride)
	}
	s4.shell = "sh"
	ready[s4.id] = true
	tt.Frame()
	assertTerminalFocused(s4.id, "sh")
}
