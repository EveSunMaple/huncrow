package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func writeSnippetTestFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func drainUpdate(t *testing.T, updates <-chan func()) {
	t.Helper()
	select {
	case fn := <-updates:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for workbench update callback")
	}
}

func takeUpdate(t *testing.T, updates <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-updates:
		return fn
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for workbench update callback")
		return nil
	}
}

func TestSnippetDirsContractAndAsyncReload(t *testing.T) {
	userData := t.TempDir()
	wsRoot := t.TempDir()

	ws, err := workspace.Open(wsRoot, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)

	gotNoWS := w.snippetDirs()
	wantUserDir := filepath.Join(userData, "snippets")
	if gotNoWS.User != wantUserDir || gotNoWS.ProjectRoot != "" {
		t.Fatalf("snippetDirs without workspace = %+v, want User=%q ProjectRoot=\"\"", gotNoWS, wantUserDir)
	}

	w.ws = ws
	gotWithWS := w.snippetDirs()
	if gotWithWS.User != wantUserDir || gotWithWS.ProjectRoot != ws.Root() {
		t.Fatalf("snippetDirs with workspace = %+v, want User=%q ProjectRoot=%q", gotWithWS, wantUserDir, ws.Root())
	}

	userSnipDir := gotWithWS.User
	writeSnippetTestFile(t, userSnipDir, "go.json", `{
		"alpha": {"prefix": "alpha", "body": ["alpha()"], "description": "first"}
	}`)

	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }

	w.reloadSnippets()
	drainUpdate(t, updates)

	hasPrefix := func(lib *snippets.Library, lang, prefix string) bool {
		for _, s := range lib.For(lang, false) {
			if slices.Contains(s.Prefixes, prefix) {
				return true
			}
		}
		return false
	}

	if lib := w.snippetLibrary(); !hasPrefix(lib, "go", "alpha") {
		t.Fatalf("expected user snippet 'alpha' to be loaded")
	}

	// Enqueue an older reload before invoking its callback, then trigger a newer reload,
	// and verify the stale generation result is dropped cleanly.
	writeSnippetTestFile(t, userSnipDir, "go.json", `{
		"beta": {"prefix": "beta", "body": ["beta()"], "description": "stale"}
	}`)
	w.reloadSnippets()
	staleFn := takeUpdate(t, updates)

	writeSnippetTestFile(t, userSnipDir, "go.json", `{
		"gamma": {"prefix": "gamma", "body": ["gamma()"], "description": "latest"}
	}`)
	w.reloadSnippets()
	latestFn := takeUpdate(t, updates)

	staleFn()
	if hasPrefix(w.snippetLibrary(), "go", "beta") {
		t.Fatalf("stale snippet reload generation should have been discarded")
	}
	latestFn()
	if !hasPrefix(w.snippetLibrary(), "go", "gamma") {
		t.Fatalf("latest snippet reload generation was not applied")
	}

	// Clearing workspace removes project snippets on reload.
	projSnipDir := gotWithWS.ProjectDir()
	writeSnippetTestFile(t, projSnipDir, "go.json", `{
		"projonly": {"prefix": "projonly", "body": ["proj()"]}
	}`)
	w.reloadSnippets()
	drainUpdate(t, updates)
	if !hasPrefix(w.snippetLibrary(), "go", "projonly") {
		t.Fatalf("expected project snippet 'projonly' to be loaded")
	}

	w.ws = nil
	w.reloadSnippets()
	drainUpdate(t, updates)
	if hasPrefix(w.snippetLibrary(), "go", "projonly") {
		t.Fatalf("project snippets should not remain after closing workspace")
	}
}

func TestSnippetProblemLoggingDedup(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)

	userSnipDir := w.snippetsDir()
	badPath := writeSnippetTestFile(t, userSnipDir, "broken.json", `{not valid json`)

	w.reloadSnippets()
	if len(w.snippetProblems()) != 1 {
		t.Fatalf("snippetProblems() len = %d, want 1", len(w.snippetProblems()))
	}
	lines := w.output.lines(outputApp)
	if len(lines) != 1 || !lines[0].err || !strings.Contains(lines[0].text, "broken.json") {
		t.Fatalf("outputApp after first load = %+v, want 1 error mentioning broken.json", lines)
	}

	// Reloading while broken.json is unchanged must not duplicate outputApp error logs.
	w.reloadSnippets()
	if got := len(w.output.lines(outputApp)); got != 1 {
		t.Fatalf("outputApp line count after identical reload = %d, want 1", got)
	}

	// Fixing the file removes it from problems, so breaking it again later logs a new line.
	if err := os.WriteFile(badPath, []byte(`{"ok":{"prefix":"ok","body":"ok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.reloadSnippets()
	if len(w.snippetProblems()) != 0 {
		t.Fatalf("snippetProblems() after fix = %v, want empty", w.snippetProblems())
	}

	if err := os.WriteFile(badPath, []byte(`{still broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.reloadSnippets()
	if got := len(w.output.lines(outputApp)); got != 2 {
		t.Fatalf("outputApp line count after fix-and-rebreak = %d, want 2", got)
	}

	// Same-batch dedup: three entries with the same name produce two duplicate-name problems,
	// which must log only once in the same batch.
	dupPath := writeSnippetTestFile(t, userSnipDir, "dup.json", `{
		"Same": {"prefix": "a", "body": "1"},
		"Same": {"prefix": "b", "body": "2"},
		"Same": {"prefix": "c", "body": "3"}
	}`)
	w.reloadSnippets()
	if got := len(w.output.lines(outputApp)); got != 3 {
		t.Fatalf("outputApp line count after duplicate-name file = %d, want 3 (broken + 1 deduped dup)", got)
	}
	if err := os.Remove(dupPath); err != nil {
		t.Fatal(err)
	}
	w.reloadSnippets()

	// Switching workspaces must not clear loggedProb for unresolved user-directory errors.
	projA := t.TempDir()
	projB := t.TempDir()
	wsA, err := workspace.Open(projA, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wsA.Close() })
	wsB, err := workspace.Open(projB, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wsB.Close() })

	countErrLines := func() int {
		n := 0
		for _, line := range w.output.lines(outputApp) {
			if line.err {
				n++
			}
		}
		return n
	}

	w.wsGen++
	w.setWorkspace(wsA, w.wsGen, session.State{}, false)
	w.reloadSnippets()
	beforeSwitch := countErrLines()

	w.wsGen++
	w.closeWorkspace()
	w.setWorkspace(wsB, w.wsGen, session.State{}, false)
	w.reloadSnippets()
	if got := countErrLines(); got != beforeSwitch {
		t.Fatalf("switching workspace re-logged unresolved user snippet error: got %d err lines, want %d (lines=%+v)", got, beforeSwitch, w.output.lines(outputApp))
	}

	// Closing the workspace also retains user-directory error dedup.
	w.wsGen++
	w.closeWorkspace()
	w.reloadSnippets()
	if got := countErrLines(); got != beforeSwitch {
		t.Fatalf("closing workspace re-logged unresolved user snippet error: got %d err lines, want %d (lines=%+v)", got, beforeSwitch, w.output.lines(outputApp))
	}
}

func TestSnippetWatchFilters(t *testing.T) {
	userRootCases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{".", true, false},
		{"settings.json", false, false},
		{"settings.json", true, true},
		{"keybindings.json", false, false},
		{"keybindings.json", true, true},
		{"snippets", true, false},
		{"snippets", false, false},
		{"snippets/go.json", false, true},
		{"themes", true, true},
		{"themes/custom.json", false, true},
		{"state/recent.json", false, true},
	}
	for _, tc := range userRootCases {
		if got := watchUserDataRootIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("watchUserDataRootIgnored(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
		}
	}

	snippetsDirCases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{".", true, false},
		{"go.json", false, false},
		{"team.code-snippets", false, false},
		{"team.CODE-SNIPPETS", false, true},
		{"go.JSON", false, true},
		{".json", false, true},
		{".code-snippets", false, true},
		{"notes.txt", false, true},
		{"nested", true, true},
		{"nested/go.json", false, true},
	}
	for _, tc := range snippetsDirCases {
		if got := watchSnippetsDirIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("watchSnippetsDirIgnored(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
		}
	}

	projRootCases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{".", true, false},
		{".huncrow", true, false},
		{".huncrow", false, false},
		{".git", true, true},
		{"src", true, true},
		{"main.go", false, true},
	}
	for _, tc := range projRootCases {
		if got := watchProjectRootForHuncrowIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("watchProjectRootForHuncrowIgnored(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
		}
	}

	huncrowCases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{".", true, false},
		{"snippets", true, false},
		{"snippets", false, false},
		{"settings.json", false, true},
		{"other", true, true},
	}
	for _, tc := range huncrowCases {
		if got := watchHuncrowDirForSnippetsIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("watchHuncrowDirForSnippetsIgnored(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
		}
	}

	// Settings and keybindings events match both Path and OldPath (e.g. moved into snippets/).
	if !watchEventMatchesFile(workspace.WatchEvent{Op: workspace.Renamed, Path: "snippets/backup.json", OldPath: settingsFile}, settingsFile) {
		t.Errorf("expected settings.json rename away via OldPath to match settingsFile")
	}
	if !watchEventMatchesFile(workspace.WatchEvent{Op: workspace.Renamed, Path: settingsFile, OldPath: "tmp.json"}, settingsFile) {
		t.Errorf("expected rename into settings.json via Path to match settingsFile")
	}
	if !watchEventMatchesFile(workspace.WatchEvent{Op: workspace.Renamed, Path: "snippets/kb.json", OldPath: keybindingsFile}, keybindingsFile) {
		t.Errorf("expected keybindings.json rename away via OldPath to match keybindingsFile")
	}
	if !watchEventMatchesFile(workspace.WatchEvent{Op: workspace.Hint, Path: "."}, settingsFile) {
		t.Errorf("expected Hint on '.' to match settingsFile")
	}

	snipEvents := []struct {
		ev   workspace.WatchEvent
		want bool
	}{
		{workspace.WatchEvent{Op: workspace.Created, Path: "go.json"}, true},
		{workspace.WatchEvent{Op: workspace.Modified, Path: "global.code-snippets"}, true},
		{workspace.WatchEvent{Op: workspace.Removed, Path: "go.json"}, true},
		{workspace.WatchEvent{Op: workspace.Renamed, Path: "go.json.bak", OldPath: "go.json"}, true},
		{workspace.WatchEvent{Op: workspace.Renamed, Path: "go.json", OldPath: "tmp.txt"}, true},
		{workspace.WatchEvent{Op: workspace.Modified, Path: "team.CODE-SNIPPETS"}, false},
		{workspace.WatchEvent{Op: workspace.Modified, Path: ".json"}, false},
		{workspace.WatchEvent{Op: workspace.Modified, Path: "notes.txt"}, false},
		{workspace.WatchEvent{Op: workspace.Hint, Path: "."}, true},
		{workspace.WatchEvent{Op: workspace.Removed, Path: "."}, true},
	}
	for _, tc := range snipEvents {
		if got := watchSnippetsDirEventAffectsSnippets(tc.ev); got != tc.want {
			t.Errorf("watchSnippetsDirEventAffectsSnippets(%+v) = %t, want %t", tc.ev, got, tc.want)
		}
	}

	// Platform filename rules align with internal/snippets loader:
	// POSIX only rejects '/', Windows rejects both '/' and '\'.
	if !isSnippetFileNameForOS(`team\a.code-snippets`, "darwin") || !isSnippetFileNameForOS(`team\a.code-snippets`, "linux") {
		t.Errorf("POSIX must accept literal backslash in snippet filename")
	}
	if isSnippetFileNameForOS(`team/a.code-snippets`, "darwin") {
		t.Errorf("POSIX must reject '/' in snippet filename")
	}
	if isSnippetFileNameForOS(`team\a.code-snippets`, "windows") || isSnippetFileNameForOS(`team/a.code-snippets`, "windows") {
		t.Errorf("Windows must reject both '\\' and '/' in snippet filename")
	}
	if cleanWatchPathForOS(`team\a.code-snippets`, "darwin") != `team\a.code-snippets` {
		t.Errorf("POSIX cleanWatchPath should preserve literal backslash")
	}
	if cleanWatchPathForOS(`team\a.code-snippets`, "windows") != "team/a.code-snippets" {
		t.Errorf("Windows cleanWatchPath should normalize backslash to slash")
	}

	root := filepath.Join(t.TempDir(), "proj")
	huncrow := filepath.Join(root, ".huncrow")
	projSnip := filepath.Join(huncrow, "snippets")
	projectCases := []struct {
		name    string
		changes []workspace.Change
		want    bool
	}{
		{"degraded", []workspace.Change{{Op: workspace.Degraded}}, true},
		{"hint-root", []workspace.Change{{Op: workspace.Hint, Path: root}}, true},
		{"hint-huncrow", []workspace.Change{{Op: workspace.Hint, Path: huncrow}}, true},
		{"hint-snippets", []workspace.Change{{Op: workspace.Hint, Path: projSnip}}, true},
		{"create-huncrow", []workspace.Change{{Op: workspace.Created, Path: huncrow, IsDir: true}}, true},
		{"create-snippets-dir", []workspace.Change{{Op: workspace.Created, Path: projSnip, IsDir: true}}, true},
		{"modify-snippet-file", []workspace.Change{{Op: workspace.Modified, Path: filepath.Join(projSnip, "go.json")}}, true},
		{"ignore-uppercase-ext", []workspace.Change{{Op: workspace.Modified, Path: filepath.Join(projSnip, "team.CODE-SNIPPETS")}}, false},
		{"ignore-empty-stem", []workspace.Change{{Op: workspace.Modified, Path: filepath.Join(projSnip, ".json")}}, false},
		{"rename-away", []workspace.Change{{Op: workspace.Renamed, OldPath: filepath.Join(projSnip, "go.json"), Path: filepath.Join(root, "go.json.bak")}}, true},
		{"unrelated", []workspace.Change{{Op: workspace.Modified, Path: filepath.Join(root, "main.go")}}, false},
	}
	for _, tc := range projectCases {
		if got := changesAffectProjectSnippets(root, tc.changes); got != tc.want {
			t.Errorf("changesAffectProjectSnippets(%s) = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestSnippetCompletionExpansionReindentAndBuiltinSetting(t *testing.T) {
	userData := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "go.json", `{
		"File Header": {
			"prefix": "hdr",
			"description": "Inserts file banner",
			"body": [
				"$LINE_COMMENT ${1:main.go} line $TM_LINE_NUMBER",
				"$BLOCK_COMMENT_START body $BLOCK_COMMENT_END"
			]
		}
	}`)
	lib, problems := snippets.Load(context.Background(), snippets.Dirs{User: filepath.Join(userData, "snippets")})
	if len(problems) != 0 {
		t.Fatalf("unexpected load problems: %v", problems)
	}

	if got := resolveSnippetLanguage("app.py", ""); got != "python" {
		t.Fatalf("resolveSnippetLanguage(app.py, \"\") = %q, want \"python\"", got)
	}
	if got := resolveSnippetLanguage("run.sh", "shell"); got != "shell" {
		t.Fatalf("resolveSnippetLanguage(run.sh, shell) = %q, want \"shell\"", got)
	}

	sc := completionSnippetContext{
		lib:     lib,
		lang:    "go",
		builtin: true,
		vars: snippets.Vars{
			FilePath:     "/repo/main.go",
			LineIndex:    4,
			LineComment:  "//",
			BlockComment: [2]string{"/*", "*/"},
		},
		lineIndent: "    ",
		useTabs:    false,
		tabSize:    4,
	}
	items := buildBuiltinCompletionsWithSnippets("go", "hdr", nil, "", sc)
	var hdr *completion.Item
	for i := range items {
		if items[i].Label == "hdr" && items[i].Source == completion.FromUserSnippet {
			hdr = &items[i]
			break
		}
	}
	if hdr == nil {
		t.Fatalf("missing user snippet completion 'hdr' in %+v", items)
	}
	if hdr.Detail != "File Header" {
		t.Fatalf("hdr.Detail = %q, want \"File Header\"", hdr.Detail)
	}
	wantInsert := "// ${1:main.go} line 5\n    /* body */"
	if hdr.Insert != wantInsert {
		t.Fatalf("hdr.Insert = %q, want %q", hdr.Insert, wantInsert)
	}
	if !strings.Contains(hdr.Documentation, "Inserts file banner") || !strings.Contains(hdr.Documentation, "```") || !strings.Contains(hdr.Documentation, "// main.go line 5") {
		t.Fatalf("hdr.Documentation missing description or preview: %q", hdr.Documentation)
	}

	// Disabling editor.builtinSnippets hides built-in snippets while preserving user snippets.
	withBuiltin := buildBuiltinCompletionsWithSnippets("go", "f", nil, "", completionSnippetContext{
		lib: lib, lang: "go", builtin: true, useTabs: true, tabSize: 4,
	})
	withoutBuiltin := buildBuiltinCompletionsWithSnippets("go", "f", nil, "", completionSnippetContext{
		lib: lib, lang: "go", builtin: false, useTabs: true, tabSize: 4,
	})
	countSnippets := func(list []completion.Item) int {
		n := 0
		for _, it := range list {
			if it.Source == completion.FromSnippet || it.Source == completion.FromUserSnippet {
				n++
			}
		}
		return n
	}
	if countSnippets(withBuiltin) == 0 || countSnippets(withoutBuiltin) != 0 {
		t.Fatalf("builtin toggle failed: with=%d without=%d", countSnippets(withBuiltin), countSnippets(withoutBuiltin))
	}

	// nil Library fallback reindents built-ins when enabled, and emits none when disabled.
	fallbackOn := buildBuiltinCompletionsWithSnippets("go", "for", nil, "", completionSnippetContext{
		builtin: true, lineIndent: "  ", useTabs: false, tabSize: 2,
	})
	if countSnippets(fallbackOn) == 0 {
		t.Fatalf("expected fallback built-in snippets when lib == nil and builtin == true")
	}
	for _, it := range fallbackOn {
		if it.Source == completion.FromSnippet && strings.Contains(it.Insert, "\t") {
			t.Fatalf("fallback snippet was not reindented to spaces: %q", it.Insert)
		}
	}
	fallbackOff := buildBuiltinCompletionsWithSnippets("go", "for", nil, "", completionSnippetContext{
		builtin: false, lineIndent: "  ", useTabs: false, tabSize: 2,
	})
	if countSnippets(fallbackOff) != 0 {
		t.Fatalf("expected 0 fallback snippets when builtin == false, got %+v", fallbackOff)
	}
}

func TestSnippetPickerFilterOrderAndLevels(t *testing.T) {
	userData := t.TempDir()
	wsRoot := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "go.json", `{
		"User Plain": {"prefix": "uplain", "body": "fmt.Println($1)", "description": "simple print"},
		"User Surround": {"prefix": "uwrap", "body": "if $1 {\n\t$TM_SELECTED_TEXT\n}", "description": "wrap block"}
	}`)
	writeSnippetTestFile(t, filepath.Join(wsRoot, ".huncrow", "snippets"), "go.json", `{
		"Project Surround": {"prefix": "pwrap", "body": "func() {\n\t$SELECTION\n}()", "description": "closure"}
	}`)

	lib, problems := snippets.Load(context.Background(), snippets.Dirs{
		User:        filepath.Join(userData, "snippets"),
		ProjectRoot: wsRoot,
	})
	if len(problems) != 0 {
		t.Fatalf("unexpected load problems: %v", problems)
	}

	rows, total := filterSnippetPickerRows(lib, "go", true, snippetPickInsert, "")
	if total == 0 || len(rows) != total {
		t.Fatalf("insert rows = %d/%d", len(rows), total)
	}
	// First row should be Project level, then User level, then Builtin level.
	if rows[0].snippet.Level != snippets.LevelProject || rows[0].level != locales.SnippetsLevelProject() {
		t.Fatalf("rows[0] = %+v, want Project level first", rows[0])
	}
	if rows[1].snippet.Level != snippets.LevelUser || rows[1].level != locales.SnippetsLevelUser() {
		t.Fatalf("rows[1] = %+v, want User level after Project", rows[1])
	}
	hasBuiltin := false
	for _, r := range rows {
		if r.snippet.Level == snippets.LevelBuiltin {
			hasBuiltin = true
			break
		}
	}
	if !hasBuiltin {
		t.Fatalf("expected built-in rows when EditorBuiltinSnippets is enabled")
	}

	// Disabling built-ins omits LevelBuiltin rows while retaining Project and User.
	noBuiltinRows, _ := filterSnippetPickerRows(lib, "go", false, snippetPickInsert, "")
	if len(noBuiltinRows) != 3 {
		t.Fatalf("len(noBuiltinRows) = %d, want 3 (1 project + 2 user)", len(noBuiltinRows))
	}

	// Filtering matches Description/Name/Prefix case-insensitively.
	descFiltered, descTotal := filterSnippetPickerRows(lib, "go", true, snippetPickInsert, "CLOSURE")
	if descTotal != total || len(descFiltered) != 1 || descFiltered[0].trigger != "pwrap" {
		t.Fatalf("description filter = %+v (total %d), want [pwrap]", descFiltered, descTotal)
	}

	// Surround mode only retains snippets referencing TM_SELECTED_TEXT / SELECTION.
	surrRows, surrTotal := filterSnippetPickerRows(lib, "go", false, snippetPickSurround, "")
	if surrTotal != 2 || len(surrRows) != 2 {
		t.Fatalf("surround rows = %+v, want 2 (pwrap, uwrap)", surrRows)
	}
	if surrRows[0].trigger != "pwrap" || surrRows[1].trigger != "uwrap" {
		t.Fatalf("surround order = [%s, %s], want [pwrap, uwrap]", surrRows[0].trigger, surrRows[1].trigger)
	}
}

func TestSnippetApplySurroundAndMultiCursor(t *testing.T) {
	wsRoot := t.TempDir()
	path := filepath.Join(wsRoot, "main.go")
	ws, err := workspace.Open(wsRoot, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })

	// 1. Surround mode expands TM_SELECTED_TEXT and collapses multiple cursors to primary selection.
	tab := makeEditorTab(1, path, "func a() {\n\tfoo\n\tbar\n}\n")
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.stopSnippets)
	w.ws = ws
	w.set.EditorInsertSpaces = false
	w.set.EditorTabSize = 4

	fooStart := strings.Index(tab.st.Buffer.String(), "foo")
	barStart := strings.Index(tab.st.Buffer.String(), "bar")
	// In editor selections, the last element is primary if ordered newest last? SetSelections sets primary to first or last?
	// Let's verify using st.Selection() directly after SetSelections so we assert against actual primary!
	tab.st.SetSelections(
		editor.Selection{Anchor: barStart, Head: barStart + 3},
		editor.Selection{Anchor: fooStart, Head: fooStart + 3},
	)
	primary := tab.st.Selection()
	primaryText := tab.st.Buffer.Snapshot().Slice(min(primary.Anchor, primary.Head), max(primary.Anchor, primary.Head))

	surroundSnip := snippets.Snippet{
		Name:     "Wrap If",
		Prefixes: []string{"ifw"},
		Body:     "if ${1:cond} {\n\t$TM_SELECTED_TEXT\n}",
	}
	w.applyPickedSnippet(tab, surroundSnip, snippetPickSurround)

	gotText := tab.st.Buffer.String()
	if !strings.Contains(gotText, "if cond {\n\t\t"+primaryText+"\n\t}") {
		t.Fatalf("surround result unexpected:\n%s", gotText)
	}
	if len(tab.st.Selections()) != 1 {
		t.Fatalf("surround with TM_SELECTED_TEXT left %d selections, want 1 collapsed primary", len(tab.st.Selections()))
	}

	// 2. Non-selection snippet preserves multi-cursor insertion across all selections.
	tab2 := makeEditorTab(2, path, "one\ntwo\n")
	w2 := setupSplitWorkbench(tab2)
	t.Cleanup(w2.stopSnippets)
	oneEnd := 3
	twoEnd := len("one\ntwo")
	tab2.st.SetSelections(
		editor.Selection{Anchor: oneEnd, Head: oneEnd},
		editor.Selection{Anchor: twoEnd, Head: twoEnd},
	)
	if tabHasNonEmptySelection(tab2) {
		t.Fatalf("tabHasNonEmptySelection should be false when primary cursor is empty")
	}

	plainSnip := snippets.Snippet{
		Name:     "Append",
		Prefixes: []string{"app"},
		Body:     "($1)",
	}
	w2.applyPickedSnippet(tab2, plainSnip, snippetPickInsert)
	if got := tab2.st.Buffer.String(); got != "one()\ntwo()\n" {
		t.Fatalf("multi-cursor insert = %q, want %q", got, "one()\ntwo()\n")
	}

	// 3. Action, command palette, menu, and read-only gating checks.
	if actionNames[actionSnippetsInsert] == nil || actionNames[actionSnippetsSurround] == nil {
		t.Fatalf("expected snippet actions to be registered in actionNames")
	}
	cmds := w2.commands()
	if cmds[actionSnippetsInsert] == nil || cmds[actionSnippetsSurround] == nil {
		t.Fatalf("expected snippet actions to be registered in commands()")
	}
	menu := w2.snippetMenuEntries(tab2)
	if len(menu) != 2 || menu[0].Disabled || !menu[1].Disabled {
		t.Fatalf("snippetMenuEntries on empty selection = %+v, want insert enabled + surround disabled", menu)
	}
	tab2.st.ReadOnly = true
	if canInsertSnippetTab(tab2) || len(w2.snippetMenuEntries(tab2)) != 0 {
		t.Fatalf("read-only tab should disable snippet insertion and omit writable menu entries")
	}
}

func TestSnippetSettingsAndVSCodeImportWiring(t *testing.T) {
	s := settings.Defaults()
	if !s.EditorBuiltinSnippets {
		t.Fatalf("Defaults().EditorBuiltinSnippets = false, want true")
	}
	if ptr := boolSetting(&s, "editor.builtinSnippets"); ptr != &s.EditorBuiltinSnippets {
		t.Fatalf("boolSetting(editor.builtinSnippets) returned wrong pointer")
	}
	if _, ok := settingTexts["editor.builtinSnippets"]; !ok {
		t.Fatalf("settingTexts missing editor.builtinSnippets")
	}

	// VS Code preview/selection/label wiring
	preview := vscodeimport.Preview{Snippets: 2}
	if got := availableImportParts(preview); got != (vscodeimport.Parts{Snippets: true}) {
		t.Fatalf("availableImportParts(Snippets:2) = %+v", got)
	}
	st := vsCodeImportState{
		source:  &vscodeimport.Source{},
		preview: preview,
		parts:   vscodeimport.Parts{Snippets: true},
	}
	if !st.canImport() || st.selectedParts() != (vscodeimport.Parts{Snippets: true}) {
		t.Fatalf("expected Snippets import to be enabled and selectable")
	}
	if got := vsCodeImportPartLabel(vscodeimport.PartSnippets); got == "" || got == string(vscodeimport.PartSnippets) {
		t.Fatalf("vsCodeImportPartLabel(PartSnippets) = %q, want localized label", got)
	}

	// End-to-end VS Code snippets import into UserData/snippets + Workbench reload
	userData := t.TempDir()
	vsCodeUser := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(vsCodeUser, "snippets"), "rust.json", `{
		"Imported Rust": {"prefix": "vscfn", "body": "fn $1() {}"}
	}`)
	src, err := vscodeimport.Read(context.Background(), vscodeimport.Install{
		Name:    "Visual Studio Code",
		UserDir: vsCodeUser,
	}, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	res := vscodeimport.Import(context.Background(), src, vscodeimport.Parts{Snippets: true}, vscodeimport.Targets{
		SnippetsDir: w.snippetsDir(),
	}, runtime.GOOS)
	if res.SnippetsAdded != 1 || len(res.Errors) != 0 {
		t.Fatalf("vscodeimport.Import result = %+v, want SnippetsAdded=1", res)
	}

	w.reloadSnippets()
	found := false
	for _, sn := range w.snippetLibrary().For("rust", false) {
		if slices.Contains(sn.Prefixes, "vscfn") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("imported VS Code snippet 'vscfn' not present after reloadSnippets()")
	}
}

type fakeAppWatcher struct {
	dir     string
	opts    workspace.WatchOptions
	batches chan []workspace.WatchEvent
	errs    chan error
	closed  chan struct{}
	once    sync.Once
}

func newFakeAppWatcher(dir string, opts workspace.WatchOptions) *fakeAppWatcher {
	return &fakeAppWatcher{
		dir:     dir,
		opts:    opts,
		batches: make(chan []workspace.WatchEvent, 16),
		errs:    make(chan error, 4),
		closed:  make(chan struct{}),
	}
}

func (f *fakeAppWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.closed:
		return nil, io.EOF
	case err := <-f.errs:
		return nil, err
	case batch := <-f.batches:
		return batch, nil
	}
}

func (f *fakeAppWatcher) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeAppWatcher) send(events ...workspace.WatchEvent) {
	f.batches <- events
}

func (f *fakeAppWatcher) emitErr(err error) {
	f.errs <- err
}

func (f *fakeAppWatcher) waitClosed(t *testing.T, updates <-chan func()) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-f.closed:
			return
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for fake watcher %q to close", f.dir)
		}
	}
}

type fakeWatchRegistry struct {
	mu        sync.Mutex
	calls     []*fakeAppWatcher
	callCount map[string]int
	holdReady map[string]chan struct{}
	failNext  map[string][]error
	byDir     map[string]chan *fakeAppWatcher
	checkDisk bool
}

func newFakeWatchRegistry(checkDisk bool) *fakeWatchRegistry {
	return &fakeWatchRegistry{
		callCount: make(map[string]int),
		holdReady: make(map[string]chan struct{}),
		failNext:  make(map[string][]error),
		byDir:     make(map[string]chan *fakeAppWatcher),
		checkDisk: checkDisk,
	}
}

func (r *fakeWatchRegistry) dirChan(dir string) chan *fakeAppWatcher {
	clean := filepath.Clean(dir)
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := r.byDir[clean]
	if ch == nil {
		ch = make(chan *fakeAppWatcher, 16)
		r.byDir[clean] = ch
	}
	return ch
}

func (r *fakeWatchRegistry) setGate(dir string, ch chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holdReady[filepath.Clean(dir)] = ch
}

func (r *fakeWatchRegistry) pushErr(dir string, errs ...error) {
	clean := filepath.Clean(dir)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failNext[clean] = append(r.failNext[clean], errs...)
}

func (r *fakeWatchRegistry) callsFor(dir string) int {
	clean := filepath.Clean(dir)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.callCount[clean]
}

func (r *fakeWatchRegistry) watchFunc() workspace.WatchFunc {
	return func(ctx context.Context, dir string, opts workspace.WatchOptions) (workspace.Watcher, error) {
		clean := filepath.Clean(dir)
		r.mu.Lock()
		r.callCount[clean]++
		gate := r.holdReady[clean]
		delete(r.holdReady, clean)
		var injected error
		if q := r.failNext[clean]; len(q) > 0 {
			injected = q[0]
			r.failNext[clean] = q[1:]
		}
		r.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if injected != nil {
			return nil, injected
		}
		if r.checkDisk {
			if _, err := os.Stat(clean); err != nil {
				return nil, err
			}
		}
		fw := newFakeAppWatcher(clean, opts)
		r.mu.Lock()
		r.calls = append(r.calls, fw)
		ch := r.byDir[clean]
		if ch == nil {
			ch = make(chan *fakeAppWatcher, 16)
			r.byDir[clean] = ch
		}
		r.mu.Unlock()
		ch <- fw
		return fw, nil
	}
}

func (r *fakeWatchRegistry) waitWatch(t *testing.T, updates <-chan func(), dir string) *fakeAppWatcher {
	t.Helper()
	want := filepath.Clean(dir)
	ch := r.dirChan(want)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case fw := <-ch:
			return fw
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for watcher on %q", want)
			return nil
		}
	}
}

func drainAllUpdates(t *testing.T, updates <-chan func()) int {
	t.Helper()
	count := 0
	for {
		select {
		case fn := <-updates:
			fn()
			count++
		default:
			return count
		}
	}
}

func waitUntil(t *testing.T, updates <-chan func(), cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out waiting for %s", desc)
		}
		select {
		case fn := <-updates:
			fn()
			drainAllUpdates(t, updates)
		case <-time.After(min(remaining, 20*time.Millisecond)):
		}
	}
}

func hasSnippetPrefix(lib *snippets.Library, lang, prefix string, builtin bool) bool {
	if lib == nil {
		return false
	}
	for _, s := range lib.For(lang, builtin) {
		if slices.Contains(s.Prefixes, prefix) {
			return true
		}
	}
	return false
}

func TestSnippetDualNonRecursiveUserDataWatchAndReadyReload(t *testing.T) {
	userData := t.TempDir()
	userSnipDir := filepath.Join(userData, "snippets")
	if err := os.MkdirAll(filepath.Join(userData, "themes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userData, settingsFile), []byte(`{"editor.tabSize":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userData, keybindingsFile), []byte(`[{"key":"ctrl+alt+1","command":"snippets.insert"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := newFakeWatchRegistry(true)
	rootGate := make(chan struct{})
	reg.setGate(userData, rootGate)

	w := New(Options{UserData: userData, Watcher: reg.watchFunc()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }

	if w.set.EditorTabSize != 2 {
		t.Fatalf("initial EditorTabSize = %d, want 2", w.set.EditorTabSize)
	}
	if got := w.shortcut(actionSnippetsInsert).Text; got == "" {
		t.Fatalf("expected custom shortcut from keybindings.json to load at startup")
	}

	// Simulate Attach starting watchSettings + initial reloadSnippets concurrently.
	w.watchSettings()
	w.reloadSnippets()
	waitUntil(t, updates, func() bool { return w.snippetLibrary() != nil }, "initial reload before watch ready")

	// External edit happens AFTER initial load finished and BEFORE root watch finishes registering.
	writeSnippetTestFile(t, userSnipDir, "go.json", `{
		"racewin": {"prefix": "racewin", "body": "win()"}
	}`)

	// Unblock UserData root watch registration: must be non-recursive and trigger reload + snippets sub-watch.
	close(rootGate)
	rootWatch := reg.waitWatch(t, updates, userData)
	if rootWatch.opts.Recursive {
		t.Fatalf("UserData root watch Recursive = true, want false")
	}
	if !rootWatch.opts.Ignore("themes/custom.json", false) || !rootWatch.opts.Ignore("state", true) {
		t.Fatalf("UserData root watch must ignore unrelated subdirectories")
	}
	if rootWatch.opts.Ignore("snippets", true) || rootWatch.opts.Ignore(settingsFile, false) || rootWatch.opts.Ignore(keybindingsFile, false) {
		t.Fatalf("UserData root watch must allow snippets dir, settings.json, and keybindings.json")
	}

	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "racewin", false) }, "watch-ready reload picking up racewin")
	snipWatch := reg.waitWatch(t, updates, userSnipDir)
	if snipWatch.opts.Recursive {
		t.Fatalf("snippets sub-watch Recursive = true, want false")
	}
	if !snipWatch.opts.Ignore("team.CODE-SNIPPETS", false) || !snipWatch.opts.Ignore(".json", false) || snipWatch.opts.Ignore("go.json", false) {
		t.Fatalf("snippets sub-watch Ignore did not match loader rules")
	}

	// Removing snippets dir stops sub-watch and clears user snippets; recreating starts a new non-recursive sub-watch.
	if err := os.RemoveAll(userSnipDir); err != nil {
		t.Fatal(err)
	}
	rootWatch.send(workspace.WatchEvent{Op: workspace.Removed, Path: "snippets", IsDir: true})
	waitUntil(t, updates, func() bool { return !hasSnippetPrefix(w.snippetLibrary(), "go", "racewin", false) }, "clearing user snippets after dir removal")
	snipWatch.waitClosed(t, updates)

	// Create the directory on disk (matching OS behavior when Created fires), then gate the
	// new sub-watch so py.json is written before sub-watch finishes registering.
	if err := os.MkdirAll(userSnipDir, 0o700); err != nil {
		t.Fatal(err)
	}
	subGate := make(chan struct{})
	reg.setGate(userSnipDir, subGate)
	rootWatch.send(workspace.WatchEvent{Op: workspace.Created, Path: "snippets", IsDir: true})
	writeSnippetTestFile(t, userSnipDir, "python.json", `{
		"pyready": {"prefix": "pyready", "body": "pass"}
	}`)
	close(subGate)
	snipWatch2 := reg.waitWatch(t, updates, userSnipDir)
	if snipWatch2.opts.Recursive {
		t.Fatalf("recreated snippets sub-watch Recursive = true, want false")
	}
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "python", "pyready", false) }, "recreated snippets sub-watch ready reload")

	// Replacing snippets dir on disk emits Removed '.' on sub-watch and Created on root -> reloads replaced content.
	writeSnippetTestFile(t, userSnipDir, "python.json", `{
		"pyreplaced": {"prefix": "pyreplaced", "body": "replaced()"}
	}`)
	snipWatch2.send(workspace.WatchEvent{Op: workspace.Removed, Path: ".", IsDir: true})
	snipWatch2.emitErr(io.EOF)
	rootWatch.send(
		workspace.WatchEvent{Op: workspace.Removed, Path: "snippets", IsDir: true},
		workspace.WatchEvent{Op: workspace.Created, Path: "snippets", IsDir: true},
	)
	_ = reg.waitWatch(t, updates, userSnipDir)
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "python", "pyreplaced", false) }, "replaced snippets reload")

	// Moving settings.json and keybindings.json into snippets/ via FileRename matches OldPath and reloads defaults.
	if err := os.Remove(filepath.Join(userData, settingsFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(userData, keybindingsFile)); err != nil {
		t.Fatal(err)
	}
	rootWatch.send(
		workspace.WatchEvent{Op: workspace.Renamed, Path: "snippets/backup.json", OldPath: settingsFile},
		workspace.WatchEvent{Op: workspace.Renamed, Path: "snippets/kb.json", OldPath: keybindingsFile},
	)
	waitUntil(t, updates, func() bool {
		return w.set.EditorTabSize == settings.Defaults().EditorTabSize && w.shortcut(actionSnippetsInsert).Text == ""
	}, "settings and keybindings reset after rename away via OldPath")
}

func TestSnippetProjectWatchIndependentOfTreeExcludeAndDegraded(t *testing.T) {
	userData := t.TempDir()
	wsDir := t.TempDir()

	reg := newFakeWatchRegistry(true)
	ws, err := workspace.Open(wsDir, workspace.Options{
		Exclude: []string{".huncrow"},
		Watcher: reg.watchFunc(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	wsRoot := ws.Root()

	w := New(Options{UserData: userData, Watcher: reg.watchFunc()})
	t.Cleanup(w.shutdown)
	w.set.FilesExclude = []string{".huncrow"}
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }

	// Keep file tree completely collapsed (w.tree.state.Open empty).
	w.wsGen++
	w.setWorkspace(ws, w.wsGen, session.State{}, false)

	// One non-recursive projRoot watch on wsRoot ignoring everything except .huncrow, plus ws.Watch recursive watch.
	projRootWatch := reg.waitWatch(t, updates, wsRoot)
	var wsRecursiveWatch *fakeAppWatcher
	if projRootWatch.opts.Recursive {
		wsRecursiveWatch = projRootWatch
		projRootWatch = reg.waitWatch(t, updates, wsRoot)
	} else {
		wsRecursiveWatch = reg.waitWatch(t, updates, wsRoot)
	}
	if projRootWatch.opts.Recursive || !wsRecursiveWatch.opts.Recursive {
		t.Fatalf("expected one non-recursive projRootWatch and one recursive ws watch, got %v / %v", projRootWatch.opts.Recursive, wsRecursiveWatch.opts.Recursive)
	}
	if projRootWatch.opts.Ignore(".huncrow", true) {
		t.Fatalf("projRootWatch must not ignore .huncrow even when excluded by files.exclude")
	}

	// Simulate ws.Watch hitting ErrWatchLimit and degrading while file tree stays collapsed.
	wsRecursiveWatch.emitErr(workspace.ErrWatchLimit)
	wsHintsWatch := reg.waitWatch(t, updates, wsRoot)
	wsHintsWatch.emitErr(workspace.ErrWatchLimit)
	waitUntil(t, updates, func() bool { return w.degraded }, "workspace watch degraded")

	// Create .huncrow/snippets/go.json before .huncrow watch finishes registering.
	huncrowDir := filepath.Join(wsRoot, ".huncrow")
	projSnipDir := filepath.Join(huncrowDir, "snippets")
	huncrowGate := make(chan struct{})
	reg.setGate(huncrowDir, huncrowGate)
	writeSnippetTestFile(t, projSnipDir, "go.json", `{
		"proj1": {"prefix": "proj1", "body": "p1()"}
	}`)
	projRootWatch.send(workspace.WatchEvent{Op: workspace.Created, Path: ".huncrow", IsDir: true})
	close(huncrowGate)

	huncrowWatch := reg.waitWatch(t, updates, huncrowDir)
	snipWatch := reg.waitWatch(t, updates, projSnipDir)
	if huncrowWatch.opts.Recursive || snipWatch.opts.Recursive {
		t.Fatalf("project snippet watches must be non-recursive")
	}
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "proj1", false) }, "initial project snippet load despite exclude and degraded")

	// In-place modification of existing snippet file while tree is collapsed triggers reload.
	writeSnippetTestFile(t, projSnipDir, "go.json", `{
		"proj2": {"prefix": "proj2", "body": "p2()"}
	}`)
	snipWatch.send(workspace.WatchEvent{Op: workspace.Modified, Path: "go.json"})
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "proj2", false) }, "project snippet hot-reload while tree collapsed and degraded")

	// Removing .huncrow clears project snippets.
	if err := os.RemoveAll(huncrowDir); err != nil {
		t.Fatal(err)
	}
	projRootWatch.send(workspace.WatchEvent{Op: workspace.Removed, Path: ".huncrow", IsDir: true})
	waitUntil(t, updates, func() bool { return !hasSnippetPrefix(w.snippetLibrary(), "go", "proj2", false) }, "clearing project snippets on .huncrow removal")
}

func TestSnippetWorkspaceSwitchInvalidationAndCompletionStaleness(t *testing.T) {
	userData := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()

	writeSnippetTestFile(t, filepath.Join(projA, ".huncrow", "snippets"), "go.json", `{
		"ProjA Only": {"prefix": "proja", "body": "fromProjA()"}
	}`)
	writeSnippetTestFile(t, filepath.Join(projB, ".huncrow", "snippets"), "go.json", `{
		"ProjB Only": {"prefix": "projb", "body": "fromProjB()"}
	}`)

	wsA, err := workspace.Open(projA, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wsA.Close() })
	wsB, err := workspace.Open(projB, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wsB.Close() })

	tab := makeEditorTab(1, filepath.Join(wsA.Root(), "main.go"), "package main\nfunc f() {\n\tproja\n\tfor\n}\n")
	w := setupSplitWorkbench(tab)
	w.opts.UserData = userData
	t.Cleanup(w.shutdown)

	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }

	w.wsGen++
	w.setWorkspace(wsA, w.wsGen, session.State{}, false)
	w.reloadSnippets()
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "proja", false) }, "projA snippets loaded")
	drainAllUpdates(t, updates)

	// 1. Trigger an explicit completion in Project A and capture its callback before running it.
	offsetA := strings.Index(tab.st.Buffer.String(), "proja") + len("proja")
	tab.st.Select(offsetA, offsetA)
	verA := tab.st.Buffer.Version()
	w.requestCompletion(tab, editor.CompletionRequest{Offset: offsetA, Prefix: "proja", Version: verA, Explicit: true})
	var pendingA []func()
	for len(pendingA) == 0 {
		select {
		case fn := <-updates:
			pendingA = append(pendingA, fn)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for projA completion update")
		}
	}
	// Drain any extra queued callbacks into pendingA so none are missed, without executing them before the switch.
	for {
		select {
		case fn := <-updates:
			pendingA = append(pendingA, fn)
		default:
			goto switched
		}
	}
switched:

	// Close Project A synchronously via closeWorkspace -> Project A snippets immediately disappear before switching/reloading.
	w.wsGen++
	w.closeWorkspace()
	if hasSnippetPrefix(w.snippetLibrary(), "go", "proja", false) {
		t.Fatalf("stale Project A snippets remained visible immediately after closeWorkspace")
	}
	w.setWorkspace(wsB, w.wsGen, session.State{}, false)

	// Immediately after switching root, Project A snippets must no longer be visible to library/picker.
	if hasSnippetPrefix(w.snippetLibrary(), "go", "proja", false) {
		t.Fatalf("stale Project A snippets remained visible immediately after workspace switch")
	}
	rows, _ := filterSnippetPickerRows(w.snippetLibrary(), "go", true, snippetPickInsert, "proja")
	if len(rows) != 0 {
		t.Fatalf("picker exposed stale Project A snippets after switch: %+v", rows)
	}

	// Running all captured pre-switch callbacks (including the in-flight Project A completion) must be ignored.
	for _, fn := range pendingA {
		fn()
	}
	tab.st.Run(editor.Tab)
	if strings.Contains(tab.st.Buffer.String(), "fromProjA()") {
		t.Fatalf("stale in-flight Project A completion was applied after workspace switch: %q", tab.st.Buffer.String())
	}

	// 2. Open built-in completion popup, then disable editor.builtinSnippets via applySettings -> revokes popup & rejects in-flight.
	w.reloadSnippets()
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "projb", false) }, "projB snippets loaded")
	drainAllUpdates(t, updates)

	forOffset := strings.Index(tab.st.Buffer.String(), "\tfor") + len("\tfor")
	tab.st.Select(forOffset, forOffset)
	verFor := tab.st.Buffer.Version()
	w.requestCompletion(tab, editor.CompletionRequest{Offset: forOffset, Prefix: "for", Version: verFor, Explicit: true})
	waitUntil(t, updates, func() bool { return tab.comp.hasSnippetStamp }, "built-in completion popup stamp")

	// Start a second in-flight completion while builtinSnippets is still true, capture callbacks without running them.
	w.requestCompletion(tab, editor.CompletionRequest{Offset: forOffset, Prefix: "for", Version: verFor, Explicit: true})
	var pendingBuiltin []func()
	select {
	case fn := <-updates:
		pendingBuiltin = append(pendingBuiltin, fn)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight built-in completion callback")
	}
	for {
		select {
		case fn := <-updates:
			pendingBuiltin = append(pendingBuiltin, fn)
		default:
			goto disableBuiltin
		}
	}
disableBuiltin:

	// Turn off editor.builtinSnippets -> open popup must be revoked immediately, snippetLib released, and in-flight rejected.
	nextSettings := w.set
	nextSettings.EditorBuiltinSnippets = false
	w.applySettings(nextSettings)
	if tab.comp.hasSnippetStamp || tab.comp.snippetLib != nil {
		t.Fatalf("open completion popup was not revoked or snippetLib not cleared when editor.builtinSnippets became false: hasStamp=%t lib=%v", tab.comp.hasSnippetStamp, tab.comp.snippetLib)
	}
	beforeTab := tab.st.Buffer.String()
	tab.st.Run(editor.Tab)
	if tab.st.Buffer.String() != beforeTab && strings.Contains(tab.st.Buffer.String(), "range") {
		t.Fatalf("revoked built-in completion still accepted on Tab: %q", tab.st.Buffer.String())
	}

	for _, fn := range pendingBuiltin {
		fn()
	}
	if tab.comp.hasSnippetStamp {
		t.Fatalf("stale in-flight completion with builtin=true re-opened popup after builtin=false")
	}
}

func TestSnippetExpandRealMyGoParseSnippetAndFallbacks(t *testing.T) {
	// 1. Representative snippet bodies from B40-1 must all parse cleanly with real editor.ParseSnippet.
	vars := snippets.Vars{
		FilePath:      filepath.Join("/repo", "src", "some.test.go"),
		WorkspaceRoot: "/repo",
		CurrentLine:   "  some.test.go",
		CurrentWord:   "some.test.go",
		LineIndex:     4,
		SelectedText:  "sel${1}\\\r\n}",
		Clipboard:     "clip$2\\}\r\n",
		LineComment:   "//",
		BlockComment:  [2]string{"/*", "*/"},
		Now:           time.Date(2024, 2, 29, 13, 5, 7, 0, time.UTC),
		Rand:          bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}),
	}
	bodies := []struct {
		name string
		body string
	}{
		{"plain", "main {\r\n\t$0\r\n}"},
		{"variables", "$LINE_COMMENT $TM_FILENAME:$TM_LINE_NUMBER $RANDOM $UUID $TM_SELECTED_TEXT $CLIPBOARD"},
		{"choices", "${1|one,two,three|} ${2|a\\,b\\|c\\\\d$SELECTION,ignored|} $2"},
		{"nested", "${CLIPBOARD:${1:Hi ${2:${TM_CURRENT_WORD:there}}} $3 \\}} ${1:foo ${2:bar} $3 ${4|a,b|}}"},
		{"transforms", "${TM_CURRENT_WORD/(.*)\\..+$/$1/} ${TM_CURRENT_WORD/([a-z]+)/${1:/upcase}/} ${TM_CURRENT_WORD/(a)?(b)/${1:+p}-${1:-m}-${1:?y:n}-${2:-o}/}"},
		{"unknown-vars", "$X ${Y} $X ${Z:ignored} ${2:foo ${3:bar}} $1"},
		{"special-chars", "\\$WORD \\} \\\\ \\q $1 ${1:val\\}ue}"},
		{"malformed-syntax", "${1|a,b} ${1|x,,y|} ${2147483648:x} $2147483648 $-2 ${} ${CLIPBOARD:open $3"},
		{"invalid-utf8", "\xff $CLIPBOARD"},
	}
	for _, tc := range bodies {
		for _, useTabs := range []bool{false, true} {
			out := snippets.Reindent(snippets.Expand(tc.body, vars), "  ", useTabs, 2)
			snip, err := editor.ParseSnippet(out)
			if err != nil {
				t.Fatalf("%s (useTabs=%t): editor.ParseSnippet(%q) failed: %v", tc.name, useTabs, out, err)
			}
			if snip == nil {
				t.Fatalf("%s (useTabs=%t): editor.ParseSnippet returned nil", tc.name, useTabs)
			}
		}
	}

	// 2. Same-trigger user and built-in snippets both appear in mergeCompletions, with user snippet ranked first.
	userData := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "go.json", `{
		"User Error Check": {"prefix": "iferr", "body": "if err != nil {\n\treturn fmt.Errorf(\"$1: %w\", err)\n}"},
		"User If Custom": {"prefix": "ifz", "body": "if ${1:cond} {\n\t$0\n}"}
	}`)
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "java.json", `{
		"Main Method": {"prefix": "psvm", "body": "public static void main(String[] args) {\n\t$0\n}"}
	}`)
	lib, problems := snippets.Load(context.Background(), snippets.Dirs{User: filepath.Join(userData, "snippets")})
	if len(problems) != 0 {
		t.Fatalf("unexpected load problems: %v", problems)
	}

	builtin := buildBuiltinCompletionsWithSnippets("go", "if", nil, "", completionSnippetContext{
		lib: lib, lang: "go", builtin: true, useTabs: true, tabSize: 4,
	})
	req := editor.CompletionRequest{Offset: 2, Prefix: "if", Explicit: true}
	start, edItems, meta := mergeCompletions("go", "if", req, nil, builtin, completionLimit)
	if start != 0 || len(edItems) == 0 {
		t.Fatalf("mergeCompletions returned start=%d items=%+v", start, edItems)
	}
	if edItems[0].Label != "ifz" && edItems[0].Label != "iferr" {
		t.Fatalf("expected user snippet to rank before built-ins, got first=%+v", edItems[0])
	}
	userIferrIdx, builtinIferrIdx, builtinIfIdx := -1, -1, -1
	for i, it := range edItems {
		m := meta[completionMetaKeyFor(it)]
		if it.Label == "iferr" {
			switch m.source {
			case completion.FromUserSnippet:
				userIferrIdx = i
				if it.Detail != "User Error Check" {
					t.Fatalf("user 'iferr' Detail = %q, want \"User Error Check\"", it.Detail)
				}
			case completion.FromSnippet:
				builtinIferrIdx = i
			}
		}
		if it.Label == "if" && m.source == completion.FromSnippet {
			builtinIfIdx = i
		}
	}
	if userIferrIdx < 0 || builtinIferrIdx < 0 {
		t.Fatalf("expected both user and built-in 'iferr' items, got user=%d builtin=%d in %+v", userIferrIdx, builtinIferrIdx, edItems)
	}
	if userIferrIdx > builtinIferrIdx {
		t.Fatalf("expected user 'iferr' (%d) to rank before built-in 'iferr' (%d)", userIferrIdx, builtinIferrIdx)
	}
	if builtinIfIdx < 0 || userIferrIdx > builtinIfIdx {
		t.Fatalf("expected user 'iferr' (%d) to rank before built-in 'if' (%d)", userIferrIdx, builtinIfIdx)
	}

	// Accepting user 'iferr' via editor inserts the user snippet body.
	st := &editor.State{Buffer: editor.NewBuffer("if")}
	st.Select(2, 2)
	st.ShowCompletions(start, []editor.Completion{edItems[userIferrIdx]})
	st.Run(editor.Tab)
	if !strings.Contains(st.Buffer.String(), "fmt.Errorf") {
		t.Fatalf("accepted 'iferr' did not insert user snippet: %q", st.Buffer.String())
	}

	// 3. Empty completionLanguageForPath falls back to snippets.LanguageForPath for .java files.
	if got := completionLanguageForPath("Main.java", ""); got != "" {
		t.Fatalf("completionLanguageForPath(Main.java, \"\") = %q, want \"\"", got)
	}
	javaLang := resolveSnippetLanguage("Main.java", completionLanguageForPath("Main.java", ""))
	if javaLang != "java" {
		t.Fatalf("resolveSnippetLanguage(Main.java) = %q, want \"java\"", javaLang)
	}
	javaBuiltins := buildBuiltinCompletionsWithSnippets("", "ps", nil, "", completionSnippetContext{
		lib: lib, lang: javaLang, builtin: true, useTabs: false, tabSize: 4,
	})
	_, javaEdItems, javaMeta := mergeCompletions("", "ps", editor.CompletionRequest{Offset: 2, Prefix: "ps", Explicit: true}, nil, javaBuiltins, completionLimit)
	if len(javaEdItems) != 1 || javaEdItems[0].Label != "psvm" || javaMeta[completionMetaKeyFor(javaEdItems[0])].source != completion.FromUserSnippet {
		t.Fatalf("Java fallback completions = %+v (meta=%+v), want single user snippet 'psvm'", javaEdItems, javaMeta)
	}

	// 4. Legitimate empty snippet expansion (e.g. "$TM_SELECTED_TEXT") must NOT be replaced by trigger Label.
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "go.json", `{
		"Empty Selected": {"prefix": "emptywrap", "body": "$TM_SELECTED_TEXT"}
	}`)
	emptyLib, _ := snippets.Load(context.Background(), snippets.Dirs{User: filepath.Join(userData, "snippets")})
	emptyBuiltins := buildBuiltinCompletionsWithSnippets("go", "emptywrap", nil, "", completionSnippetContext{
		lib: emptyLib, lang: "go", builtin: false, useTabs: true, tabSize: 4,
	})
	emptyStart, emptyItems, _ := mergeCompletions("go", "emptywrap", editor.CompletionRequest{Offset: 9, Prefix: "emptywrap", Explicit: true}, nil, emptyBuiltins, completionLimit)
	if len(emptyItems) != 1 {
		t.Fatalf("empty expansion merge items = %+v, want 1 item", emptyItems)
	}
	if emptyItems[0].Insert != "" || emptyItems[0].Snippet == nil || emptyItems[0].Snippet.Text() != "" {
		t.Fatalf("empty expansion was replaced or invalid: Insert=%q Snippet=%+v", emptyItems[0].Insert, emptyItems[0].Snippet)
	}
	stEmpty := &editor.State{Buffer: editor.NewBuffer("emptywrap")}
	stEmpty.Select(9, 9)
	stEmpty.ShowCompletions(emptyStart, emptyItems)
	stEmpty.Run(editor.Tab)
	if got := stEmpty.Buffer.String(); got != "" {
		t.Fatalf("accepting empty-expansion snippet left %q, want empty string", got)
	}
}

func TestSnippetMidWordCurrentWordAndSelectionClipboard(t *testing.T) {
	userData := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(userData, "snippets"), "go.json", `{
		"Mid Word": {"prefix": "fo", "body": "$TM_CURRENT_WORD"},
		"Uses Clipboard": {"prefix": "clipreal", "body": "$CLIPBOARD"},
		"Plain Clipboard Text": {"prefix": "clipplain", "body": "CLIPBOARD \\$CLIPBOARD ${1|$CLIPBOARD,x|} ${SELECTION/(.*)/$CLIPBOARD/} ${1:${CLIPBOARD}"},
		"No Clipboard": {"prefix": "noclip", "body": "plain()"}
	}`)

	// 1. Mid-word completion at fo|obar expands TM_CURRENT_WORD to full word "foobar".
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "main.go"), "  foobar")
	w := setupSplitWorkbench(tab)
	w.opts.UserData = userData
	t.Cleanup(w.shutdown)

	clipReads := 0
	clipVal := "clipboard-v1"
	w.readClipboardFn = func() string {
		clipReads++
		return clipVal
	}
	w.reloadSnippets()

	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	offsetMid := len("  fo")
	tab.st.Select(offsetMid, offsetMid)
	w.requestCompletion(tab, editor.CompletionRequest{Offset: offsetMid, Prefix: "fo", Version: tab.st.Buffer.Version(), Explicit: true})
	takeUpdate(t, updates)()
	if clipReads != 1 {
		t.Fatalf("expected 1 clipboard read for Go library containing $CLIPBOARD, got %d", clipReads)
	}
	tab.st.Run(editor.Tab)
	if got := tab.st.Buffer.String(); got != "  foobarobar" {
		t.Fatalf("mid-word completion TM_CURRENT_WORD = %q, want \"  foobarobar\" (full word 'foobar' at cursor)", got)
	}

	// Optional 1: repeated completions on the same immutable library hit clipboardUse cache on main thread,
	// while still reading fresh clipboard content each time when needed.
	cachedBefore := w.snippets.clipboardUse[clipboardUseKey{lang: "go", builtin: w.set.EditorBuiltinSnippets}]
	if !cachedBefore || w.snippets.clipboardUseLib != w.snippetLibrary() {
		t.Fatalf("expected clipboard usage cache to record go=true for current library")
	}
	clipVal = "clipboard-v2"
	tab.st.Buffer.Set("  clipreal")
	tab.st.Select(len("  clipreal"), len("  clipreal"))
	w.requestCompletion(tab, editor.CompletionRequest{Offset: len("  clipreal"), Prefix: "clipreal", Version: tab.st.Buffer.Version(), Explicit: true})
	takeUpdate(t, updates)()
	if clipReads != 2 {
		t.Fatalf("expected fresh clipboard read on next completion, got %d", clipReads)
	}
	tab.st.Run(editor.Tab)
	if got := tab.st.Buffer.String(); got != "  clipboard-v2" {
		t.Fatalf("completion clipboard value = %q, want \"  clipboard-v2\"", got)
	}

	// Language without any $CLIPBOARD snippet reads clipboard 0 times.
	tabPy := makeEditorTab(2, filepath.Join(t.TempDir(), "main.py"), "pri")
	w.tabs = append(w.tabs, tabPy)
	tabPy.st.Select(3, 3)
	w.requestCompletion(tabPy, editor.CompletionRequest{Offset: 3, Prefix: "pri", Version: tabPy.st.Buffer.Version(), Explicit: true})
	takeUpdate(t, updates)()
	if clipReads != 2 {
		t.Fatalf("python completion without clipboard snippets unexpectedly read clipboard (%d)", clipReads)
	}

	// 2. Picker insertion with non-empty selection: TM_CURRENT_WORD comes from primary caret (Head),
	// while Reindent uses the leading indent of primary selection start (low).
	tabWrapSingle := makeEditorTab(30, filepath.Join(t.TempDir(), "wrap_single.go"), "    foobar")
	w.tabs = append(w.tabs, tabWrapSingle)
	tabWrapSingle.st.SetSelections(editor.Selection{Anchor: 6, Head: 8}) // "ob" inside "    foobar"
	w.set.EditorInsertSpaces = true
	w.set.EditorTabSize = 2
	w.applyPickedSnippet(tabWrapSingle, snippets.Snippet{
		Name:     "Wrap Single",
		Prefixes: []string{"ws"},
		Body:     "$TM_CURRENT_WORD\n$TM_SELECTED_TEXT",
	}, snippetPickSurround)
	if got := tabWrapSingle.st.Buffer.String(); got != "    fofoobar\n    obar" {
		t.Fatalf("single-line selection TM_CURRENT_WORD/Reindent = %q, want %q", got, "    fofoobar\n    obar")
	}

	tabWrap := makeEditorTab(3, filepath.Join(t.TempDir(), "wrap.go"), "  alpha\n    foobar")
	w.tabs = append(w.tabs, tabWrap)
	// Select from "alpha" on line 0 (indent "  ") to "fo|obar" on line 1 (word "foobar").
	tabWrap.st.SetSelections(editor.Selection{
		Anchor: strings.Index(tabWrap.st.Buffer.String(), "alpha"),
		Head:   strings.Index(tabWrap.st.Buffer.String(), "foobar") + 2,
	})
	w.applyPickedSnippet(tabWrap, snippets.Snippet{
		Name:     "Wrap Word",
		Prefixes: []string{"ww"},
		Body:     "$TM_CURRENT_WORD\n$TM_SELECTED_TEXT",
	}, snippetPickSurround)
	if got := tabWrap.st.Buffer.String(); got != "  foobar\n  alpha\n      foobar" {
		t.Fatalf("selection surround TM_CURRENT_WORD/Reindent = %q, want %q", got, "  foobar\n  alpha\n      foobar")
	}

	// 3. Two-snippet clipboard check: choosing snippet B (plain CLIPBOARD / \$CLIPBOARD / choice / nested transform / unclosed)
	// in a language where snippet A uses $CLIPBOARD must perform ZERO clipboard reads.
	lib := w.snippetLibrary()
	var snipClip, snipPlain snippets.Snippet
	for _, s := range lib.For("go", false) {
		switch s.Prefixes[0] {
		case "clipreal":
			snipClip = s
		case "clipplain":
			snipPlain = s
		}
	}
	clipReads = 0
	tabClip := makeEditorTab(4, filepath.Join(t.TempDir(), "clip.go"), "")
	w.tabs = append(w.tabs, tabClip)
	w.applyPickedSnippet(tabClip, snipPlain, snippetPickInsert)
	if clipReads != 0 {
		t.Fatalf("picking snippet without real $CLIPBOARD reference read clipboard %d times, want 0", clipReads)
	}
	w.applyPickedSnippet(tabClip, snipClip, snippetPickInsert)
	if clipReads != 1 || !strings.Contains(tabClip.st.Buffer.String(), "clipboard-v2") {
		t.Fatalf("picking snippet with $CLIPBOARD: reads=%d text=%q", clipReads, tabClip.st.Buffer.String())
	}

	// Verify snippets.BodyUsesVariable handles edge cases cleanly.
	for _, body := range []string{`$CLIPBOARD`, `${CLIPBOARD}`, `${CLIPBOARD:def}`, `${1:${CLIPBOARD}}`, `${CLIPBOARD/(.*)/${1:/upcase}/}`, `\\$CLIPBOARD`} {
		if !snippets.BodyUsesVariable(body, "CLIPBOARD") {
			t.Errorf("snippets.BodyUsesVariable(%q, CLIPBOARD) = false, want true", body)
		}
	}
	for _, body := range []string{`CLIPBOARD`, `\$CLIPBOARD`, `\${CLIPBOARD}`, `$CLIPBOARD2`, `${1|$CLIPBOARD,x|}`, `${SELECTION/(.*)/$CLIPBOARD/}`, `${1:${CLIPBOARD}`, `${-1:$CLIPBOARD}`} {
		if snippets.BodyUsesVariable(body, "CLIPBOARD") {
			t.Errorf("snippets.BodyUsesVariable(%q, CLIPBOARD) = true, want false", body)
		}
	}

	// 4. Optional 3: custom snippet shortcuts appear on right-click context menu entries.
	if kbFile := w.keybindingsPath(); kbFile != "" {
		bindings := []keymap.Binding{
			{Action: actionSnippetsInsert, Keys: "ctrl+alt+i", When: "editorTextFocus"},
			{Action: actionSnippetsSurround, Keys: "ctrl+alt+s", When: "editorTextFocus"},
		}
		if _, err := keymap.AppendUser(kbFile, w.goos, bindings); err != nil {
			t.Fatal(err)
		}
		w.reloadKeybindings()
		drainAllUpdates(t, updates)
		menu := w.snippetMenuEntries(tabClip)
		wantIns := w.shortcut(actionSnippetsInsert).Text
		wantSur := w.shortcut(actionSnippetsSurround).Text
		if wantIns == "" || wantSur == "" {
			t.Fatalf("expected non-empty custom shortcuts, got insert=%q surround=%q", wantIns, wantSur)
		}
		if len(menu) != 2 || menu[0].Shortcut != wantIns || menu[1].Shortcut != wantSur {
			t.Fatalf("snippetMenuEntries shortcuts = (%q, %q), want (%q, %q)", menu[0].Shortcut, menu[1].Shortcut, wantIns, wantSur)
		}
	}
}

func TestSnippetWatchRejectsSymlinksAndRecoversOnReplace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks require privileges on Windows")
	}

	extUser := t.TempDir()
	writeSnippetTestFile(t, extUser, "go.json", `{"ExtUser":{"prefix":"extu","body":"extu()"}}`)
	extHuncrow := t.TempDir()
	writeSnippetTestFile(t, filepath.Join(extHuncrow, "snippets"), "go.json", `{"ExtProj":{"prefix":"extp","body":"extp()"}}`)
	extProjSnip := t.TempDir()
	writeSnippetTestFile(t, extProjSnip, "go.json", `{"ExtSnip":{"prefix":"exts","body":"exts()"}}`)

	userData := t.TempDir()
	userSnipDir := filepath.Join(userData, "snippets")
	if err := os.Symlink(extUser, userSnipDir); err != nil {
		t.Fatal(err)
	}

	wsDir := t.TempDir()
	reg := newFakeWatchRegistry(true)
	ws, err := workspace.Open(wsDir, workspace.Options{Watcher: reg.watchFunc()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	wsRoot := ws.Root()
	huncrowDir := filepath.Join(wsRoot, ".huncrow")
	projSnipDir := filepath.Join(huncrowDir, "snippets")
	if err := os.Symlink(extHuncrow, huncrowDir); err != nil {
		t.Fatal(err)
	}

	w := New(Options{UserData: userData, Watcher: reg.watchFunc()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }

	w.watchSettings()
	userRootWatch := reg.waitWatch(t, updates, userData)
	waitUntil(t, updates, func() bool {
		return w.snippets.userRootWatch.state == watchReady && w.snippets.userWatch.state == watchIdle
	}, "user root watch ready and symlinked user snippets rejected")

	if got := reg.callsFor(userSnipDir); got != 0 {
		t.Fatalf("symlinked user snippets dir was watched %d times, want 0", got)
	}

	// Project .huncrow is a symlink -> projRootWatch starts, neither .huncrow nor .huncrow/snippets is watched.
	w.wsGen++
	w.setWorkspace(ws, w.wsGen, session.State{}, false)
	projRootWatch := reg.waitWatch(t, updates, wsRoot)
	if projRootWatch.opts.Recursive {
		projRootWatch = reg.waitWatch(t, updates, wsRoot)
	}
	waitUntil(t, updates, func() bool {
		return w.snippets.projRootWatch.state == watchReady &&
			w.snippets.projHuncrow.state == watchIdle &&
			w.snippets.projSnipWatch.state == watchIdle
	}, "project root watch ready with symlinked .huncrow rejected")

	if got := reg.callsFor(huncrowDir); got != 0 {
		t.Fatalf("symlinked .huncrow dir was watched %d times, want 0", got)
	}
	if got := reg.callsFor(projSnipDir); got != 0 {
		t.Fatalf("snippets dir under symlinked .huncrow was watched %d times, want 0", got)
	}

	// Replace user snippets symlink with a real directory -> parent watch triggers recovery and establishes sub-watch.
	if err := os.Remove(userSnipDir); err != nil {
		t.Fatal(err)
	}
	writeSnippetTestFile(t, userSnipDir, "go.json", `{"RealUser":{"prefix":"realu","body":"realu()"}}`)
	userRootWatch.send(
		workspace.WatchEvent{Op: workspace.Removed, Path: "snippets", IsDir: false},
		workspace.WatchEvent{Op: workspace.Created, Path: "snippets", IsDir: true},
	)
	_ = reg.waitWatch(t, updates, userSnipDir)
	waitUntil(t, updates, func() bool {
		return w.snippets.userWatch.state == watchReady && hasSnippetPrefix(w.snippetLibrary(), "go", "realu", false)
	}, "recovered real user snippets watch")

	// Replace .huncrow symlink with a real directory whose child snippets/ is a symlink ->
	// .huncrow is watched, but symlinked .huncrow/snippets is still rejected.
	if err := os.Remove(huncrowDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(huncrowDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extProjSnip, projSnipDir); err != nil {
		t.Fatal(err)
	}
	projRootWatch.send(
		workspace.WatchEvent{Op: workspace.Removed, Path: ".huncrow", IsDir: false},
		workspace.WatchEvent{Op: workspace.Created, Path: ".huncrow", IsDir: true},
	)
	huncrowWatch := reg.waitWatch(t, updates, huncrowDir)
	waitUntil(t, updates, func() bool {
		return w.snippets.projHuncrow.state == watchReady && w.snippets.projSnipWatch.state == watchIdle
	}, "real .huncrow watched while symlinked .huncrow/snippets rejected")
	if got := reg.callsFor(projSnipDir); got != 0 {
		t.Fatalf("symlinked .huncrow/snippets dir was watched %d times, want 0", got)
	}

	// Replace .huncrow/snippets symlink with a real directory -> huncrowWatch recovers and loads project snippets.
	if err := os.Remove(projSnipDir); err != nil {
		t.Fatal(err)
	}
	writeSnippetTestFile(t, projSnipDir, "go.json", `{"RealProj":{"prefix":"realp","body":"realp()"}}`)
	huncrowWatch.send(
		workspace.WatchEvent{Op: workspace.Removed, Path: "snippets", IsDir: false},
		workspace.WatchEvent{Op: workspace.Created, Path: "snippets", IsDir: true},
	)
	_ = reg.waitWatch(t, updates, projSnipDir)
	waitUntil(t, updates, func() bool {
		return w.snippets.projSnipWatch.state == watchReady && hasSnippetPrefix(w.snippetLibrary(), "go", "realp", false)
	}, "recovered real .huncrow/snippets watch")
}

func TestSnippetWatchDiagnosticsAndLimitFallback(t *testing.T) {
	// 1. Missing UserData directory (fs.ErrNotExist) and clean cancellation produce zero error logs.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	regMissing := newFakeWatchRegistry(true)
	wMissing := New(Options{UserData: missingDir, Watcher: regMissing.watchFunc()})
	t.Cleanup(wMissing.shutdown)
	missingUpdates := make(chan func(), 16)
	wMissing.updateFn = func(fn func()) { missingUpdates <- fn }

	wMissing.watchSettings()
	waitUntil(t, missingUpdates, func() bool { return !wMissing.watchingSettings && wMissing.snippets.userRootWatch.state == watchIdle }, "missing dir watch exit")
	if lines := wMissing.output.lines(outputApp); len(lines) != 0 {
		t.Fatalf("missing dir should not log watch failure, got %+v", lines)
	}

	// 2. ErrWatchLimit on user snippets dir (both initial open and mid-run Next) falls back to non-recursive HintsOnly
	// and continues hot-reloading on Hint events; a real error logs path + reason to outputApp.
	userData := t.TempDir()
	userSnipDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userSnipDir, "go.json", `{"Init":{"prefix":"init1","body":"i1()"}}`)

	reg := newFakeWatchRegistry(true)
	reg.pushErr(userSnipDir, workspace.ErrWatchLimit)

	w := New(Options{UserData: userData, Watcher: reg.watchFunc()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }

	w.watchSettings()
	_ = reg.waitWatch(t, updates, userData)
	hintsWatch := reg.waitWatch(t, updates, userSnipDir)
	if hintsWatch.opts.Recursive || !hintsWatch.opts.HintsOnly {
		t.Fatalf("fallback snippets watch opts = {Recursive:%t HintsOnly:%t}, want {false, true}", hintsWatch.opts.Recursive, hintsWatch.opts.HintsOnly)
	}
	waitUntil(t, updates, func() bool {
		return w.snippets.userWatch.state == watchReady && hasSnippetPrefix(w.snippetLibrary(), "go", "init1", false)
	}, "HintsOnly fallback watch ready")

	// Degraded diagnostic message logged with path (non-error notice).
	foundDegraded := false
	for _, line := range w.output.lines(outputApp) {
		if !line.err && strings.Contains(line.text, userSnipDir) {
			foundDegraded = true
			break
		}
	}
	if !foundDegraded {
		t.Fatalf("expected degraded watch log mentioning %q in %+v", userSnipDir, w.output.lines(outputApp))
	}

	// In HintsOnly mode, a Hint on "." reloads modified snippets.
	writeSnippetTestFile(t, userSnipDir, "go.json", `{"Hinted":{"prefix":"hinted","body":"h()"}}`)
	hintsWatch.send(workspace.WatchEvent{Op: workspace.Hint, Path: ".", IsDir: true})
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "hinted", false) }, "reload from HintsOnly Hint event")

	// A real non-EOF error from Next() logs an error line containing both path and reason, and marks watchFailed.
	boom := errors.New("watch backend broken")
	hintsWatch.emitErr(boom)
	waitUntil(t, updates, func() bool { return w.snippets.userWatch.state == watchFailed }, "userWatch marked failed")
	foundErr := false
	for _, line := range w.output.lines(outputApp) {
		if line.err && strings.Contains(line.text, userSnipDir) && strings.Contains(line.text, boom.Error()) {
			foundErr = true
			break
		}
	}
	if !foundErr {
		t.Fatalf("expected error log containing path %q and reason %q in %+v", userSnipDir, boom.Error(), w.output.lines(outputApp))
	}

	// Mid-run Next() ErrWatchLimit on project snippets dir also degrades cleanly to non-recursive HintsOnly.
	wsDir := t.TempDir()
	ws, err := workspace.Open(wsDir, workspace.Options{Watcher: reg.watchFunc()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	wsRoot := ws.Root()
	projSnipDir := filepath.Join(wsRoot, ".huncrow", "snippets")
	writeSnippetTestFile(t, projSnipDir, "go.json", `{"P1":{"prefix":"p1","body":"p1()"}}`)

	w.wsGen++
	w.setWorkspace(ws, w.wsGen, session.State{}, false)
	_ = reg.waitWatch(t, updates, wsRoot)
	_ = reg.waitWatch(t, updates, wsRoot)
	_ = reg.waitWatch(t, updates, filepath.Join(wsRoot, ".huncrow"))
	projSnipWatch1 := reg.waitWatch(t, updates, projSnipDir)
	if projSnipWatch1.opts.HintsOnly {
		t.Fatalf("initial project snippets watch should not start in HintsOnly")
	}
	projSnipWatch1.emitErr(workspace.ErrWatchLimit)
	projSnipWatch2 := reg.waitWatch(t, updates, projSnipDir)
	if projSnipWatch2.opts.Recursive || !projSnipWatch2.opts.HintsOnly {
		t.Fatalf("mid-run fallback project snippets watch opts = {Recursive:%t HintsOnly:%t}, want {false, true}", projSnipWatch2.opts.Recursive, projSnipWatch2.opts.HintsOnly)
	}
	writeSnippetTestFile(t, projSnipDir, "go.json", `{"P2":{"prefix":"p2","body":"p2()"}}`)
	projSnipWatch2.send(workspace.WatchEvent{Op: workspace.Hint, Path: ".", IsDir: true})
	waitUntil(t, updates, func() bool { return hasSnippetPrefix(w.snippetLibrary(), "go", "p2", false) }, "project snippets reload after mid-run HintsOnly fallback")

	// Clean shutdown cancellation must not add any new error logs.
	errCountBeforeShutdown := 0
	for _, line := range w.output.lines(outputApp) {
		if line.err {
			errCountBeforeShutdown++
		}
	}
	w.shutdown()
	drainAllUpdates(t, updates)
	errCountAfterShutdown := 0
	for _, line := range w.output.lines(outputApp) {
		if line.err {
			errCountAfterShutdown++
		}
	}
	if errCountAfterShutdown != errCountBeforeShutdown {
		t.Fatalf("shutdown cancellation logged unexpected errors: before=%d after=%d", errCountBeforeShutdown, errCountAfterShutdown)
	}
}

func TestSnippetUnrelatedChangesAndUnchangedReloadPreserveCompletion(t *testing.T) {
	userData := t.TempDir()
	wsDir := t.TempDir()
	reg := newFakeWatchRegistry(true)
	ws, err := workspace.Open(wsDir, workspace.Options{Watcher: reg.watchFunc()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	wsRoot := ws.Root()
	projSnipDir := filepath.Join(wsRoot, ".huncrow", "snippets")
	writeSnippetTestFile(t, projSnipDir, "go.json", `{
		"KeepOpen": {"prefix": "keepme", "body": "kept()"}
	}`)

	tab := makeEditorTab(1, filepath.Join(wsRoot, "main.go"), "package main\nfunc f() {\n\tkeepme\n}\n")
	w := setupSplitWorkbench(tab)
	w.opts.UserData = userData
	w.opts.Watcher = reg.watchFunc()
	t.Cleanup(w.shutdown)

	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }

	w.wsGen++
	w.setWorkspace(ws, w.wsGen, session.State{}, false)
	_ = reg.waitWatch(t, updates, wsRoot)
	_ = reg.waitWatch(t, updates, wsRoot)
	_ = reg.waitWatch(t, updates, filepath.Join(wsRoot, ".huncrow"))
	projSnipWatch := reg.waitWatch(t, updates, projSnipDir)
	waitUntil(t, updates, func() bool {
		return w.projectSnippetsWatchHealthy() && hasSnippetPrefix(w.snippetLibrary(), "go", "keepme", false)
	}, "healthy dedicated project snippet watches and initial load")
	drainAllUpdates(t, updates)

	// Open completion popup on "keepme".
	off := strings.Index(tab.st.Buffer.String(), "keepme") + len("keepme")
	tab.st.Select(off, off)
	w.requestCompletion(tab, editor.CompletionRequest{Offset: off, Prefix: "keepme", Version: tab.st.Buffer.Version(), Explicit: true})
	waitUntil(t, updates, func() bool { return tab.comp.hasSnippetStamp }, "completion popup open")
	libBefore := w.snippetLibrary()
	genBefore := w.snippets.stateGen
	loadGenBefore := w.snippets.loadGen

	// 1. While dedicated watches are healthy, root Hint and ordinary workspace changes must NOT trigger reload or close completion.
	w.applyChanges([]workspace.Change{
		{Op: workspace.Hint, Path: wsRoot, IsDir: true},
		{Op: workspace.Modified, Path: filepath.Join(wsRoot, "main.go")},
		{Op: workspace.Modified, Path: filepath.Join(projSnipDir, "go.json")},
	})
	if w.snippets.loadGen != loadGenBefore {
		t.Fatalf("healthy dedicated watches should prevent applyChanges from triggering reload (loadGen %d -> %d)", loadGenBefore, w.snippets.loadGen)
	}
	if !tab.comp.hasSnippetStamp || w.snippets.stateGen != genBefore {
		t.Fatalf("unrelated workspace changes revoked active completion")
	}

	// 2. Degraded notification or an explicit reload whose library content is unchanged must preserve the active completion popup.
	w.applyChanges([]workspace.Change{{Op: workspace.Degraded}})
	if w.snippets.loadGen == loadGenBefore {
		t.Fatalf("Degraded should still trigger a catch-up snippet reload")
	}
	waitUntil(t, updates, func() bool { return w.snippets.cancel == nil }, "unchanged Degraded reload complete")
	if !tab.comp.hasSnippetStamp || w.snippetLibrary() != libBefore || w.snippets.stateGen != genBefore {
		t.Fatalf("unchanged snippet reload revoked completion or bumped stateGen: hasStamp=%t sameLib=%t gen=%d/%d",
			tab.comp.hasSnippetStamp, w.snippetLibrary() == libBefore, w.snippets.stateGen, genBefore)
	}

	// Verify the active completion popup is still genuinely open and accepts on Tab.
	tab.st.Run(editor.Tab)
	if !strings.Contains(tab.st.Buffer.String(), "kept()") {
		t.Fatalf("active completion popup was unexpectedly closed after unchanged reload: %q", tab.st.Buffer.String())
	}

	// 3. Open completion again, modify the actual snippet content -> reload MUST revoke completion and clear snippetLib.
	tab.st.Buffer.Set("package main\nfunc f() {\n\tkeepme\n}\n")
	tab.st.Select(off, off)
	w.requestCompletion(tab, editor.CompletionRequest{Offset: off, Prefix: "keepme", Version: tab.st.Buffer.Version(), Explicit: true})
	waitUntil(t, updates, func() bool { return tab.comp.hasSnippetStamp }, "second completion popup open")

	writeSnippetTestFile(t, projSnipDir, "go.json", `{
		"KeepOpen": {"prefix": "keepme", "body": "changed()"}
	}`)
	projSnipWatch.send(workspace.WatchEvent{Op: workspace.Modified, Path: "go.json"})
	waitUntil(t, updates, func() bool { return w.snippets.stateGen != genBefore }, "changed snippet reload applied")
	if tab.comp.hasSnippetStamp || tab.comp.snippetLib != nil {
		t.Fatalf("changed snippet reload did not revoke completion or clear snippetLib: hasStamp=%t lib=%v", tab.comp.hasSnippetStamp, tab.comp.snippetLib)
	}

	// 4. If a dedicated watch fails, applyChanges resumes fallback reloads for project snippet changes.
	projSnipWatch.emitErr(fs.ErrPermission)
	waitUntil(t, updates, func() bool { return !w.projectSnippetsWatchHealthy() }, "dedicated watch unhealthy after failure")
	loadGenAfterFail := w.snippets.loadGen
	w.applyChanges([]workspace.Change{{Op: workspace.Modified, Path: filepath.Join(projSnipDir, "go.json")}})
	if w.snippets.loadGen == loadGenAfterFail {
		t.Fatalf("expected applyChanges fallback to trigger reload once dedicated watch failed")
	}
}

type doneTrackingWatcher struct {
	*fakeAppWatcher
	closeCalled chan struct{}
	doneCh      chan struct{}
	closeOnce   sync.Once
}

func (d *doneTrackingWatcher) Close() error {
	err := d.fakeAppWatcher.Close()
	d.closeOnce.Do(func() { close(d.closeCalled) })
	return err
}

func (d *doneTrackingWatcher) Done() <-chan struct{} { return d.doneCh }

func TestSnippetShutdownWaitsForWatcherDone(t *testing.T) {
	userData := t.TempDir()
	closeCalled := make(chan struct{})
	doneCh := make(chan struct{})
	created := make(chan *doneTrackingWatcher, 1)

	watchFn := func(ctx context.Context, dir string, opts workspace.WatchOptions) (workspace.Watcher, error) {
		w := &doneTrackingWatcher{
			fakeAppWatcher: newFakeAppWatcher(dir, opts),
			closeCalled:    closeCalled,
			doneCh:         doneCh,
		}
		select {
		case created <- w:
		default:
			close(doneCh)
		}
		return w, nil
	}

	w := New(Options{UserData: userData, Watcher: watchFn})
	updates := make(chan func(), 16)
	w.updateFn = func(fn func()) { updates <- fn }

	w.watchSettings()
	select {
	case <-created:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for doneTrackingWatcher creation")
	}
	waitUntil(t, updates, func() bool { return w.snippets.userRootWatch.state == watchReady }, "userRootWatch ready")

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		w.shutdown()
	}()

	select {
	case <-closeCalled:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watcher Close() during shutdown")
	}

	select {
	case <-shutdownDone:
		t.Fatal("shutdown returned before watcher Done() channel closed")
	case <-time.After(30 * time.Millisecond):
	}

	close(doneCh)
	select {
	case <-shutdownDone:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not finish after watcher Done() closed")
	}
}

func TestSnippetOmniCommandsListedOnceAndDisabledWithoutSelection(t *testing.T) {
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "main.go"), "value\n")
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.stopSnippets)
	find := func(action string) []omniCommand {
		var found []omniCommand
		for _, cmd := range w.omniCommands() {
			if cmd.action == action {
				found = append(found, cmd)
			}
		}
		return found
	}
	for _, action := range []string{actionSnippetsInsert, actionSnippetsSurround} {
		if got := find(action); len(got) != 1 {
			t.Fatalf("%s listed %d times, want once", action, len(got))
		}
	}
	if find(actionSnippetsInsert)[0].disabled {
		t.Fatal("insert should be enabled in an editable text tab")
	}
	if !find(actionSnippetsSurround)[0].disabled {
		t.Fatal("surround should be disabled without a selection")
	}
	tab.st.SetSelections(editor.Selection{Anchor: 0, Head: 5})
	if find(actionSnippetsSurround)[0].disabled {
		t.Fatal("surround should be enabled with a selection")
	}
}
