package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestSnippetPageFilterAndSort(t *testing.T) {
	userData := t.TempDir()
	wsRoot := t.TempDir()
	dirs := snippets.Dirs{
		User:        filepath.Join(userData, "snippets"),
		ProjectRoot: wsRoot,
	}

	writeSnippetTestFile(t, dirs.User, "default.code-snippets", `{
		"User Global": {
			"prefix": ["uglob", "ug"],
			"body": ["global()"],
			"description": "Applies everywhere"
		},
		"User Go B": {
			"prefix": "zb",
			"scope": "go",
			"body": ["b()"],
			"description": "Go beta"
		},
		"User Go A": {
			"prefix": "aa",
			"scope": "go",
			"body": ["a()"],
			"description": "Go alpha"
		},
		"User TS": {
			"prefix": "tslog",
			"scope": "typescript",
			"body": ["console.log($1)"],
			"description": "TypeScript log"
		}
	}`)
	writeSnippetTestFile(t, dirs.ProjectDir(), "default.code-snippets", `{
		"Project Shell": {
			"prefix": "shrun",
			"scope": "shellscript",
			"body": ["#!/usr/bin/env bash"],
			"description": "Project shell script"
		},
		"Project Go": {
			"prefix": "pgo",
			"scope": "go",
			"body": ["projectGo()"],
			"description": "Project Go helper"
		}
	}`)

	lib, probs := snippets.Load(context.Background(), dirs)
	if len(probs) != 0 {
		t.Fatalf("unexpected load problems: %v", probs)
	}

	// All level, Go language: includes Go snippets AND all-language snippets, excludes TS/shell.
	goRows := filterSnippetPageItems(lib, snippetFilterAll, "go", "")
	if len(goRows) == 0 {
		t.Fatal("expected Go rows")
	}
	var sawProjectGo, sawUserGlobal, sawUserGoA, sawUserGoB, sawBuiltinGo bool
	prevRank := -1
	for _, r := range goRows {
		rank := snippetLevelRank(r.snippet.Level)
		if rank < prevRank {
			t.Fatalf("rows out of level order: saw level %v after rank %d", r.snippet.Level, prevRank)
		}
		prevRank = rank
		switch r.name {
		case "Project Go":
			sawProjectGo = true
		case "User Global":
			sawUserGlobal = true
		case "User Go A":
			sawUserGoA = true
		case "User Go B":
			sawUserGoB = true
		case "User TS", "Project Shell":
			t.Fatalf("unexpected non-Go snippet %q in Go filter", r.name)
		}
		if r.snippet.Level == snippets.LevelBuiltin {
			sawBuiltinGo = true
		}
	}
	if !sawProjectGo || !sawUserGlobal || !sawUserGoA || !sawUserGoB || !sawBuiltinGo {
		t.Fatalf("missing expected Go rows: proj=%v global=%v goA=%v goB=%v builtin=%v",
			sawProjectGo, sawUserGlobal, sawUserGoA, sawUserGoB, sawBuiltinGo)
	}

	// Verify sort order within User level (by trigger: aa < uglob, ug < zb).
	userGoRows := filterSnippetPageItems(lib, snippetFilterUser, "go", "")
	wantUserOrder := []string{"User Go A", "User Global", "User Go B"}
	gotUserOrder := make([]string, len(userGoRows))
	for i, r := range userGoRows {
		gotUserOrder[i] = r.name
	}
	if !slices.Equal(gotUserOrder, wantUserOrder) {
		t.Fatalf("user Go order = %v, want %v", gotUserOrder, wantUserOrder)
	}

	// Verify level filtering isolates Project, User, Built-in.
	projRows := filterSnippetPageItems(lib, snippetFilterProject, "", "")
	if len(projRows) != 2 || projRows[0].name != "Project Go" || projRows[1].name != "Project Shell" {
		t.Fatalf("project rows = %+v, want [Project Go, Project Shell]", projRows)
	}
	builtinRows := filterSnippetPageItems(lib, snippetFilterBuiltin, "", "")
	if len(builtinRows) == 0 {
		t.Fatal("expected built-in rows")
	}
	for _, r := range builtinRows {
		if r.snippet.Level != snippets.LevelBuiltin {
			t.Fatalf("expected only built-in rows, got %+v", r.snippet)
		}
	}

	// Shell/shellscript equivalence: filtering by "shell" includes Project Shell ("shellscript") and all-language snippets.
	shellRows := filterSnippetPageItems(lib, snippetFilterAll, "shell", "")
	if !slices.ContainsFunc(shellRows, func(r snippetPageRow) bool { return r.name == "Project Shell" }) {
		t.Fatalf("expected 'shell' filter to include shellscript snippet")
	}
	if !slices.ContainsFunc(shellRows, func(r snippetPageRow) bool { return r.name == "User Global" }) {
		t.Fatalf("expected 'shell' filter to include all-language snippet")
	}

	// Search query matches prefix, name, and description case-insensitively.
	byPrefix := filterSnippetPageItems(lib, snippetFilterAll, "", "UG")
	if !slices.ContainsFunc(byPrefix, func(r snippetPageRow) bool { return r.name == "User Global" }) {
		t.Fatalf("expected prefix search 'UG' to match User Global")
	}
	byName := filterSnippetPageItems(lib, snippetFilterAll, "", "project go")
	if len(byName) != 1 || byName[0].name != "Project Go" {
		t.Fatalf("expected name search to match only Project Go, got %+v", byName)
	}
	byDesc := filterSnippetPageItems(lib, snippetFilterAll, "", "everywhere")
	if len(byDesc) != 1 || byDesc[0].name != "User Global" {
		t.Fatalf("expected description search to match only User Global, got %+v", byDesc)
	}

	// Language counts match actual filter results (including all-language snippets,
	// shell/shellscript merging, and active level + search query filtering).
	counts, total := snippetLanguageCounts(lib, snippetFilterAll, "")
	if total != len(lib.All()) {
		t.Fatalf("total = %d, want %d", total, len(lib.All()))
	}
	for _, langID := range []string{"go", "typescript", "shell", "shellscript"} {
		want := len(filterSnippetPageItems(lib, snippetFilterAll, langID, ""))
		if counts[langID] != want {
			t.Fatalf("counts[%q] = %d, want %d (matching filtered rows)", langID, counts[langID], want)
		}
	}
	if counts["shell"] != counts["shellscript"] {
		t.Fatalf("shell (%d) and shellscript (%d) counts should match", counts["shell"], counts["shellscript"])
	}
	if _, exists := counts["haskell"]; exists {
		t.Fatalf("unused language without explicit snippets should not appear in counts map, got haskell=%d", counts["haskell"])
	}
	if got := countSnippetsForLanguage(lib, snippetFilterAll, "", "haskell"); got != len(filterSnippetPageItems(lib, snippetFilterAll, "haskell", "")) {
		t.Fatalf("countSnippetsForLanguage(haskell) = %d, want filtered count", got)
	}

	// Level-filtered counts (User only) exclude built-in and project snippets.
	userCounts, userTotal := snippetLanguageCounts(lib, snippetFilterUser, "")
	if wantTotal := len(filterSnippetPageItems(lib, snippetFilterUser, "", "")); userTotal != wantTotal {
		t.Fatalf("user total = %d, want %d", userTotal, wantTotal)
	}
	if wantGo := len(filterSnippetPageItems(lib, snippetFilterUser, "go", "")); userCounts["go"] != wantGo {
		t.Fatalf("user counts[go] = %d, want %d", userCounts["go"], wantGo)
	}
	if _, hasShell := userCounts["shellscript"]; hasShell {
		t.Fatalf("user counts should not include project-only shellscript: %+v", userCounts)
	}

	// Combined level + search query counts match filtered rows exactly.
	queryCounts, queryTotal := snippetLanguageCounts(lib, snippetFilterUser, "alpha")
	if queryTotal != 1 || queryCounts["go"] != 1 || len(queryCounts) != 1 {
		t.Fatalf("user+alpha counts = (%v, %d), want ({go:1}, 1)", queryCounts, queryTotal)
	}
	if got := countSnippetsForLanguage(lib, snippetFilterUser, "alpha", "typescript"); got != 0 {
		t.Fatalf("countSnippetsForLanguage(user, alpha, typescript) = %d, want 0", got)
	}
}

func TestSnippetPageFormStateAndValidation(t *testing.T) {
	dirsWithWS := snippets.Dirs{User: "/tmp/user/snippets", ProjectRoot: "/tmp/ws"}
	dirsNoWS := snippets.Dirs{User: "/tmp/user/snippets"}

	var f snippetFormState

	// Empty state is never dirty.
	if f.dirty() {
		t.Fatal("empty form should not be dirty")
	}

	// New blank form starts clean until edited.
	f.startNew(snippets.LevelUser)
	if f.dirty() {
		t.Fatal("fresh blank new form should not be dirty")
	}
	v := f.validate(dirsWithWS)
	if v.valid() || v.nameErr == "" || v.prefixErr == "" {
		t.Fatalf("blank new form validation = %+v, want nameErr and prefixErr", v)
	}

	// Whitespace in trigger input is rejected and not committed.
	f.name = "Log"
	f.prefixInput = "my log"
	if !f.dirty() {
		t.Fatal("form with name/prefixInput should be dirty")
	}
	if f.commitPrefixInput() {
		t.Fatal("commitPrefixInput should reject whitespace")
	}
	if len(f.prefixes) != 0 {
		t.Fatalf("prefixes = %v, want empty", f.prefixes)
	}
	v = f.validate(dirsWithWS)
	if v.valid() || v.prefixErr == "" {
		t.Fatalf("whitespace prefix validation = %+v, want prefixErr", v)
	}

	// Comma separation commits valid tokens and preserves invalid whitespace token for warning.
	f.prefixInput = "log,clg,bad one"
	f.consumePrefixComma()
	if !slices.Equal(f.prefixes, []string{"log", "clg"}) {
		t.Fatalf("prefixes after comma consume = %v, want [log clg]", f.prefixes)
	}
	if f.prefixInput != "bad one" {
		t.Fatalf("prefixInput after comma consume = %q, want %q", f.prefixInput, "bad one")
	}
	if f.validate(dirsWithWS).valid() {
		t.Fatal("form should remain invalid while prefixInput has whitespace")
	}

	// Clearing invalid input makes the form valid.
	f.prefixInput = ""
	if v := f.validate(dirsWithWS); !v.valid() {
		t.Fatalf("expected valid form, got %+v", v)
	}

	// Project level without workspace fails validation.
	f.setLevel(snippets.LevelProject)
	if v := f.validate(dirsNoWS); v.valid() || v.levelErr == "" {
		t.Fatalf("project level without workspace validation = %+v, want levelErr", v)
	}
	if v := f.validate(dirsWithWS); !v.valid() {
		t.Fatalf("project level with workspace validation = %+v, want valid", v)
	}

	// Invalid snippet syntax blocks validation (shared across Save button, Mod+S, and unsaved prompt).
	f.setBodyText("broken(${1:unclosed")
	if v := f.validate(dirsWithWS); v.valid() || v.bodyErr == "" {
		t.Fatalf("invalid syntax validation = %+v, want bodyErr", v)
	}
	f.setBodyText("fixed(${1:ok})$0")
	if v := f.validate(dirsWithWS); !v.valid() {
		t.Fatalf("valid syntax validation = %+v, want valid", v)
	}

	// Built-in snippet is read-only and never dirty.
	f.loadSnippet(snippets.Snippet{
		Name:      "for loop",
		Prefixes:  []string{"for"},
		Body:      "for $1 {\n\t$0\n}",
		Languages: []string{"go"},
		Level:     snippets.LevelBuiltin,
	})
	if !f.isBuiltin() || f.dirty() {
		t.Fatalf("built-in form should be read-only and not dirty (isBuiltin=%v dirty=%v)", f.isBuiltin(), f.dirty())
	}

	// Editable user snippet tracks dirty state and restores cleanly on revert.
	orig := snippets.Snippet{
		Name:        "Console Log",
		Prefixes:    []string{"log"},
		Body:        "console.log($1);$0",
		Description: "Log value",
		Languages:   []string{"typescript"},
		Level:       snippets.LevelUser,
		File:        "/tmp/user/snippets/default.code-snippets",
	}
	f.loadSnippet(orig)
	if f.dirty() {
		t.Fatal("freshly loaded user snippet should not be dirty")
	}
	f.name = "Console Log 2"
	if !f.dirty() {
		t.Fatal("renamed snippet should be dirty")
	}
	f.revert()
	if f.dirty() || f.name != orig.Name {
		t.Fatalf("after revert: dirty=%v name=%q, want false / %q", f.dirty(), f.name, orig.Name)
	}
}

func TestSnippetPagePlaceholdersAndFinalCursor(t *testing.T) {
	cases := []struct {
		body     string
		wantNext int
		wantZero bool
	}{
		{"", 1, false},
		{"plain text", 1, false},
		{"$1", 2, false},
		{"$1 $3", 2, false},
		{"${1:foo} ${2:bar}", 3, false},
		{"${1:outer ${2:inner}}", 3, false},
		{`\$1 \$0`, 1, false},
		{"${1|one,$2,$0|}", 2, false},
		{"$10", 1, false},
		{"${TM_FILENAME:default} $1", 2, false},
		{"${TM_FILENAME:${1:fallback}}", 2, false},
		{"${TM_FILENAME/(.*)/${1}$0/}", 1, false},
		{"${TM_FILENAME/(.*)/${1:/upcase}$0/g}", 1, false},
		{`${TM_FILENAME/(.*)/${1:?yes\/no:fallback}$0/gi} ${2:val}`, 1, false},
		{"${1/(.*)/${1:/downcase}$0/}", 2, false},
		{`${TM_FILENAME/a\/b/${1:-x\}y}$0/}$0`, 1, true},
		{"${1:outer ${TM_FILENAME/(.*)/${1}$0/}}", 2, false},
		{"${TM_FILENAME/bad} $0", 1, true},
		{"console.log($1);$0", 2, true},
		{"prefix ${0} suffix", 1, true},
		{"prefix ${0:end}", 1, true},
	}
	for _, tc := range cases {
		if got := nextPlaceholderNumber(tc.body); got != tc.wantNext {
			t.Errorf("nextPlaceholderNumber(%q) = %d, want %d", tc.body, got, tc.wantNext)
		}
		if got := bodyHasFinalCursor(tc.body); got != tc.wantZero {
			t.Errorf("bodyHasFinalCursor(%q) = %v, want %v", tc.body, got, tc.wantZero)
		}
	}

	// Verify insertPlaceholder places caret right after ':' and insertFinalCursor respects existing $0.
	var f snippetFormState
	f.startNew(snippets.LevelUser)
	f.setBodyText("log();")
	f.bodyState.Select(4, 4) // inside ()
	f.insertPlaceholder()
	if got := f.bodyText(); got != "log(${1:});" {
		t.Fatalf("body after first insertPlaceholder = %q, want %q", got, "log(${1:});")
	}
	if cur := f.bodyState.Cursor(); cur != len("log(${1:") {
		t.Fatalf("caret after insertPlaceholder = %d, want %d", cur, len("log(${1:"))
	}
	// Type placeholder default text at the caret.
	f.bodyState.Insert("msg")
	if got := f.bodyText(); got != "log(${1:msg});" {
		t.Fatalf("body after typing into placeholder = %q, want %q", got, "log(${1:msg});")
	}

	// Insert second placeholder at end.
	end := len(f.bodyText())
	f.bodyState.Select(end, end)
	f.insertPlaceholder()
	if got := f.bodyText(); got != "log(${1:msg});${2:}" {
		t.Fatalf("body after second insertPlaceholder = %q, want %q", got, "log(${1:msg});${2:}")
	}

	// Insert final cursor once; second call is a no-op because $0 already exists.
	end = len(f.bodyText())
	f.bodyState.Select(end, end)
	f.insertFinalCursor()
	if got := f.bodyText(); got != "log(${1:msg});${2:}$0" {
		t.Fatalf("body after insertFinalCursor = %q, want %q", got, "log(${1:msg});${2:}$0")
	}
	f.insertFinalCursor()
	if got := f.bodyText(); got != "log(${1:msg});${2:}$0" {
		t.Fatalf("second insertFinalCursor should be a no-op, got %q", got)
	}

	// Variable insertion.
	f.bodyState.Select(0, 0)
	f.insertVariable("TM_FILENAME")
	if !strings.HasPrefix(f.bodyText(), "${TM_FILENAME}") {
		t.Fatalf("body after insertVariable = %q, want ${TM_FILENAME} prefix", f.bodyText())
	}
}

func TestSnippetPageSaveFlowsAndDiskPersistence(t *testing.T) {
	userData := t.TempDir()
	wsRoot := t.TempDir()
	ws, err := workspace.Open(wsRoot, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.ws = ws
	w.reloadSnippets()
	w.openSnippetsPage()

	pg := &w.snippets.page

	// 1. Create new User snippet (prev=nil, Level=User, Languages=[go, typescript]).
	w.requestNewSnippet()
	pg.form.name = "My Log"
	pg.form.prefixes = []string{"mlog", "ml"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.languages = []string{"go", "typescript"}
	pg.form.description = "Custom log helper"
	pg.form.setBodyText("log($1)$0")

	if prev := pg.form.prevSnapshot(); prev != nil {
		t.Fatalf("new snippet prevSnapshot = %+v, want nil", prev)
	}
	savedOK := false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("expected new user snippet save to succeed")
	}
	if pg.dirty() {
		t.Fatal("form should be clean after save")
	}
	userFile := filepath.Join(userData, "snippets", "default.code-snippets")
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("expected user snippets file on disk: %v", err)
	}
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.File != userFile || pg.form.original.Name != "My Log" {
		t.Fatalf("after save, form original = %+v, want File=%q Name=%q", pg.form.original, userFile, "My Log")
	}
	if !slices.Equal(pg.form.original.Languages, []string{"go", "typescript"}) {
		t.Fatalf("saved languages = %v, want [go typescript]", pg.form.original.Languages)
	}

	// 2. Duplicate name in same target file triggers ErrNameExists.
	w.requestNewSnippet()
	pg.form.name = "My Log"
	pg.form.prefixes = []string{"dup"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("dup()")
	dupOK := true
	w.saveSnippetsPage(func(ok bool) { dupOK = ok })
	if dupOK {
		t.Fatal("expected duplicate name save to fail")
	}
	if pg.form.activeNameExistsErr() == "" {
		t.Fatal("expected inline nameExistsErr after ErrNameExists")
	}
	// Renaming clears the ErrNameExists error.
	pg.form.name = "My Log 2"
	if pg.form.activeNameExistsErr() != "" {
		t.Fatal("renaming should clear nameExistsErr")
	}
	pg.form.revert()

	// 3. Edit existing snippet and migrate from User to Project level (prev != nil).
	lib := w.snippetLibrary()
	orig, ok := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelUser, file: userFile, name: "My Log"})
	if !ok {
		t.Fatal("expected My Log in reloaded library")
	}
	w.requestSelectSnippet(orig)
	if prev := pg.form.prevSnapshot(); prev == nil || prev.Name != "My Log" || prev.Level != snippets.LevelUser {
		t.Fatalf("edit prevSnapshot = %+v, want original My Log at User level", prev)
	}
	pg.form.name = "Project Log"
	pg.form.setLevel(snippets.LevelProject)
	pg.form.setBodyText("projLog($1)$0")

	migratedOK := false
	w.saveSnippetsPage(func(ok bool) { migratedOK = ok })
	if !migratedOK {
		t.Fatal("expected migration save to succeed")
	}
	projFile := filepath.Join(ws.Root(), ".huncrow", "snippets", "default.code-snippets")
	if _, err := os.Stat(projFile); err != nil {
		t.Fatalf("expected project snippets file on disk: %v", err)
	}
	lib = w.snippetLibrary()
	if _, stillUser := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelUser, file: userFile, name: "My Log"}); stillUser {
		t.Fatal("migrated snippet should be removed from user file")
	}
	migrated, foundProj := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelProject, file: projFile, name: "Project Log"})
	if !foundProj || migrated.Body != "projLog($1)$0" {
		t.Fatalf("expected migrated project snippet in library, got found=%v snippet=%+v", foundProj, migrated)
	}

	// 4. Built-in "Copy as User Snippet" -> prev=nil, Level=User, persists to user dir.
	var builtin snippets.Snippet
	for _, s := range lib.All() {
		if s.Level == snippets.LevelBuiltin {
			builtin = s
			break
		}
	}
	if builtin.Name == "" {
		t.Fatal("expected at least one built-in snippet")
	}
	w.requestSelectSnippet(builtin)
	if !pg.form.isBuiltin() {
		t.Fatal("expected built-in form mode")
	}
	w.copyBuiltinAsUserSnippet()
	if pg.form.mode != snippetFormNew || pg.form.prevSnapshot() != nil || pg.form.level != snippets.LevelUser || !pg.dirty() {
		t.Fatalf("copyBuiltinAsUserSnippet state invalid: mode=%v prev=%v level=%v dirty=%v",
			pg.form.mode, pg.form.prevSnapshot(), pg.form.level, pg.dirty())
	}
	copyOK := false
	w.saveSnippetsPage(func(ok bool) { copyOK = ok })
	if !copyOK {
		t.Fatal("expected saving copied built-in as user snippet to succeed")
	}
	lib = w.snippetLibrary()
	if _, foundCopy := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelUser, file: userFile, name: builtin.Name}); !foundCopy {
		t.Fatalf("expected copied built-in %q in user library", builtin.Name)
	}

	// 5. External modification triggers ErrConflict -> Save as New creates distinct entry on disk.
	projEntry, ok := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelProject, file: projFile, name: "Project Log"})
	if !ok {
		t.Fatal("expected Project Log in library")
	}
	w.requestSelectSnippet(projEntry)
	// Modify disk file behind the form's back.
	writeSnippetTestFile(t, filepath.Dir(projFile), filepath.Base(projFile), `{
		"Project Log": {
			"prefix": "pgo",
			"scope": "go",
			"body": ["externalChange()"]
		}
	}`)
	pg.form.setBodyText("localChange()")
	conflictOK := true
	w.saveSnippetsPage(func(ok bool) { conflictOK = ok })
	if conflictOK {
		t.Fatal("expected ErrConflict when disk file changed")
	}
	if pg.conflict == nil || !pg.conflict.open || pg.conflict.isDelete {
		t.Fatalf("expected save conflict dialog state, got %+v", pg.conflict)
	}
	pg.conflict = nil
	w.saveSnippetsPageAsNew()
	if pg.dirty() || pg.conflict != nil {
		t.Fatalf("saveSnippetsPageAsNew should succeed cleanly, dirty=%v conflict=%+v", pg.dirty(), pg.conflict)
	}
	if pg.form.original == nil || pg.form.original.Name == "Project Log" {
		t.Fatalf("saveSnippetsPageAsNew should pick a unique copy name, got %+v", pg.form.original)
	}

	// 6. Delete removes the snippet from disk.
	toDelete := *pg.form.original
	w.deleteSnippet(toDelete)
	if _, stillThere := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: toDelete.Level, file: toDelete.File, name: toDelete.Name}); stillThere {
		t.Fatalf("deleted snippet %q should no longer exist in library", toDelete.Name)
	}

	// 7. Without workspace, Project level cannot be saved.
	w.ws = nil
	w.requestNewSnippet()
	pg.form.name = "No WS Project"
	pg.form.prefixes = []string{"nows"}
	pg.form.setLevel(snippets.LevelProject)
	if w.canSaveSnippetsPage() {
		t.Fatal("canSaveSnippetsPage should be false for Project level without workspace")
	}
	noWSOK := true
	w.saveSnippetsPage(func(ok bool) { noWSOK = ok })
	if noWSOK {
		t.Fatal("saving Project snippet without workspace must fail")
	}
}

func TestSnippetPageAsyncConcurrentEditsAndDeleteSafety(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)

	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }

	w.reloadSnippets()
	drainUpdate(t, updates)
	w.openSnippetsPage()
	pg := &w.snippets.page

	// 1. Continue typing while Save #1 is in flight: callback updates saved baseline
	// without overwriting newer edits, and subsequent reload preserves them too.
	w.requestNewSnippet()
	pg.form.name = "Concurrent"
	pg.form.prefixes = []string{"cc"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("v1()")

	save1OK := false
	w.saveSnippetsPage(func(ok bool) { save1OK = ok })
	if !pg.saving {
		t.Fatal("expected saving=true while async save is in flight")
	}
	save1CB := takeUpdate(t, updates)

	// User keeps editing the same snippet before Save #1 returns.
	pg.form.bodyBuf.Set("v2()")
	pg.form.description = "typed during save"

	save1CB()
	if !save1OK {
		t.Fatal("expected Save #1 to succeed")
	}
	if pg.form.bodyText() != "v2()" || pg.form.description != "typed during save" {
		t.Fatalf("Save #1 callback overwrote subsequent edits: body=%q desc=%q", pg.form.bodyText(), pg.form.description)
	}
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Body != "v1()" || !pg.dirty() {
		t.Fatalf("expected updated baseline v1() with dirty=true, got mode=%v orig=%+v dirty=%v", pg.form.mode, pg.form.original, pg.dirty())
	}

	// Deliver reloadSnippets triggered by Save #1: pendingSelect must NOT clobber v2().
	drainUpdate(t, updates)
	if pg.form.bodyText() != "v2()" || pg.form.description != "typed during save" || !pg.dirty() {
		t.Fatalf("reload after Save #1 clobbered newer edits: body=%q desc=%q dirty=%v", pg.form.bodyText(), pg.form.description, pg.dirty())
	}

	// Save #2 persists v2() cleanly on top of the updated baseline.
	save2OK := false
	w.saveSnippetsPage(func(ok bool) { save2OK = ok })
	drainUpdate(t, updates) // Save #2 completion (form is now clean, pendingSelect armed)
	if !save2OK {
		t.Fatal("expected Save #2 to succeed")
	}
	// Before reloadSnippets completes, user edits again to v3().
	reload2CB := takeUpdate(t, updates)
	pg.form.bodyBuf.Set("v3()")
	reload2CB()
	if pg.form.bodyText() != "v3()" || !pg.dirty() {
		t.Fatalf("pendingSelect overwrote edit made before reload: body=%q dirty=%v", pg.form.bodyText(), pg.dirty())
	}

	// Save v3(), then switch to another snippet BEFORE reloadSnippets finishes.
	w.saveSnippetsPage(nil)
	drainUpdate(t, updates) // Save #3 completion
	reload3CB := takeUpdate(t, updates)
	w.requestNewSnippet()
	pg.form.name = "SwitchedDraft"
	pg.form.prefixes = []string{"sw"}
	pg.form.setBodyText("switched()")
	reload3CB()
	if pg.form.mode != snippetFormNew || pg.form.name != "SwitchedDraft" || pg.form.bodyText() != "switched()" {
		t.Fatalf("pendingSelect clobbered switched draft: mode=%v name=%q body=%q", pg.form.mode, pg.form.name, pg.form.bodyText())
	}

	// 2. Delete in flight while user starts a new draft: delete callback and its
	// subsequent reload must NOT clear the new draft.
	pg.form.revert()
	userFile := filepath.Join(userData, "snippets", "default.code-snippets")
	savedEntry, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Concurrent"})
	if !ok {
		t.Fatal("expected Concurrent snippet in library")
	}
	w.requestSelectSnippet(savedEntry)
	w.deleteSnippet(savedEntry)
	delCB := takeUpdate(t, updates)

	// User creates a brand new draft while Delete is in flight.
	w.requestNewSnippet()
	pg.form.name = "KeepNewDuringDelete"
	pg.form.prefixes = []string{"knd"}
	pg.form.setBodyText("keep()")

	delCB()
	drainUpdate(t, updates) // reload triggered by delete
	if pg.form.mode != snippetFormNew || pg.form.name != "KeepNewDuringDelete" || pg.form.bodyText() != "keep()" {
		t.Fatalf("delete callback clobbered new draft: mode=%v name=%q body=%q", pg.form.mode, pg.form.name, pg.form.bodyText())
	}

	// 3. Delete completes cleanly, then user creates a new draft BEFORE reloadSnippets
	// runs: selectAfterDelete must NOT clear the new draft.
	w.saveSnippetsPage(nil)
	drainUpdate(t, updates) // save KeepNewDuringDelete
	drainUpdate(t, updates) // reload
	toDelete2 := *pg.form.original
	w.deleteSnippet(toDelete2)
	drainUpdate(t, updates) // delete completion sets selectAfterDelete
	reloadAfterDelCB := takeUpdate(t, updates)

	w.requestNewSnippet()
	pg.form.name = "KeepAfterDelete"
	pg.form.prefixes = []string{"kad"}
	pg.form.setBodyText("afterDel()")
	reloadAfterDelCB()
	if pg.form.mode != snippetFormNew || pg.form.name != "KeepAfterDelete" || pg.form.bodyText() != "afterDel()" {
		t.Fatalf("selectAfterDelete clobbered new draft: mode=%v name=%q body=%q", pg.form.mode, pg.form.name, pg.form.bodyText())
	}

	// 4. Real cancellation via stopSnippetsPage drops late callbacks cleanly.
	staleDone := false
	w.saveSnippetsPage(func(ok bool) { staleDone = true })
	staleCB := takeUpdate(t, updates)
	w.stopSnippetsPage()
	pg.form.startNew(snippets.LevelUser)
	pg.form.name = "AfterStop"
	staleCB()
	if staleDone || pg.form.name != "AfterStop" {
		t.Fatalf("stale callback after stopSnippetsPage took effect: done=%v name=%q", staleDone, pg.form.name)
	}
}

func TestSnippetPageTabLifecycleAndEntryPoints(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()

	// Action registration and command palette deduplication.
	if !slices.Contains(keymap.Actions(), actionSnippetsManage) {
		t.Fatalf("keymap.Actions() missing %q", actionSnippetsManage)
	}
	if _, ok := actionNames[actionSnippetsManage]; !ok {
		t.Fatalf("actionNames missing %q", actionSnippetsManage)
	}
	if _, ok := w.cmds[actionSnippetsManage]; !ok {
		t.Fatalf("w.cmds missing %q", actionSnippetsManage)
	}
	manageCount := 0
	for _, cmd := range w.omniCommands() {
		if cmd.action == actionSnippetsManage {
			manageCount++
			if cmd.disabled {
				t.Fatal("snippets.manage should not be disabled in command palette")
			}
		}
	}
	if manageCount != 1 {
		t.Fatalf("snippets.manage appeared %d times in omniCommands, want 1", manageCount)
	}

	// Settings search matches both English and Chinese keywords.
	searchTexts := strings.ToLower(strings.Join(snippetsSettingsSearchTexts(catEditor), " "))
	for _, kw := range []string{"snippets", "代码片段"} {
		if !strings.Contains(searchTexts, kw) {
			t.Errorf("settings search texts %q missing keyword %q", searchTexts, kw)
		}
	}

	// Opening from an active Go text tab sets initial language filter to "go".
	goTab := &docTab{
		id:   w.nextID,
		path: filepath.Join(t.TempDir(), "main.go"),
		kind: kindText,
		st:   &editor.State{Buffer: editor.NewBuffer("package main\n")},
	}
	w.nextID++
	w.tabs = append(w.tabs, goTab)
	w.active = goTab.id
	w.groupActive[0] = goTab.id

	w.openSnippetsPage()
	if w.snippets.page.langFilter != "go" {
		t.Fatalf("initial langFilter = %q, want %q", w.snippets.page.langFilter, "go")
	}
	snipTab := w.activeTab()
	if snipTab == nil || snipTab.kind != kindSnippets {
		t.Fatalf("active tab = %+v, want kindSnippets", snipTab)
	}
	if snipTab.file() != "" {
		t.Fatalf("kindSnippets file() = %q, want empty", snipTab.file())
	}

	// Single-instance check: calling openSnippetsPage again activates existing tab.
	w.activate(goTab.id, false)
	w.openSnippetsPage()
	snipCount := 0
	for _, tab := range w.tabs {
		if tab.kind == kindSnippets {
			snipCount++
		}
	}
	if snipCount != 1 || w.activeTab() != snipTab {
		t.Fatalf("expected single kindSnippets tab active, count=%d active=%+v", snipCount, w.activeTab())
	}

	// Omitted from session persistence.
	st := w.sessionState()
	for _, stTab := range st.Tabs {
		if stTab.Path == snippetsPagePath {
			t.Fatal("kindSnippets tab must not be persisted in sessionState")
		}
	}

	// Split tab shares snippetsPage state.
	w.splitTab(snipTab.id)
	if !w.splitOpen {
		t.Fatal("expected splitOpen after splitting kindSnippets tab")
	}
	peer := w.activeTabIn(1)
	if peer == nil || peer.kind != kindSnippets || peer.snippetsPage != &w.snippets.page {
		t.Fatalf("expected split peer kindSnippets sharing snippetsPage, got %+v", peer)
	}

	// Dirty state reflects in tab.dirty(), prompts on unsaved switch and close, and Mod+S (saveActive) saves.
	w.requestNewSnippet()
	w.snippets.page.form.name = "Shortcut Save"
	w.snippets.page.form.prefixes = []string{"sc"}
	w.snippets.page.form.setLevel(snippets.LevelUser)
	w.snippets.page.form.setBodyText("saved()")
	if !snipTab.dirty() || !peer.dirty() {
		t.Fatal("expected kindSnippets tabs to report dirty()")
	}

	// Closing just one split copy does NOT prompt because peer survives.
	if dirty := w.dirtyTabsForClose([]int{peer.id}, false); len(dirty) != 0 {
		t.Fatalf("closing one split peer should not prompt while other survives, got %v", dirty)
	}
	// Closing both split copies lists the snippets page once.
	if dirty := w.dirtyTabsForClose([]int{snipTab.id, peer.id}, false); len(dirty) != 1 {
		t.Fatalf("closing both split peers should prompt once, got %v", dirty)
	}

	// Switching while dirty opens unsaved prompt dialog.
	w.requestNewSnippet()
	if w.snippets.page.unsaved == nil || !w.snippets.page.unsaved.open {
		t.Fatal("expected unsaved prompt dialog when clicking New while dirty")
	}
	w.snippets.page.unsaved = nil

	// file.save (saveActive) saves the dirty snippet.
	w.saveActive()
	if snipTab.dirty() {
		t.Fatal("expected saveActive() on kindSnippets tab to save and clear dirty flag")
	}
	if _, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{
		level: snippets.LevelUser,
		file:  filepath.Join(userData, "snippets", "default.code-snippets"),
		name:  "Shortcut Save",
	}); !ok {
		t.Fatal("expected Shortcut Save to be persisted by saveActive()")
	}
}

func TestSnippetPagePreviewAndLanguageMapping(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.stopSnippets)
	w.openSnippetsPage()
	pg := &w.snippets.page

	// Language mapping picks first language known to MyGo.
	if lang, id := firstEditorLanguage([]string{"haskell", "typescriptreact", "go"}); lang == nil || id != "typescriptreact" {
		t.Fatalf("firstEditorLanguage = (%v, %q), want (TypeScript, typescriptreact)", lang, id)
	}
	if lang, _ := firstEditorLanguage([]string{"haskell", "plaintext"}); lang != nil {
		t.Fatalf("expected nil editor language for unmapped/plaintext, got %v", lang)
	}

	// Preview falls back to sample filename (example.go) when no text tab is open.
	pg.form.startNew(snippets.LevelUser)
	pg.form.languages = []string{"go"}
	pg.form.setBodyText("// ${TM_FILENAME}\nfmt.Println(${1:\"hello\"})$0")
	text, err := w.snippetPreviewResult()
	if err != nil {
		t.Fatalf("unexpected syntax error: %v", err)
	}
	want := "// example.go\nfmt.Println(\"hello\")"
	if text != want {
		t.Fatalf("preview = %q, want %q", text, want)
	}

	// Invalid snippet syntax reports error from snippets.Validate.
	pg.form.setBodyText("broken(${1:unclosed")
	_, err = w.snippetPreviewResult()
	if err == nil {
		t.Fatal("expected syntax error for unclosed placeholder")
	}

	// Preview cache reuses cached result when buffer/selection are unchanged and
	// recomputes when selection offsets change for selection-using snippets.
	refTab := &docTab{
		id:   w.nextID,
		path: filepath.Join(t.TempDir(), "ref.go"),
		kind: kindText,
		st:   &editor.State{Buffer: editor.NewBuffer("alpha beta gamma")},
	}
	w.nextID++
	w.tabs = append(w.tabs, refTab)
	pg.previewTab = refTab
	refTab.st.Select(0, 5) // "alpha"
	pg.form.setBodyText("wrap(${TM_SELECTED_TEXT})")
	got1, err := w.snippetPreviewResult()
	if err != nil || got1 != "wrap(alpha)" {
		t.Fatalf("preview with selection = (%q, %v), want (wrap(alpha), nil)", got1, err)
	}
	// Cache hit with identical buffer version & selection offsets.
	got1Again, err := w.snippetPreviewResult()
	if err != nil || got1Again != "wrap(alpha)" {
		t.Fatalf("cached preview = (%q, %v), want (wrap(alpha), nil)", got1Again, err)
	}
	// Changing selection offsets invalidates cache and updates preview.
	refTab.st.Select(6, 10) // "beta"
	got2, err := w.snippetPreviewResult()
	if err != nil || got2 != "wrap(beta)" {
		t.Fatalf("preview after selection move = (%q, %v), want (wrap(beta), nil)", got2, err)
	}
}

func TestSnippetPageSplitBuildAndNarrowLayout(t *testing.T) {
	userData := t.TempDir()
	dirs := snippets.Dirs{User: filepath.Join(userData, "snippets")}
	// Include duplicate triggers and duplicate scope languages from an external file.
	writeSnippetTestFile(t, dirs.User, "default.code-snippets", `{
		"Dup Chips": {
			"prefix": ["dup", "dup"],
			"scope": "go, go",
			"body": ["fmt.Println($1)$0"],
			"description": "Duplicate triggers and languages"
		}
	}`)

	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()
	w.openSnippetsPage()

	snipTab := w.activeTab()
	if snipTab == nil || snipTab.kind != kindSnippets {
		t.Fatal("expected kindSnippets tab")
	}
	w.splitTab(snipTab.id)
	peer := w.activeTabIn(1)
	if peer == nil || peer.kind != kindSnippets || peer.snippetsView == nil || peer.snippetsView == snipTab.snippetsView {
		t.Fatalf("expected split peer to have its own snippetsView, got %+v vs %+v", peer.snippetsView, snipTab.snippetsView)
	}

	// 1. Wide split view (both groups >= SettingsContentMax so BOTH left list and
	// right form — including Handles, ListState, and editor.State — build simultaneously).
	w.leftOpen = false
	tt := ui.NewTester(w.View, 1600, 800)
	w.snippets.page.query = "no-such-snippet-xyz"
	tt.Frame()
	tt.Frame()

	// 2. Wide split view with populated list + duplicate trigger/language chips must build cleanly.
	w.snippets.page.query = ""
	tt.Frame()
	tt.Frame()
	if w.snippets.page.form.mode != snippetFormEdit || w.snippets.page.form.name != "Dup Chips" {
		t.Fatalf("expected populated split view to select Dup Chips, mode=%v name=%q", w.snippets.page.form.mode, w.snippets.page.form.name)
	}

	// Verify chip remove buttons use IconButton (localized label + tooltip) and duplicate chips have distinct keys.
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsRemoveTrigger("dup")); !ok {
		t.Fatal("expected localized IconButton for trigger chip removal")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsRemoveLanguage(snippetLanguageName("go"))); !ok {
		t.Fatal("expected localized IconButton for language chip removal")
	}
	// Clicking one duplicate trigger chip removes only one occurrence.
	if err := tt.Click(locales.SnippetsRemoveTrigger("dup")); err != nil {
		t.Fatalf("clicking trigger chip remove button failed: %v", err)
	}
	tt.Frame()
	if len(w.snippets.page.form.prefixes) != 1 || w.snippets.page.form.prefixes[0] != "dup" {
		t.Fatalf("expected 1 remaining duplicate trigger after removing one chip, got %v", w.snippets.page.form.prefixes)
	}
	w.snippets.page.form.revert()

	// 3. Narrow split group (< SetupDialogWidth) switches to single-column mode and toggles between list & form cleanly.
	if layout := computeSnippetsLayout(theme.SetupDialogWidth - 1); !layout.singleCol {
		t.Fatalf("expected singleCol below SetupDialogWidth, got %+v", layout)
	}
	if layout := computeSnippetsLayout(theme.SetupDialogWidth); layout.singleCol || layout.leftW != theme.LeftPanelMin {
		t.Fatalf("expected compact two-column at SetupDialogWidth, got %+v", layout)
	}
	if layout := computeSnippetsLayout(theme.SettingsContentMax); layout.singleCol || layout.leftW != theme.LeftPanelWidth {
		t.Fatalf("expected full two-column at SettingsContentMax, got %+v", layout)
	}

	w.splitRatio = splitRatioMin // group 0 ~20% width (narrow)
	narrowTT := ui.NewTester(w.View, 1000, 600)
	narrowTT.Frame()
	narrowTT.Frame() // committed bounds activate single-column mode in group 0
	snipTab.snippetsView.narrowShowForm = true
	narrowTT.Frame()
	if _, ok := narrowTT.AccessByRole(ui.RoleButton, locales.SnippetsBackToList()); !ok {
		t.Fatal("expected Back to list IconButton in narrow single-column form view")
	}
	if err := narrowTT.Click(locales.SnippetsBackToList()); err != nil {
		t.Fatalf("clicking Back to list failed: %v", err)
	}
	narrowTT.Frame()
	if snipTab.snippetsView.narrowShowForm {
		t.Fatal("clicking Back to list should switch narrow view back to list")
	}

	// 4. Without workspace, Project scope filter and location options are disabled in UI.
	w.snippets.page.levelFilter = snippetFilterProject
	narrowTT.Frame()
	if w.snippets.page.levelFilter != snippetFilterAll {
		t.Fatalf("without workspace, project level filter should clamp to All, got %v", w.snippets.page.levelFilter)
	}
}

func TestSnippetPageCloseResumesAfterAsyncIO(t *testing.T) {
	// A. Mod+S followed immediately by closing snippets tab waits for I/O and closes on clean success.
	t.Run("ModS_ThenClose_Success", func(t *testing.T) {
		userData := t.TempDir()
		w := New(Options{UserData: userData})
		t.Cleanup(w.stopSnippets)
		updates := make(chan func(), 16)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		snipTab := w.activeTab()
		pg := &w.snippets.page

		w.requestNewSnippet()
		pg.form.name = "CloseAfterSave"
		pg.form.prefixes = []string{"cas"}
		pg.form.setLevel(snippets.LevelUser)
		pg.form.setBodyText("ok()")

		w.saveActive() // Mod+S starts async save
		if !pg.saving {
			t.Fatal("expected async save in flight")
		}
		w.closeTabs([]int{snipTab.id})
		if w.closing == nil || !w.hasTab(snipTab) {
			t.Fatal("close should wait for in-flight snippet save")
		}

		drainUpdate(t, updates) // save completes
		if w.closing != nil {
			t.Fatal("w.closing should be cleared after save completes")
		}
		if w.hasTab(snipTab) {
			t.Fatal("snippets tab should close once in-flight save succeeds cleanly")
		}
	})

	// B. Mod+S + user keeps typing + close tab: after Save succeeds, tab stays dirty so confirm dialog opens.
	t.Run("ModS_EditMore_ThenClose_RePrompts", func(t *testing.T) {
		userData := t.TempDir()
		w := New(Options{UserData: userData})
		t.Cleanup(w.stopSnippets)
		updates := make(chan func(), 16)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		snipTab := w.activeTab()
		pg := &w.snippets.page

		w.requestNewSnippet()
		pg.form.name = "EditMore"
		pg.form.prefixes = []string{"em"}
		pg.form.setLevel(snippets.LevelUser)
		pg.form.setBodyText("v1()")

		w.saveActive()
		pg.form.bodyBuf.Set("v2()") // newer edit while save is in flight
		w.closeTabs([]int{snipTab.id})
		if w.closing == nil {
			t.Fatal("expected close waiting on in-flight save")
		}

		drainUpdate(t, updates) // save v1 completes, form remains dirty with v2
		if w.closing != nil {
			t.Fatal("w.closing should not stay hung")
		}
		if !w.hasTab(snipTab) || w.confirm == nil {
			t.Fatalf("expected confirm dialog for newer unsaved edit, hasTab=%v confirm=%+v", w.hasTab(snipTab), w.confirm)
		}
		if pg.form.bodyText() != "v2()" {
			t.Fatalf("newer edit lost: body=%q", pg.form.bodyText())
		}
	})

	// C. Mod+S + immediate window close when Save FAILS (ErrConflict): w.closing aborts cleanly and other tabs can close.
	t.Run("ModS_ThenWindowClose_FailureAbortsClose", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"ConflictOne": { "prefix": "cf", "body": ["orig()"] }
		}`)
		w := New(Options{UserData: userData})
		t.Cleanup(w.stopSnippets)
		updates := make(chan func(), 16)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		snipTab := w.activeTab()
		otherTab := makeEditorTab(w.nextID, "other.txt", "clean")
		w.nextID++
		w.tabs = append(w.tabs, otherTab)
		pg := &w.snippets.page

		orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "ConflictOne"})
		if !ok {
			t.Fatal("expected ConflictOne")
		}
		w.requestSelectSnippet(orig)
		// Modify disk file behind form's back so Save fails with ErrConflict.
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"ConflictOne": { "prefix": "cf", "body": ["external()"] }
		}`)
		pg.form.setBodyText("local()")

		w.saveActive()
		cancelled := false
		w.requestClose(&closeRequest{ids: w.tabIDs(), saveSession: true, cancel: func() { cancelled = true }})
		if w.closing == nil {
			t.Fatal("expected window close waiting on in-flight save")
		}

		drainUpdate(t, updates) // save fails with ErrConflict
		if w.closing != nil || !cancelled {
			t.Fatalf("expected close request to abort on save failure: closing=%v cancelled=%v", w.closing, cancelled)
		}
		if !w.hasTab(snipTab) || pg.form.bodyText() != "local()" {
			t.Fatalf("expected snippets tab and local draft preserved: hasTab=%v body=%q", w.hasTab(snipTab), pg.form.bodyText())
		}
		// Closing another clean file tab must NOT be blocked by a hung w.closing.
		w.closeTabs([]int{otherTab.id})
		if w.hasTab(otherTab) {
			t.Fatal("subsequent close of another tab was blocked")
		}
	})

	// D. Async Delete + immediate tab close resumes and closes on success, and aborts on failure.
	t.Run("Delete_ThenClose_SuccessAndFailure", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"DelOK": { "prefix": "dok", "body": ["a()"] },
			"DelConflict": { "prefix": "dcf", "body": ["b()"] }
		}`)
		w := New(Options{UserData: userData})
		t.Cleanup(w.stopSnippets)
		updates := make(chan func(), 16)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		snipTab := w.activeTab()

		// Failure (ErrConflict) aborts pending close.
		delCF, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "DelConflict"})
		w.requestSelectSnippet(delCF)
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"DelOK": { "prefix": "dok", "body": ["a()"] },
			"DelConflict": { "prefix": "dcf", "body": ["external()"] }
		}`)
		w.deleteSnippet(delCF)
		cancelled := false
		w.requestClose(&closeRequest{ids: []int{snipTab.id}, cancel: func() { cancelled = true }})
		drainUpdate(t, updates)
		if w.closing != nil || !cancelled || !w.hasTab(snipTab) {
			t.Fatalf("failed delete should abort close: closing=%v cancelled=%v hasTab=%v", w.closing, cancelled, w.hasTab(snipTab))
		}
		w.snippets.page.conflict = nil

		// Success resumes and closes tab.
		delOK, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "DelOK"})
		w.requestSelectSnippet(delOK)
		w.deleteSnippet(delOK)
		w.closeTabs([]int{snipTab.id})
		if w.closing == nil {
			t.Fatal("expected close waiting on in-flight delete")
		}
		drainUpdate(t, updates) // delete succeeds
		if w.closing != nil || w.hasTab(snipTab) {
			t.Fatalf("successful delete should finish pending close: closing=%v hasTab=%v", w.closing, w.hasTab(snipTab))
		}
	})
}

func TestSnippetPageDeleteConflictAndDialogFocus(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Target": { "prefix": "tgt", "body": ["localCopy()"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "Target"})
	if !ok {
		t.Fatal("expected Target in library")
	}
	w.requestSelectSnippet(orig)

	// External edit causes Delete to return ErrConflict.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Target": { "prefix": "tgt", "body": ["externalEdit()"] }
	}`)
	w.deleteSnippet(orig)
	if pg.conflict == nil || !pg.conflict.open || !pg.conflict.isDelete {
		t.Fatalf("expected delete conflict state, got %+v", pg.conflict)
	}

	// Render conflict dialog: Cancel (first button) has focus, AND Save as New is available for delete conflict.
	tt := ui.NewTester(w.View, 1000, 700)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsConflictSaveAsNew()); !ok {
		t.Fatal("delete conflict dialog must offer Save as New Snippet")
	}
	if cancelBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionCancel()); !ok || !cancelBtn.Focused {
		t.Fatalf("conflict dialog should focus first actionable button (Cancel), got ok=%v focused=%v", ok, cancelBtn.Focused)
	}

	// Click Save as New Snippet: persists local snapshot with prev=nil alongside external version.
	if err := tt.Click(locales.SnippetsConflictSaveAsNew()); err != nil {
		t.Fatalf("clicking Save as New failed: %v", err)
	}
	tt.Frame()
	if pg.conflict != nil || pg.dirty() {
		t.Fatalf("expected clean state after Save as New, conflict=%+v dirty=%v", pg.conflict, pg.dirty())
	}
	lib := w.snippetLibrary()
	ext, okExt := findSnippetByTarget(lib, snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "Target"})
	if !okExt || ext.Body != "externalEdit()" {
		t.Fatalf("external snippet should remain intact, got ok=%v snippet=%+v", okExt, ext)
	}
	if pg.form.original == nil || pg.form.original.Name == "Target" || pg.form.original.Body != "localCopy()" {
		t.Fatalf("expected saved new copy with localCopy(), got %+v", pg.form.original)
	}
}

func TestSnippetPageSyntaxErrorBlocksAllSavePaths(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	w.requestNewSnippet()
	pg.form.name = "BrokenSyntax"
	pg.form.prefixes = []string{"brk"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("bad(${1:unclosed")

	if w.canSaveSnippetsPage() {
		t.Fatal("canSaveSnippetsPage must be false when snippets.Validate fails")
	}
	savedOK := true
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if savedOK {
		t.Fatal("saveSnippetsPage must refuse invalid snippet syntax")
	}
	w.saveActive() // Mod+S
	if !pg.dirty() {
		t.Fatal("Mod+S must not save invalid snippet syntax")
	}
	userFile := filepath.Join(userData, "snippets", "default.code-snippets")
	if _, err := os.Stat(userFile); err == nil {
		t.Fatal("invalid syntax snippet must not be written to disk")
	}

	// Unsaved prompt dialog disables Save when syntax is invalid.
	w.requestNewSnippet()
	if pg.unsaved == nil || !pg.unsaved.open {
		t.Fatal("expected unsaved prompt dialog")
	}
	tt := ui.NewTester(w.View, 1000, 700)
	tt.Frame()
	if saveBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionSave()); !ok || !saveBtn.Disabled {
		t.Fatalf("unsaved dialog Save button must be disabled on syntax error, ok=%v disabled=%v", ok, saveBtn.Disabled)
	}
}

func TestSnippetPageDuplicateReadsPostPromptSnapshot(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Original": { "prefix": "orig", "body": ["bodyA"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "Original"})
	if !ok {
		t.Fatal("expected Original in library")
	}
	w.requestSelectSnippet(orig)

	// Edit A -> B, click Duplicate, choose Save -> duplicate must contain B!
	pg.form.setBodyText("bodyB")
	w.requestDuplicateSnippet()
	if pg.unsaved == nil || !pg.unsaved.open {
		t.Fatal("expected unsaved prompt before duplicate")
	}
	tt := ui.NewTester(w.View, 1000, 700)
	tt.Frame()
	if err := tt.Click(locales.ActionSave()); err != nil {
		t.Fatalf("clicking Save in unsaved dialog failed: %v", err)
	}
	tt.Frame()
	if pg.form.mode != snippetFormNew || pg.form.bodyText() != "bodyB" {
		t.Fatalf("duplicate after Save should have bodyB, got mode=%v body=%q", pg.form.mode, pg.form.bodyText())
	}
	savedOrig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "Original"})
	if !ok || savedOrig.Body != "bodyB" {
		t.Fatalf("original should be saved as bodyB, got %+v", savedOrig)
	}

	// Discard draft, select Original (bodyB), edit -> bodyC, click Duplicate, choose Don't Save -> duplicate must contain bodyB!
	pg.form.revert()
	w.requestSelectSnippet(savedOrig)
	pg.form.setBodyText("bodyC")
	w.requestDuplicateSnippet()
	tt.Frame()
	if err := tt.Click(locales.ActionDontSave()); err != nil {
		t.Fatalf("clicking Don't Save in unsaved dialog failed: %v", err)
	}
	tt.Frame()
	if pg.form.mode != snippetFormNew || pg.form.bodyText() != "bodyB" {
		t.Fatalf("duplicate after Don't Save should have bodyB, got mode=%v body=%q", pg.form.mode, pg.form.bodyText())
	}
}

func TestSnippetPageCRLFRoundTrip(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	// Valid JSON snippet body containing CRLF line endings.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"CRLF Snippet": {
			"prefix": "crlf",
			"body": "line1\r\nline2\r\nline3",
			"description": "Original description"
		}
	}`)

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	userFile := filepath.Join(userDir, "default.code-snippets")
	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "CRLF Snippet"})
	if !ok {
		t.Fatal("expected CRLF Snippet in library")
	}
	const wantBody = "line1\r\nline2\r\nline3"
	if orig.Body != wantBody {
		t.Fatalf("loaded body = %q, want %q", orig.Body, wantBody)
	}

	// Opening CRLF snippet must NOT mark form dirty.
	w.requestSelectSnippet(orig)
	if pg.dirty() {
		t.Fatalf("freshly opened CRLF snippet should not be dirty (bodyText=%q vs orig=%q)", pg.form.bodyText(), orig.Body)
	}
	pg.form.revert()
	if pg.dirty() {
		t.Fatal("reverted CRLF snippet should not be dirty")
	}

	// Edit ONLY description and save -> disk body must preserve exact CRLF endings.
	pg.form.description = "Updated description only"
	if !pg.dirty() {
		t.Fatal("editing description should mark form dirty")
	}
	savedOK := false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK || pg.dirty() {
		t.Fatalf("expected save to succeed cleanly, savedOK=%v dirty=%v", savedOK, pg.dirty())
	}

	reloaded, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "CRLF Snippet"})
	if !ok {
		t.Fatal("expected CRLF Snippet after reload")
	}
	if reloaded.Description != "Updated description only" {
		t.Fatalf("reloaded description = %q, want %q", reloaded.Description, "Updated description only")
	}
	if reloaded.Body != wantBody {
		t.Fatalf("CRLF body was altered by description-only save: got %q, want %q", reloaded.Body, wantBody)
	}
}

func TestSnippetPageFilterAndExternalDeleteReconciliation(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Alpha": { "prefix": "aa", "scope": "go", "body": ["alpha()"] },
		"Beta": { "prefix": "bb", "scope": "go", "body": ["beta()"] }
	}`)

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page
	pg.levelFilter = snippetFilterUser

	userFile := filepath.Join(userDir, "default.code-snippets")
	alpha, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Alpha"})
	if !ok {
		t.Fatal("expected Alpha")
	}
	w.requestSelectSnippet(alpha)

	// 1. Filtering hides clean Alpha and leaves only Beta -> form reconciles to Beta.
	pg.query = "beta"
	w.ensureSnippetsPageSelection()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
		t.Fatalf("clean form should reselect visible Beta after filter, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// 2. Filtering to zero results clears clean form.
	pg.query = "no-match-zzz"
	w.ensureSnippetsPageSelection()
	if pg.form.mode != snippetFormEmpty || pg.selectedKey != "" {
		t.Fatalf("clean form should clear when filter matches nothing, got mode=%v selectedKey=%q", pg.form.mode, pg.selectedKey)
	}

	// 3. Clearing filter restores selection; deleting selected clean item externally reselects remaining visible item.
	pg.query = ""
	w.ensureSnippetsPageSelection()
	w.requestSelectSnippet(alpha)
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Beta": { "prefix": "bb", "scope": "go", "body": ["beta()"] }
	}`)
	w.reloadSnippets()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
		t.Fatalf("clean form should reselect Beta after Alpha deleted externally, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// 4. Deleting selected DIRTY item externally preserves local draft and flags sourceMissing;
	// saving recreates it as a new snippet cleanly.
	pg.form.setBodyText("betaLocalDraft()")
	if !pg.dirty() {
		t.Fatal("expected dirty form")
	}
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{}`)
	w.reloadSnippets()
	if !pg.form.sourceMissing || pg.form.bodyText() != "betaLocalDraft()" || !pg.dirty() {
		t.Fatalf("dirty form should be retained with sourceMissing=true, got missing=%v body=%q dirty=%v", pg.form.sourceMissing, pg.form.bodyText(), pg.dirty())
	}

	recreatedOK := false
	w.saveSnippetsPage(func(ok bool) { recreatedOK = ok })
	if !recreatedOK || pg.form.sourceMissing || pg.dirty() {
		t.Fatalf("saving sourceMissing draft should recreate cleanly, ok=%v missing=%v dirty=%v", recreatedOK, pg.form.sourceMissing, pg.dirty())
	}
	if recreated, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Beta"}); !ok || recreated.Body != "betaLocalDraft()" {
		t.Fatalf("expected recreated Beta on disk, got ok=%v snippet=%+v", ok, recreated)
	}
}

func TestSnippetPageFirstUseLanguageOverrideAndBottomMax(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()

	// 1. First-use banner appears even when built-in snippets are present under All filter.
	allRows := filterSnippetPageItems(w.snippetLibrary(), snippetFilterAll, "", "")
	if len(allRows) == 0 {
		t.Fatal("expected built-in rows")
	}
	if !shouldShowFirstUseBanner(w.snippetLibrary(), snippetFilterAll, "", len(allRows)) {
		t.Fatal("expected first-use banner when no user/project snippets exist")
	}
	if shouldShowFirstUseBanner(w.snippetLibrary(), snippetFilterBuiltin, "", len(allRows)) {
		t.Fatal("first-use banner should not appear under Built-in filter")
	}

	// 2. Language override on untitled tab sets initial language filter to "go".
	untitled := w.newUntitledTab()
	w.setTabLanguage(untitled, languageFor("a.go"))

	// Also verify bottom panel maximized is restored on first open via standard activate flow.
	w.bottomOpen = true
	w.bottomMax = true
	w.openSnippetsPage()
	if w.bottomMax {
		t.Fatal("opening snippets page while bottom panel is maximized must clear bottomMax")
	}
	if w.snippets.page.langFilter != "go" {
		t.Fatalf("untitled tab overridden to Go: langFilter = %q, want %q", w.snippets.page.langFilter, "go")
	}

	// 3. Language override on .go tab to Python overrides management page initial
	// filter ONLY; snippetLanguageForTab (used by insert/surround picker) stays
	// consistent with editor completion ("go").
	goTab := &docTab{
		id:   w.nextID,
		path: filepath.Join(t.TempDir(), "main.go"),
		kind: kindText,
		st:   &editor.State{Buffer: editor.NewBuffer("package main\n")},
	}
	w.nextID++
	w.tabs = append(w.tabs, goTab)
	w.activate(goTab.id, false)
	w.setTabLanguage(goTab, languageFor("a.py"))
	if got := w.snippetLanguageForTab(goTab); got != "go" {
		t.Fatalf("snippetLanguageForTab(.go overridden to Python) = %q, want %q (consistent with completion)", got, "go")
	}
	w.openSnippetsPage()
	if w.snippets.page.langFilter != "python" {
		t.Fatalf(".go tab overridden to Python: langFilter = %q, want %q", w.snippets.page.langFilter, "python")
	}

	// 4. Language override to Plain Text (nil) selects "plaintext" on management page
	// while keeping snippetLanguageForTab on "go".
	w.activate(goTab.id, false)
	w.setTabLanguage(goTab, nil)
	if got := w.snippetLanguageForTab(goTab); got != "go" {
		t.Fatalf("snippetLanguageForTab(.go overridden to Plain Text) = %q, want %q", got, "go")
	}
	w.openSnippetsPage()
	if w.snippets.page.langFilter != "plaintext" {
		t.Fatalf(".go tab overridden to Plain Text: langFilter = %q, want %q", w.snippets.page.langFilter, "plaintext")
	}

	// 5. After creating one user snippet, first-use banner disappears.
	pg := &w.snippets.page
	w.requestNewSnippet()
	pg.form.name = "First Custom"
	pg.form.prefixes = []string{"fc"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("first()")
	w.saveSnippetsPage(nil)
	if shouldShowFirstUseBanner(w.snippetLibrary(), snippetFilterAll, "", len(allRows)+1) {
		t.Fatal("first-use banner should disappear once a custom snippet exists")
	}
}

func TestSnippetPageSwitchMenusWithoutHandleDoubleBind(t *testing.T) {
	userData := t.TempDir()
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	w.reloadSnippets()
	w.openSnippetsPage()
	w.requestNewSnippet()

	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()
	tt.Frame()

	// Insert Variable trigger must be a localized button anchor.
	varBtn, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsInsertVariable())
	if !ok || varBtn.Disabled {
		t.Fatalf("expected enabled Insert Variable IconButton, ok=%v disabled=%v", ok, varBtn.Disabled)
	}

	// 1. Standard click: open Add Language dropdown, keep open, directly click Insert Variable.
	if err := tt.Click(locales.SnippetsAddLanguage()); err != nil {
		t.Fatalf("Click(Add Language): %v", err)
	}
	if !strings.HasPrefix(w.menu.id, "snippets-lang-picker-") {
		t.Fatalf("expected language picker menu open, got menu.id=%q", w.menu.id)
	}
	langMenuID := w.menu.id

	firstVar := snippets.Variables()[0]
	if err := tt.Click(locales.SnippetsInsertVariable()); err != nil {
		t.Fatalf("Click(Insert Variable) while language picker open: %v", err)
	}
	if !strings.HasPrefix(w.menu.id, "snippets-var-picker-") || !tt.HasText(firstVar) {
		t.Fatalf("expected variable picker menu open with %s, menu.id=%q texts=%v", firstVar, w.menu.id, tt.Texts())
	}

	// 2. Same-frame coalesced click / press reproduction: language picker is STILL
	// open during the exact build pass in which Insert Variable receives its click.
	// Before the fix this panicked with "ui: Handle bound to two controls in one build".
	if err := tt.Click(locales.SnippetsAddLanguage()); err != nil {
		t.Fatalf("re-open Add Language: %v", err)
	}
	if w.menu.id != langMenuID {
		t.Fatalf("expected %q open, got %q", langMenuID, w.menu.id)
	}
	varBtn, ok = tt.AccessByRole(ui.RoleButton, locales.SnippetsInsertVariable())
	if !ok {
		t.Fatal("missing Insert Variable button")
	}
	vx := varBtn.Bounds.X + varBtn.Bounds.W/2
	vy := varBtn.Bounds.Y + varBtn.Bounds.H/2
	tt.Press(vx, vy)
	// Re-arm langMenuID before Release so both lang-picker overlay and varBtn click
	// coincide in the same build pass (matching macOS coalesced click / automation press).
	w.openAnchoredMenu(langMenuID, nil)
	tt.Release(vx, vy)
	if !strings.HasPrefix(w.menu.id, "snippets-var-picker-") || !tt.HasText(firstVar) {
		t.Fatalf("same-frame switch to variable picker failed, menu.id=%q texts=%v", w.menu.id, tt.Texts())
	}

	// Selecting a variable inserts it and closes the menu.
	if err := tt.Click(firstVar); err != nil {
		t.Fatalf("Click(%s): %v", firstVar, err)
	}
	if w.menu.id != "" {
		t.Fatalf("expected menu closed after selecting variable, got %q", w.menu.id)
	}
	if got := w.snippets.page.form.bodyText(); got != "${"+firstVar+"}" {
		t.Fatalf("body after inserting %s = %q, want %q", firstVar, got, "${"+firstVar+"}")
	}

	// 3. Reverse direction (var-picker -> lang-picker) and filter -> picker also work cleanly.
	if err := tt.Click(locales.SnippetsInsertVariable()); err != nil {
		t.Fatalf("Click(Insert Variable) #2: %v", err)
	}
	if err := tt.Click(locales.SnippetsAddLanguage()); err != nil {
		t.Fatalf("Click(Add Language) while var picker open: %v", err)
	}
	if w.menu.id != langMenuID {
		t.Fatalf("expected language picker open after reverse switch, got %q", w.menu.id)
	}
}

func TestSnippetPageConflictSaveAsNewUsesLiveDraft(t *testing.T) {
	t.Run("SaveConflict_PreservesEditsTypedAfterSubmit", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"LiveSave": { "prefix": "ls", "body": ["orig()"] }
		}`)
		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		pg := &w.snippets.page

		orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "LiveSave"})
		if !ok {
			t.Fatal("expected LiveSave")
		}
		w.requestSelectSnippet(orig)

		// External disk modification so Save returns ErrConflict.
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"LiveSave": { "prefix": "ls", "body": ["external()"] }
		}`)
		pg.form.bodyBuf.Set("bodyA()")
		w.saveSnippetsPage(nil)
		saveCB := takeUpdate(t, updates)

		// User keeps typing B while Save A is in flight.
		pg.form.bodyBuf.Set("bodyB()")
		saveCB()
		if pg.conflict == nil || !pg.conflict.open || pg.conflict.isDelete {
			t.Fatalf("expected save conflict dialog, got %+v", pg.conflict)
		}

		tt := ui.NewTester(w.View, 1000, 700)
		tt.Frame()
		if err := tt.Click(locales.SnippetsConflictSaveAsNew()); err != nil {
			t.Fatalf("Click(Save as New): %v", err)
		}
		drainUpdate(t, updates) // save as new
		drainUpdate(t, updates) // reload

		if pg.conflict != nil || pg.dirty() {
			t.Fatalf("expected clean state after Save as New, conflict=%+v dirty=%v", pg.conflict, pg.dirty())
		}
		if pg.form.original == nil || pg.form.original.Body != "bodyB()" || pg.form.original.Name == "LiveSave" {
			t.Fatalf("expected newly saved snippet to persist bodyB(), got %+v", pg.form.original)
		}
		ext, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "LiveSave"})
		if !ok || ext.Body != "external()" {
			t.Fatalf("external original should remain intact, got ok=%v snippet=%+v", ok, ext)
		}
	})

	t.Run("SaveConflict_InvalidLiveDraftPreservedWithoutFallback", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"BadAfterSave": { "prefix": "bas", "body": ["orig()"] }
		}`)
		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		pg := &w.snippets.page

		orig, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "BadAfterSave"})
		w.requestSelectSnippet(orig)
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"BadAfterSave": { "prefix": "bas", "body": ["external()"] }
		}`)
		pg.form.bodyBuf.Set("validA()")
		w.saveSnippetsPage(nil)
		saveCB := takeUpdate(t, updates)

		// User types broken syntax while Save is in flight.
		pg.form.bodyBuf.Set("broken(${1:unclosed")
		saveCB()
		if pg.conflict == nil || !pg.conflict.open {
			t.Fatalf("expected conflict dialog, got %+v", pg.conflict)
		}

		tt := ui.NewTester(w.View, 1000, 700)
		tt.Frame()
		if err := tt.Click(locales.SnippetsConflictSaveAsNew()); err != nil {
			t.Fatalf("Click(Save as New): %v", err)
		}
		if pg.conflict != nil || pg.saving {
			t.Fatalf("expected conflict dismissed and no write launched, conflict=%+v saving=%v", pg.conflict, pg.saving)
		}
		if pg.form.bodyText() != "broken(${1:unclosed" || !pg.form.attempted {
			t.Fatalf("invalid live draft must be preserved for fixing without reverting to validA, body=%q attempted=%v", pg.form.bodyText(), pg.form.attempted)
		}
		// Verify no copy was written to disk.
		lib, _ := snippets.Load(context.Background(), w.snippetDirs())
		for _, s := range lib.All() {
			if s.Level == snippets.LevelUser && s.Name != "BadAfterSave" {
				t.Fatalf("unexpected snippet persisted on failed validation: %+v", s)
			}
		}
	})

	t.Run("DeleteConflict_UsesLiveDraftAndPreservesInvalidDraft", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"DelLive": { "prefix": "dl", "body": ["orig()"] }
		}`)
		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		pg := &w.snippets.page

		orig, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "DelLive"})
		w.requestSelectSnippet(orig)
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"DelLive": { "prefix": "dl", "body": ["external()"] }
		}`)

		// 1. Delete conflict while draft is INVALID: must NOT fall back to disk orig()!
		pg.form.name = ""
		pg.form.bodyBuf.Set("unsavedUserInput()")
		w.deleteSnippet(orig)
		drainUpdate(t, updates)
		if pg.conflict == nil || !pg.conflict.isDelete {
			t.Fatalf("expected delete conflict, got %+v", pg.conflict)
		}
		w.saveSnippetsPageAsNew()
		if pg.saving || pg.form.name != "" || pg.form.bodyText() != "unsavedUserInput()" || !pg.form.attempted {
			t.Fatalf("invalid draft on delete conflict must stay intact without falling back to disk original: saving=%v name=%q body=%q attempted=%v",
				pg.saving, pg.form.name, pg.form.bodyText(), pg.form.attempted)
		}

		// 2. Fix name, trigger Delete conflict again, keep editing while Delete is in flight -> Save as New persists latest edit.
		pg.form.name = "DelLive"
		pg.form.bodyBuf.Set("duringDelete1()")
		w.deleteSnippet(orig)
		delCB := takeUpdate(t, updates)
		pg.form.bodyBuf.Set("duringDelete2()")
		delCB()
		if pg.conflict == nil || !pg.conflict.isDelete {
			t.Fatalf("expected delete conflict #2, got %+v", pg.conflict)
		}
		w.saveSnippetsPageAsNew()
		drainUpdate(t, updates) // save
		drainUpdate(t, updates) // reload
		if pg.form.original == nil || pg.form.original.Body != "duringDelete2()" {
			t.Fatalf("expected delete conflict Save as New to persist duringDelete2(), got %+v", pg.form.original)
		}
	})
}

func TestSnippetPageQuitApprovalInvalidatedBySubsequentEdits(t *testing.T) {
	makeApproved := func(t *testing.T) (*Workbench, quitApproval) {
		t.Helper()
		w := New(Options{UserData: t.TempDir()})
		t.Cleanup(w.stopSnippets)
		w.reloadSnippets()
		w.openSnippetsPage()
		pg := &w.snippets.page
		w.requestNewSnippet()
		pg.form.name = "QuitDraft"
		pg.form.prefixes = []string{"qd"}
		pg.form.setBodyText("initial()")
		w.updateFn = func(fn func()) { fn() }

		var approval quitApproval
		approved := false
		w.askQuitApproval(func(a quitApproval) {
			approved = true
			approval = a
		}, func() {})
		if w.confirm == nil {
			t.Fatal("expected close confirmation dialog for dirty snippets tab")
		}
		w.discardClose(w.confirm)
		if !approved || !approval.valid() {
			t.Fatalf("expected valid quit approval after Don't Save, approved=%v valid=%v", approved, approval.valid())
		}
		return w, approval
	}

	t.Run("BodyBufferVersionChange", func(t *testing.T) {
		w, approval := makeApproved(t)
		w.snippets.page.form.bodyBuf.Set("editedAfterApproval()")
		if approval.valid() {
			t.Fatal("editing snippet body after quit approval must invalidate approval")
		}
	})

	t.Run("DraftRevChange", func(t *testing.T) {
		w, approval := makeApproved(t)
		w.snippets.page.form.addPrefixToken("qd2")
		if approval.valid() {
			t.Fatal("changing snippet draftRev after quit approval must invalidate approval")
		}
	})

	t.Run("SessionIDChange", func(t *testing.T) {
		w, approval := makeApproved(t)
		w.snippets.page.form.startNew(snippets.LevelUser)
		w.snippets.page.form.name = "AnotherDraft"
		if approval.valid() {
			t.Fatal("changing snippet sessionID after quit approval must invalidate approval")
		}
	})
}

func TestSnippetPageSplitMergeThenWriteFailureAbortsClose(t *testing.T) {
	runCase := func(t *testing.T, isDelete bool) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"MergeFail": { "prefix": "mf", "body": ["orig()"] }
		}`)
		w := New(Options{UserData: userData})
		t.Cleanup(w.stopSnippets)
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)

		w.openSnippetsPage()
		tabA := w.activeTab()
		w.splitTab(tabA.id)
		tabB := w.activeTabIn(1)
		otherTab := makeEditorTab(w.nextID, "other.txt", "clean")
		w.nextID++
		w.tabs = append(w.tabs, otherTab)

		orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "MergeFail"})
		if !ok {
			t.Fatal("expected MergeFail")
		}
		w.requestSelectSnippet(orig)
		// Modify disk behind form's back so the write fails with ErrConflict.
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"MergeFail": { "prefix": "mf", "body": ["external()"] }
		}`)

		if isDelete {
			w.deleteSnippet(orig)
		} else {
			w.snippets.page.form.bodyBuf.Set("local()")
			w.saveSnippetsPage(nil)
		}
		if !w.snippets.page.saving {
			t.Fatal("expected snippet write in flight")
		}
		writeCB := takeUpdate(t, updates)

		// Request closing ONLY tab A while write is in flight.
		cancelled := false
		w.requestClose(&closeRequest{ids: []int{tabA.id}, cancel: func() { cancelled = true }})
		if w.closing == nil {
			t.Fatal("expected close request waiting on in-flight snippet write")
		}

		// Move tab A into tab B's group: merges and drops tab A!
		w.moveTabToOtherGroup(tabA.id)
		if w.hasTab(tabA) || !w.hasTab(tabB) {
			t.Fatalf("expected tabA dropped and tabB surviving: hasA=%v hasB=%v", w.hasTab(tabA), w.hasTab(tabB))
		}

		// Deliver failed write callback: w.closing must abort cleanly despite tabA being gone.
		writeCB()
		if w.closing != nil || !cancelled {
			t.Fatalf("failed write after split merge must abort close: closing=%v cancelled=%v", w.closing, cancelled)
		}

		// Subsequent close of an ordinary file tab must succeed without being blocked.
		w.closeTabs([]int{otherTab.id})
		if w.hasTab(otherTab) {
			t.Fatal("ordinary file tab close was blocked after split-merge write failure")
		}
	}

	t.Run("SaveFailure", func(t *testing.T) { runCase(t, false) })
	t.Run("DeleteFailure", func(t *testing.T) { runCase(t, true) })
}

func TestSnippetPageDuplicateDisabledWithoutBaseline(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"GoneLater": { "prefix": "gl", "body": ["orig()"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	// 1. New dirty draft has no saved baseline: Duplicate button is disabled and
	// requestDuplicateSnippet does not discard/empty the form.
	w.requestNewSnippet()
	pg.form.name = "UnsavedNew"
	pg.form.prefixes = []string{"un"}
	pg.form.setBodyText("hello()")

	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()
	if dupBtn, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsActionDuplicate()); !ok || !dupBtn.Disabled {
		t.Fatalf("Duplicate must be disabled for new unsaved draft: ok=%v disabled=%v", ok, dupBtn.Disabled)
	}
	w.requestDuplicateSnippet()
	if pg.unsaved != nil || pg.form.mode != snippetFormNew || pg.form.name != "UnsavedNew" || pg.form.bodyText() != "hello()" {
		t.Fatalf("requestDuplicateSnippet on new draft altered form: unsaved=%+v mode=%v name=%q body=%q",
			pg.unsaved, pg.form.mode, pg.form.name, pg.form.bodyText())
	}

	// 2. sourceMissing dirty edit also has no saved baseline: Duplicate is disabled.
	pg.form.revert()
	entry, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "GoneLater"})
	w.requestSelectSnippet(entry)
	pg.form.bodyBuf.Set("localDraft()")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{}`)
	w.reloadSnippets()
	if !pg.form.sourceMissing {
		t.Fatal("expected sourceMissing=true")
	}
	tt.Frame()
	if dupBtn, ok := tt.AccessByRole(ui.RoleButton, locales.SnippetsActionDuplicate()); !ok || !dupBtn.Disabled {
		t.Fatalf("Duplicate must be disabled when sourceMissing: ok=%v disabled=%v", ok, dupBtn.Disabled)
	}
	w.requestDuplicateSnippet()
	if pg.unsaved != nil || pg.form.bodyText() != "localDraft()" {
		t.Fatalf("requestDuplicateSnippet on sourceMissing altered draft: unsaved=%+v body=%q", pg.unsaved, pg.form.bodyText())
	}
}

func TestSnippetPageFilteredOutEditedSnippetBanner(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Alpha": { "prefix": "aa", "scope": "go", "body": ["alpha()"] },
		"Beta": { "prefix": "bb", "scope": "go", "body": ["beta()"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page
	pg.levelFilter = snippetFilterUser

	alpha, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "Alpha"})
	w.requestSelectSnippet(alpha)
	pg.form.bodyBuf.Set("alphaEdited()")

	// Filter so only Beta remains in the left list while right pane still edits Alpha.
	pg.query = "beta"
	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()
	wantBanner := locales.SnippetsFilteredOutHint("Alpha")
	if !tt.HasText(wantBanner) {
		t.Fatalf("expected filtered-out banner %q in right pane, texts=%v", wantBanner, tt.Texts())
	}

	// Clearing filter makes Alpha visible again and removes the banner.
	pg.query = ""
	tt.Frame()
	if tt.HasText(wantBanner) {
		t.Fatalf("filtered-out banner should disappear once Alpha matches filter again")
	}
}

func TestSnippetPagePendingSelectSurvivesIntermediateFrame(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Existing": { "prefix": "ex", "body": ["existing()"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	w.reloadSnippets()
	drainUpdate(t, updates)
	w.openSnippetsPage()
	pg := &w.snippets.page

	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()

	// Create a new snippet and save it asynchronously.
	w.requestNewSnippet()
	pg.form.name = "BrandNew"
	pg.form.prefixes = []string{"bn"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("brandNew()")

	w.saveSnippetsPage(nil)
	saveCB := takeUpdate(t, updates)
	saveCB() // marks saved, arms pendingSelect, starts async reloadSnippets
	reloadCB := takeUpdate(t, updates)

	// Render a frame BETWEEN save callback and reload callback while library is still stale.
	tt.Frame()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "BrandNew" {
		t.Fatalf("intermediate Frame() before reload clobbered pendingSelect: mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// Now deliver reload callback: BrandNew must remain selected and loaded.
	reloadCB()
	tt.Frame()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "BrandNew" || pg.selectedKey != snippetItemKey(*pg.form.original) {
		t.Fatalf("after reload, BrandNew should remain selected: mode=%v orig=%+v selectedKey=%q", pg.form.mode, pg.form.original, pg.selectedKey)
	}
}

func TestSnippetPageSourceParseFailurePreservesPrevAndConflictCheck(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "go.json", `{
		"GoHelper": { "prefix": "gh", "body": ["goHelper()"] }
	}`)
	goFile := filepath.Join(userDir, "go.json")
	defaultFile := filepath.Join(userDir, "default.code-snippets")

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: goFile, name: "GoHelper"})
	if !ok {
		t.Fatal("expected GoHelper from go.json")
	}
	w.requestSelectSnippet(orig)
	pg.form.bodyBuf.Set("goHelperEdited()")

	// Temporarily corrupt go.json externally -> Load reports Problem pointing to go.json.
	writeSnippetTestFile(t, userDir, "go.json", `{ broken json`)
	w.reloadSnippets()
	if len(w.snippetProblems()) == 0 {
		t.Fatal("expected snippet load problem for corrupted go.json")
	}
	if pg.form.sourceMissing {
		t.Fatal("temporary parse failure on source file must NOT set sourceMissing")
	}

	// Saving while go.json is broken uses original prev and returns ErrConflict
	// instead of silently creating a duplicate in default.code-snippets.
	savedOK := true
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if savedOK {
		t.Fatal("saving against corrupted source file must not succeed")
	}
	if pg.conflict == nil || !pg.conflict.open {
		t.Fatalf("expected ErrConflict against corrupted source file, got conflict=%+v", pg.conflict)
	}
	if _, err := os.Stat(defaultFile); err == nil {
		t.Fatal("must not create duplicate default.code-snippets while go.json has parse failure")
	}
	pg.conflict = nil

	// Repair go.json back to original content, reload, and save: updates go.json in place with no duplicate.
	writeSnippetTestFile(t, userDir, "go.json", `{
		"GoHelper": { "prefix": "gh", "body": ["goHelper()"] }
	}`)
	w.reloadSnippets()
	savedOK = false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("saving after repairing go.json should succeed")
	}
	if _, err := os.Stat(defaultFile); err == nil {
		t.Fatal("repaired go.json edit must stay in go.json without creating default.code-snippets")
	}
	updated, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: goFile, name: "GoHelper"})
	if !ok || updated.Body != "goHelperEdited()" {
		t.Fatalf("expected updated GoHelper in go.json, got ok=%v snippet=%+v", ok, updated)
	}
}

func TestSnippetPageDeleteDirtyWithoutFurtherEditsClearsCleanly(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Alpha": { "prefix": "aa", "body": ["alpha()"] },
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	w.reloadSnippets()
	drainUpdate(t, updates)
	w.openSnippetsPage()
	pg := &w.snippets.page
	pg.levelFilter = snippetFilterUser

	userFile := filepath.Join(userDir, "default.code-snippets")
	alpha, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Alpha"})
	w.requestSelectSnippet(alpha)

	// 1. Make Alpha dirty BEFORE confirming delete, then do NOT type anything further.
	pg.form.bodyBuf.Set("alphaDirtyBeforeDelete()")
	if !pg.dirty() {
		t.Fatal("expected Alpha dirty before delete")
	}
	w.deleteSnippet(alpha)
	drainUpdate(t, updates) // delete succeeds -> clears form, arms selectAfterDelete
	drainUpdate(t, updates) // reload -> selects Beta
	if pg.form.sourceMissing {
		t.Fatal("deleting a dirty snippet with no post-delete edits must NOT set sourceMissing")
	}
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
		t.Fatalf("expected clean reselection to Beta after deleting dirty Alpha, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// 2. If user DOES type new edits AFTER Delete is launched while in flight, preserve them with sourceMissing.
	beta, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Beta"})
	w.requestSelectSnippet(beta)
	w.deleteSnippet(beta)
	delCB := takeUpdate(t, updates)
	pg.form.bodyBuf.Set("typedAfterDeleteStarted()")
	delCB()
	drainUpdate(t, updates) // reload
	if !pg.form.sourceMissing || pg.form.bodyText() != "typedAfterDeleteStarted()" {
		t.Fatalf("edits typed after delete started should be preserved with sourceMissing, missing=%v body=%q", pg.form.sourceMissing, pg.form.bodyText())
	}
}

func TestSnippetPageStaleSaveCallbackSkipsPendingNavAndDuplicate(t *testing.T) {
	setup := func(t *testing.T) (*Workbench, chan func(), snippets.Snippet, snippets.Snippet, snippets.Snippet) {
		t.Helper()
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"A": { "prefix": "pa", "body": ["a()"] },
			"B": { "prefix": "pb", "body": ["b()"] },
			"C": { "prefix": "pc", "body": ["c()"] }
		}`)
		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		f := filepath.Join(userDir, "default.code-snippets")
		a, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: f, name: "A"})
		b, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: f, name: "B"})
		c, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: f, name: "C"})
		return w, updates, a, b, c
	}

	t.Run("PendingSelectSkippedAfterSwitchToC", func(t *testing.T) {
		w, updates, a, b, c := setup(t)
		pg := &w.snippets.page
		w.requestSelectSnippet(a)
		pg.form.bodyBuf.Set("aEdited()")

		// Click B on dirty A -> choose Save in unsaved dialog.
		w.requestSelectSnippet(b)
		tt := ui.NewTester(w.View, 1000, 700)
		tt.Frame()
		if err := tt.Click(locales.ActionSave()); err != nil {
			t.Fatalf("Click(Save): %v", err)
		}
		saveACB := takeUpdate(t, updates)

		// While A's Save is in flight, user selects C and clicks Don't Save.
		w.requestSelectSnippet(c)
		tt.Frame()
		if err := tt.Click(locales.ActionDontSave()); err != nil {
			t.Fatalf("Click(Don't Save): %v", err)
		}
		if pg.form.original == nil || pg.form.original.Name != "C" {
			t.Fatalf("expected C active before stale callback, got %+v", pg.form.original)
		}

		// Deliver stale Save callback for A: disk write still reloads, but UI stays on C (does NOT jump to B).
		saveACB()
		drainUpdate(t, updates) // reload
		if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "C" {
			t.Fatalf("stale save callback must not jump to B; want C, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
		}
		savedA, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: a.File, name: "A"})
		if !ok || savedA.Body != "aEdited()" {
			t.Fatalf("write result for A should still persist on disk, got ok=%v snippet=%+v", ok, savedA)
		}
	})

	t.Run("PendingDuplicateSkippedAfterSwitchToC", func(t *testing.T) {
		w, updates, a, _, c := setup(t)
		pg := &w.snippets.page
		w.requestSelectSnippet(a)
		pg.form.bodyBuf.Set("aForDup()")

		// Click Duplicate on dirty A -> choose Save in unsaved dialog.
		w.requestDuplicateSnippet()
		tt := ui.NewTester(w.View, 1000, 700)
		tt.Frame()
		if err := tt.Click(locales.ActionSave()); err != nil {
			t.Fatalf("Click(Save): %v", err)
		}
		saveACB := takeUpdate(t, updates)

		// While A's Save is in flight, switch to C via Don't Save.
		w.requestSelectSnippet(c)
		tt.Frame()
		if err := tt.Click(locales.ActionDontSave()); err != nil {
			t.Fatalf("Click(Don't Save): %v", err)
		}

		// Deliver stale Save callback: must NOT duplicate C!
		saveACB()
		drainUpdate(t, updates) // reload
		if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "C" {
			t.Fatalf("stale save callback must not duplicate C; got mode=%v orig=%+v name=%q", pg.form.mode, pg.form.original, pg.form.name)
		}
	})
}

func TestSnippetPageReloadSameBodyPreservesUndoAndCursor(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"KeepUndo": { "prefix": "ku", "body": ["one()"] }
	}`)
	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	tabA := w.activeTab()
	w.splitTab(tabA.id)
	tabB := w.activeTabIn(1)

	userFile := filepath.Join(userDir, "default.code-snippets")
	orig, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "KeepUndo"})
	w.requestSelectSnippet(orig)

	stA := tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB := tabB.snippetsView.ensureBodyState(&pg.form, nil)

	// Edit via editor.State so undo history is recorded, then save cleanly.
	stA.Select(len("one()"), len("one()"))
	stA.Insert(" + two()")
	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("expected undo history before save")
	}
	savedOK := false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("expected save to succeed")
	}

	// Position distinct cursors in both split views.
	stA.Select(3, 3)
	stB.Select(7, 7)

	// Reload library when another snippet changes (KeepUndo body unchanged).
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"KeepUndo": { "prefix": "ku", "body": ["one() + two()"], "description": "updated desc" },
		"Other": { "prefix": "oth", "body": ["other()"] }
	}`)
	w.reloadSnippets()

	// Refresh view editor states as a build pass would.
	stA = tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB = tabB.snippetsView.ensureBodyState(&pg.form, nil)

	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("reloading same snippet with unchanged body must preserve undo history")
	}
	if stA.Cursor() != 3 || stB.Cursor() != 7 {
		t.Fatalf("reloading same snippet with unchanged body must preserve split cursors: got (%d, %d), want (3, 7)", stA.Cursor(), stB.Cursor())
	}
	if pg.form.description != "updated desc" {
		t.Fatalf("expected metadata baseline updated on reload, got desc=%q", pg.form.description)
	}

	// Reload when KeepUndo body ACTUALLY changes externally: resets body and cursors.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"KeepUndo": { "prefix": "ku", "body": ["changedExternally()"] }
	}`)
	w.reloadSnippets()
	stA = tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB = tabB.snippetsView.ensureBodyState(&pg.form, nil)
	if pg.form.bodyText() != "changedExternally()" || stA.Cursor() != 0 || stB.Cursor() != 0 {
		t.Fatalf("body change on reload should load new text and reset cursors: body=%q cursors=(%d,%d)", pg.form.bodyText(), stA.Cursor(), stB.Cursor())
	}
}

func TestSnippetPageModSOnCleanFormIsNoOp(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"CleanItem": { "prefix": "cl", "body": ["orig()"] }
	}`)
	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	orig, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: filepath.Join(userDir, "default.code-snippets"), name: "CleanItem"})
	w.requestSelectSnippet(orig)

	// Modify disk file behind the scenes before any reload arrives.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"CleanItem": { "prefix": "cl", "body": ["external()"] }
	}`)

	// Clean form: neither saveActive() nor body editor Mod+S should initiate a save or trigger conflict.
	w.saveActive()
	if pg.conflict != nil || pg.saving {
		t.Fatalf("saveActive on clean form must be a no-op, conflict=%+v saving=%v", pg.conflict, pg.saving)
	}
	saveMod := ui.Ctrl
	if w.goos == "darwin" {
		saveMod = ui.Cmd
	}
	handled := w.snippetBodyOnInput(ui.InputEvent{Kind: ui.InputKeyDown, Mods: saveMod, Key: ui.KeyS})
	if !handled {
		t.Fatal("expected Mod+S in snippet body editor to be handled")
	}
	if pg.conflict != nil || pg.saving {
		t.Fatalf("Mod+S in clean body editor must not trigger save/conflict, conflict=%+v saving=%v", pg.conflict, pg.saving)
	}
}

func TestSnippetPageCloseLastTabClearsPreviewRefs(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()

	refTab := makeEditorTab(w.nextID, filepath.Join(t.TempDir(), "sample.go"), "hello world")
	w.nextID++
	w.tabs = append(w.tabs, refTab)
	w.active = refTab.id
	w.groupActive[0] = refTab.id

	w.openSnippetsPage()
	tabA := w.activeTab()
	pg := &w.snippets.page
	pg.form.startNew(snippets.LevelUser)
	pg.form.setBodyText("${TM_FILENAME}")
	_, _ = w.snippetPreviewResult()
	if pg.previewTab != refTab || pg.preview.refBuf != refTab.st.Buffer {
		t.Fatalf("expected previewTab and preview.refBuf populated, got tab=%v buf=%v", pg.previewTab, pg.preview.refBuf)
	}

	// Split and close only one snippets tab: preview refs stay until the last tab closes.
	w.splitTab(tabA.id)
	tabB := w.activeTabIn(1)
	pg.form.revert()
	w.closeTabs([]int{tabA.id})
	if pg.previewTab == nil {
		t.Fatal("closing one split copy while peer survives should not clear previewTab")
	}

	// Closing the last snippets tab clears previewTab and cached refBuf.
	w.closeTabs([]int{tabB.id})
	if pg.previewTab != nil || pg.preview.refBuf != nil || pg.preview.valid {
		t.Fatalf("closing last snippets tab must release preview refs: tab=%v refBuf=%v valid=%v", pg.previewTab, pg.preview.refBuf, pg.preview.valid)
	}
}

func TestSnippetPageInvalidPrefixRedrawDoesNotBumpDraftRev(t *testing.T) {
	t.Run("ConsumePrefixCommaIdempotentOnUnchangedInput", func(t *testing.T) {
		var f snippetFormState
		f.startNew(snippets.LevelUser)
		f.prefixInput = "bad token,tail"
		rev0 := f.draftRev
		f.consumePrefixComma()
		if f.prefixInput != "bad token,tail" || f.draftRev != rev0 {
			t.Fatalf("unchanged consumePrefixComma bumped draftRev: input=%q rev=%d want=%d", f.prefixInput, f.draftRev, rev0)
		}

		f.prefixInput = "good,bad token,tail"
		rev1 := f.draftRev
		f.consumePrefixComma()
		if !slices.Equal(f.prefixes, []string{"good"}) || f.prefixInput != "bad token,tail" || f.draftRev == rev1 {
			t.Fatalf("expected good added and rev bumped once: prefixes=%v input=%q rev=%d prev=%d", f.prefixes, f.prefixInput, f.draftRev, rev1)
		}
		rev2 := f.draftRev
		f.consumePrefixComma()
		if f.draftRev != rev2 {
			t.Fatalf("subsequent unchanged consumePrefixComma bumped draftRev: got=%d want=%d", f.draftRev, rev2)
		}
	})

	t.Run("DeleteCallbackWithIntermediateFrameNoFalseSourceMissing", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"Alpha": { "prefix": "aa", "body": ["alpha()"] },
			"Beta": { "prefix": "bb", "body": ["beta()"] }
		}`)
		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		w.reloadSnippets()
		drainUpdate(t, updates)
		w.openSnippetsPage()
		pg := &w.snippets.page
		pg.levelFilter = snippetFilterUser

		userFile := filepath.Join(userDir, "default.code-snippets")
		alpha, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Alpha"})
		if !ok {
			t.Fatal("expected Alpha")
		}
		w.requestSelectSnippet(alpha)
		pg.form.prefixInput = "bad token,tail"

		tt := ui.NewTester(w.View, 1200, 800)
		tt.Frame()
		revBefore := pg.form.draftRev

		w.deleteSnippet(alpha)
		delCB := takeUpdate(t, updates)

		// Redraw multiple frames while delete is in flight with "bad token,tail" in the prefix input.
		tt.Frame()
		tt.Frame()
		if pg.form.draftRev != revBefore {
			t.Fatalf("Frame() with bad token,tail bumped draftRev: got %d, want %d", pg.form.draftRev, revBefore)
		}

		delCB()
		drainUpdate(t, updates) // reload after delete
		if pg.form.sourceMissing {
			t.Fatal("deleting snippet with bad token,tail + intermediate Frame() must not falsely set sourceMissing")
		}
		if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
			t.Fatalf("expected clean selection of Beta after delete, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
		}
	})

	t.Run("QuitApprovalSurvivesIntermediateFrameWithInvalidPrefix", func(t *testing.T) {
		w := New(Options{UserData: t.TempDir(), SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		w.reloadSnippets()
		w.openSnippetsPage()
		pg := &w.snippets.page
		w.requestNewSnippet()
		pg.form.name = "QuitBadPrefix"
		pg.form.prefixInput = "bad token,tail"
		pg.form.setBodyText("body()")
		w.updateFn = func(fn func()) { fn() }

		tt := ui.NewTester(w.View, 1200, 800)
		tt.Frame()

		var approval quitApproval
		approved := false
		w.askQuitApproval(func(a quitApproval) {
			approved = true
			approval = a
		}, func() {})
		if w.confirm == nil {
			t.Fatal("expected close confirmation dialog")
		}
		w.discardClose(w.confirm)
		if !approved || !approval.valid() {
			t.Fatalf("expected valid quit approval, approved=%v valid=%v", approved, approval.valid())
		}

		// Redraw Window A while waiting on another window's quit confirmation.
		revApproved := pg.form.draftRev
		tt.Frame()
		tt.Frame()
		if pg.form.draftRev != revApproved {
			t.Fatalf("redraw mutated draftRev from %d to %d", revApproved, pg.form.draftRev)
		}
		if !approval.valid() {
			t.Fatal("redraw with bad token,tail must not invalidate quit approval or trigger repeat confirmation")
		}
	})
}

func TestSnippetPageCleanFormHeldOnSourceParseFailure(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "a.json", `{
		"Alpha": { "prefix": "aa", "body": ["alpha()"] }
	}`)
	writeSnippetTestFile(t, userDir, "b.json", `{
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	fileA := filepath.Join(userDir, "a.json")

	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page
	pg.levelFilter = snippetFilterUser

	alpha, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: fileA, name: "Alpha"})
	if !ok {
		t.Fatal("expected Alpha")
	}
	w.requestSelectSnippet(alpha)
	if pg.dirty() {
		t.Fatal("expected clean Alpha form")
	}

	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()

	// Temporarily corrupt a.json while b.json remains valid and visible.
	writeSnippetTestFile(t, userDir, "a.json", `{ invalid json`)
	w.reloadSnippets()
	if len(w.snippetProblems()) == 0 {
		t.Fatal("expected parse problem for a.json")
	}
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Alpha" {
		t.Fatalf("reload with parse failure cleared/reselected clean Alpha: mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// Intermediate UI frames must continue holding Alpha until deletion can be confirmed.
	tt.Frame()
	tt.Frame()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Alpha" {
		t.Fatalf("Frame() with parse failure cleared/reselected clean Alpha: mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}

	// Repair a.json with updated metadata: form stays on Alpha and refreshes cleanly.
	writeSnippetTestFile(t, userDir, "a.json", `{
		"Alpha": { "prefix": "aa", "body": ["alpha()"], "description": "repaired" }
	}`)
	w.reloadSnippets()
	tt.Frame()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Alpha" || pg.form.description != "repaired" {
		t.Fatalf("after repairing a.json expected Alpha with updated desc, got mode=%v orig=%+v desc=%q", pg.form.mode, pg.form.original, pg.form.description)
	}

	// Now actually remove Alpha from valid a.json: form cleanly reselects Beta.
	writeSnippetTestFile(t, userDir, "a.json", `{}`)
	w.reloadSnippets()
	tt.Frame()
	if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
		t.Fatalf("after confirming deletion of Alpha expected Beta selected, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
	}
}

func TestSnippetPageConflictReloadPreservesUndoAndCaretWhenBodyMatches(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"ConflictKeep": { "prefix": "ck", "body": ["one()"], "description": "orig desc" }
	}`)
	userFile := filepath.Join(userDir, "default.code-snippets")

	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	w.reloadSnippets()
	drainUpdate(t, updates)

	w.openSnippetsPage()
	tabA := w.activeTab()
	w.splitTab(tabA.id)
	tabB := w.activeTabIn(1)
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "ConflictKeep"})
	if !ok {
		t.Fatal("expected ConflictKeep")
	}
	w.requestSelectSnippet(orig)

	stA := tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB := tabB.snippetsView.ensureBodyState(&pg.form, nil)
	stA.Select(len("one()"), len("one()"))
	stA.Insert(" + two()")
	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("expected undo history after body insert")
	}

	// Save body edit so undo history exists on the saved baseline.
	savedOK := false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	drainUpdate(t, updates) // save result
	drainUpdate(t, updates) // reload after save
	if !savedOK {
		t.Fatal("expected initial save to succeed")
	}

	// Position distinct cursors in both split views.
	stA.Select(4, 4)
	stB.Select(8, 8)

	// Both local and external edit ONLY description (body remains "one() + two()").
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"ConflictKeep": { "prefix": "ck", "body": ["one() + two()"], "description": "external desc" }
	}`)
	pg.form.description = "local desc"
	pg.form.draftRev++

	w.saveSnippetsPage(nil)
	drainUpdate(t, updates) // ErrConflict
	if pg.conflict == nil || !pg.conflict.open {
		t.Fatalf("expected conflict dialog open, got %+v", pg.conflict)
	}

	tt := ui.NewTester(w.View, 1200, 800)
	tt.Frame()
	if err := tt.Click(locales.SnippetsConflictReload()); err != nil {
		t.Fatalf("Click(Reload): %v", err)
	}
	reloadCB := takeUpdate(t, updates)
	// Intermediate frame before reload callback must not reset buffer or lose state.
	tt.Frame()
	reloadCB()
	tt.Frame()

	stA = tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB = tabB.snippetsView.ensureBodyState(&pg.form, nil)
	if pg.dirty() {
		t.Fatal("form should be clean after conflict reload")
	}
	if pg.form.description != "external desc" {
		t.Fatalf("description = %q, want %q", pg.form.description, "external desc")
	}
	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("conflict reload with identical body must preserve undo history")
	}
	if stA.Cursor() != 4 || stB.Cursor() != 8 {
		t.Fatalf("conflict reload with identical body must preserve split cursors: got (%d, %d), want (4, 8)", stA.Cursor(), stB.Cursor())
	}

	// When external body ACTUALLY changed, conflict reload resets buffer to new body and cursors to 0.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"ConflictKeep": { "prefix": "ck", "body": ["externalBody()"], "description": "external desc 2" }
	}`)
	pg.form.description = "local desc 2"
	pg.form.draftRev++
	w.saveSnippetsPage(nil)
	drainUpdate(t, updates) // ErrConflict
	if pg.conflict == nil || !pg.conflict.open {
		t.Fatal("expected second conflict dialog")
	}
	w.reloadSnippetFromConflict()
	drainUpdate(t, updates) // reload
	stA = tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB = tabB.snippetsView.ensureBodyState(&pg.form, nil)
	if pg.form.bodyText() != "externalBody()" || stA.Cursor() != 0 || stB.Cursor() != 0 {
		t.Fatalf("conflict reload with changed body should reset text and cursors: body=%q cursors=(%d,%d)",
			pg.form.bodyText(), stA.Cursor(), stB.Cursor())
	}
}

func TestSnippetPageBackNavigationPreservesForwardHistory(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()

	fileA := makeEditorTab(w.nextID, filepath.Join(t.TempDir(), "a.go"), "package a\n")
	w.nextID++
	w.tabs = append(w.tabs, fileA)
	w.active = fileA.id
	w.groupActive[0] = fileA.id

	// File A -> Snippets page -> File A -> Back (lands on Snippets) -> Forward (must return to File A).
	w.openSnippetsPage()
	snipTab := w.activeTab()
	if snipTab == nil || snipTab.kind != kindSnippets {
		t.Fatalf("expected active snippets tab, got %+v", snipTab)
	}
	w.activate(fileA.id, true)
	if w.active != fileA.id {
		t.Fatalf("expected active fileA, got %d", w.active)
	}

	w.goBack()
	if cur := w.activeTab(); cur == nil || cur.kind != kindSnippets {
		t.Fatalf("goBack should activate snippets page, got %+v", cur)
	}
	if !w.nav.CanForward() {
		t.Fatal("going back to snippets page must preserve forward navigation history")
	}
	w.goForward()
	if w.active != fileA.id {
		t.Fatalf("goForward should return to fileA (%d), got %d", fileA.id, w.active)
	}

	// Closing the snippets tab before goBack re-opens it without clearing forward history either.
	w.closeTabs([]int{snipTab.id})
	if w.tabFor(snippetsPagePath) != nil {
		t.Fatal("expected snippets tab closed")
	}
	w.goBack()
	if cur := w.activeTab(); cur == nil || cur.kind != kindSnippets {
		t.Fatalf("goBack should re-open snippets page, got %+v", cur)
	}
	if !w.nav.CanForward() {
		t.Fatal("re-opening snippets page from history must preserve forward navigation history")
	}
	w.goForward()
	if w.active != fileA.id {
		t.Fatalf("goForward after re-opening snippets page should return to fileA (%d), got %d", fileA.id, w.active)
	}
}

func TestSnippetPageSwitchConfirmLoadsLatestTargetFromLibrary(t *testing.T) {
	t.Run("LoadsExternallyUpdatedTarget", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"Alpha": { "prefix": "aa", "body": ["alpha()"] },
			"Beta":  { "prefix": "bb", "body": ["oldBeta()"] }
		}`)
		userFile := filepath.Join(userDir, "default.code-snippets")

		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		w.reloadSnippets()
		w.openSnippetsPage()
		pg := &w.snippets.page
		pg.levelFilter = snippetFilterUser

		alpha, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Alpha"})
		beta, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Beta"})
		w.requestSelectSnippet(alpha)
		pg.form.bodyBuf.Set("alphaDirty()")

		// Click Beta while Alpha is dirty -> unsaved confirmation dialog opens.
		w.requestSelectSnippet(beta)
		if pg.unsaved == nil || !pg.unsaved.open {
			t.Fatal("expected unsaved confirmation dialog")
		}

		// Externally update Beta and reload library while dialog remains open.
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"Alpha": { "prefix": "aa", "body": ["alpha()"] },
			"Beta":  { "prefix": "bb", "body": ["freshBeta()"], "description": "updated" }
		}`)
		w.reloadSnippets()

		tt := ui.NewTester(w.View, 1200, 800)
		tt.Frame()
		if err := tt.Click(locales.ActionDontSave()); err != nil {
			t.Fatalf("Click(Don't Save): %v", err)
		}
		if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Name != "Beta" {
			t.Fatalf("expected Beta loaded, got mode=%v orig=%+v", pg.form.mode, pg.form.original)
		}
		if pg.form.bodyText() != "freshBeta()" || pg.form.description != "updated" {
			t.Fatalf("deferred switch loaded stale Beta: body=%q desc=%q; want freshBeta(), updated",
				pg.form.bodyText(), pg.form.description)
		}

		// Subsequent edit & save of Beta succeeds cleanly without spurious ErrConflict.
		pg.form.bodyBuf.Set("freshBetaEdited()")
		savedOK := false
		w.saveSnippetsPage(func(ok bool) { savedOK = ok })
		if !savedOK || pg.conflict != nil {
			t.Fatalf("saving after fresh Beta load failed: savedOK=%v conflict=%+v", savedOK, pg.conflict)
		}
	})

	t.Run("HandlesExternallyDeletedTarget", func(t *testing.T) {
		userData := t.TempDir()
		userDir := filepath.Join(userData, "snippets")
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"Alpha": { "prefix": "aa", "body": ["alpha()"] },
			"Beta":  { "prefix": "bb", "body": ["oldBeta()"] }
		}`)
		userFile := filepath.Join(userDir, "default.code-snippets")

		w := New(Options{UserData: userData, SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.leftOpen = false
		w.reloadSnippets()
		w.openSnippetsPage()
		pg := &w.snippets.page
		pg.levelFilter = snippetFilterUser

		alpha, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Alpha"})
		beta, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Beta"})
		w.requestSelectSnippet(alpha)
		pg.form.bodyBuf.Set("alphaDirty()")
		w.requestSelectSnippet(beta)

		// Delete Beta externally before confirming discard.
		writeSnippetTestFile(t, userDir, "default.code-snippets", `{
			"Alpha": { "prefix": "aa", "body": ["alpha()"] }
		}`)
		w.reloadSnippets()

		tt := ui.NewTester(w.View, 1200, 800)
		tt.Frame()
		if err := tt.Click(locales.ActionDontSave()); err != nil {
			t.Fatalf("Click(Don't Save): %v", err)
		}
		if pg.form.original == nil || pg.form.original.Name != "Alpha" {
			t.Fatalf("deleted target Beta should fall back to remaining Alpha, got orig=%+v", pg.form.original)
		}
	})
}

func TestSnippetPageNameExistsClearedOnTargetReload(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Taken": { "prefix": "tk", "body": ["taken()"] },
		"Other": { "prefix": "ot", "body": ["other()"] }
	}`)
	userFile := filepath.Join(userDir, "default.code-snippets")

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	// 1. New draft collides with existing "Taken".
	w.requestNewSnippet()
	pg.form.name = "Taken"
	pg.form.prefixes = []string{"tk2"}
	pg.form.setLevel(snippets.LevelUser)
	pg.form.setBodyText("myTaken()")

	savedOK := true
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if savedOK || pg.form.activeNameExistsErr() == "" || w.canSaveSnippetsPage() {
		t.Fatalf("expected ErrNameExists blocking save: savedOK=%v err=%q canSave=%v",
			savedOK, pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}

	// Reload while "Taken" still exists keeps the error active.
	w.reloadSnippets()
	if pg.form.activeNameExistsErr() == "" || w.canSaveSnippetsPage() {
		t.Fatal("ErrNameExists should stay active while Taken still exists in target file")
	}

	// Another window deletes "Taken" from default.code-snippets -> reload clears error & re-enables save.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Other": { "prefix": "ot", "body": ["other()"] }
	}`)
	w.reloadSnippets()
	if pg.form.activeNameExistsErr() != "" || !w.canSaveSnippetsPage() {
		t.Fatalf("reloading after removing Taken must clear ErrNameExists and enable Save: err=%q canSave=%v",
			pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}

	// Saving with the original name "Taken" now succeeds.
	savedOK = false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("saving Taken after conflict cleared must succeed")
	}
	if _, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Taken"}); !ok {
		t.Fatal("expected Taken persisted in default.code-snippets")
	}

	// 2. Rename collision on an existing dirty edit also clears on target reload.
	other, _ := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: userFile, name: "Other"})
	w.requestSelectSnippet(other)
	pg.form.name = "Taken"
	pg.form.draftRev++
	savedOK = true
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if savedOK || pg.form.activeNameExistsErr() == "" {
		t.Fatalf("expected rename collision ErrNameExists: savedOK=%v err=%q", savedOK, pg.form.activeNameExistsErr())
	}
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{
		"Other": { "prefix": "ot", "body": ["other()"] }
	}`)
	w.reloadSnippets()
	if pg.form.activeNameExistsErr() != "" || !w.canSaveSnippetsPage() {
		t.Fatalf("reload after deleting rename target must clear ErrNameExists: err=%q canSave=%v",
			pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}
}

func TestSnippetPageCaseVariantSourceNeverWritesOtherFile(t *testing.T) {
	// Exact-path identity checks: case-only path variants must never alias each other.
	lower := snippets.Snippet{Level: snippets.LevelUser, File: filepath.Join("/tmp", "helpers.code-snippets"), Name: "CaseKeep"}
	upper := snippets.Snippet{Level: snippets.LevelUser, File: filepath.Join("/tmp", "Helpers.code-snippets"), Name: "CaseKeep"}
	upperTarget := snippetTarget{level: snippets.LevelUser, file: upper.File, name: "CaseKeep"}
	if snippetMatchesTarget(lower, upperTarget) {
		t.Fatal("snippetMatchesTarget must not match a different-case path")
	}
	if sameSnippetIdentity(lower, upper) {
		t.Fatal("sameSnippetIdentity must not equate different-case paths")
	}
	if snippetLoadFailedInProblems(lower, []snippets.Problem{{File: upper.File, Err: os.ErrInvalid}}) {
		t.Fatal("snippetLoadFailedInProblems must not match a problem on a different-case path")
	}

	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	lowerFile := filepath.Join(userDir, "helpers.code-snippets")
	upperFile := filepath.Join(userDir, "Helpers.code-snippets")
	defaultFile := filepath.Join(userDir, "default.code-snippets")

	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"CaseKeep": { "prefix": "ck", "body": ["orig()"] }
	}`)

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: lowerFile, name: "CaseKeep"})
	if !ok {
		t.Fatal("expected CaseKeep from helpers.code-snippets")
	}
	w.requestSelectSnippet(orig)
	pg.form.bodyBuf.Set("localEdited()")

	// Replace helpers.code-snippets on disk with Helpers.code-snippets carrying the same original fields.
	if err := os.Rename(lowerFile, upperFile); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	w.reloadSnippets()

	if !pg.form.sourceMissing {
		t.Fatal("missing exact source path must mark sourceMissing even when another case-variant file exists")
	}
	if pg.form.original == nil || pg.form.original.File != lowerFile {
		t.Fatalf("original.File must not be rewritten to another file: got %+v, want %q", pg.form.original, lowerFile)
	}
	if pg.form.bodyText() != "localEdited()" {
		t.Fatalf("local draft must be preserved: body=%q", pg.form.bodyText())
	}

	// Saving recreates as a new snippet (prev=nil -> default.code-snippets) without modifying Helpers.code-snippets.
	savedOK := false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("expected save with sourceMissing to recreate snippet in default.code-snippets")
	}
	upperRaw, err := os.ReadFile(upperFile)
	if err != nil {
		t.Fatalf("ReadFile(Helpers.code-snippets): %v", err)
	}
	if !strings.Contains(string(upperRaw), "orig()") || strings.Contains(string(upperRaw), "localEdited()") {
		t.Fatalf("Helpers.code-snippets must never be overwritten by draft from helpers.code-snippets: %s", upperRaw)
	}
	defaultRaw, err := os.ReadFile(defaultFile)
	if err != nil {
		t.Fatalf("ReadFile(default.code-snippets): %v", err)
	}
	if !strings.Contains(string(defaultRaw), "localEdited()") {
		t.Fatalf("expected recreated draft written to default.code-snippets, got: %s", defaultRaw)
	}
}

func TestSnippetPageConflictReloadOnCorruptFileKeepsDraftAndShowsError(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"BadReload": { "prefix": "br", "body": ["orig()"] }
	}`)
	helpersFile := filepath.Join(userDir, "helpers.code-snippets")

	w := New(Options{UserData: userData, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.leftOpen = false
	w.reloadSnippets()
	w.openSnippetsPage()
	tabA := w.activeTab()
	w.splitTab(tabA.id)
	tabB := w.activeTabIn(1)
	pg := &w.snippets.page

	orig, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: helpersFile, name: "BadReload"})
	if !ok {
		t.Fatal("expected BadReload from helpers.code-snippets")
	}
	w.requestSelectSnippet(orig)

	stA := tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB := tabB.snippetsView.ensureBodyState(&pg.form, nil)
	stA.Select(len("orig()"), len("orig()"))
	stA.Insert(" + draft()")
	stA.Select(3, 3)
	stB.Select(7, 7)
	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("expected undo history after editing body")
	}

	// Corrupt source file on disk so Save produces ErrConflict and Reload only sees a parse Problem.
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{ broken json`)
	w.saveSnippetsPage(nil)
	if pg.conflict == nil || !pg.conflict.open {
		t.Fatalf("expected conflict dialog when saving against corrupt file, got %+v", pg.conflict)
	}

	w.toasts = nil
	resetGenBefore := pg.form.bodyResetGen
	w.reloadSnippetFromConflict()

	stA = tabA.snippetsView.ensureBodyState(&pg.form, nil)
	stB = tabB.snippetsView.ensureBodyState(&pg.form, nil)
	if !pg.dirty() {
		t.Fatal("conflict reload against corrupt file must keep form dirty (preserve draft)")
	}
	if pg.form.bodyText() != "orig() + draft()" {
		t.Fatalf("draft body lost on corrupt-file reload: got %q, want %q", pg.form.bodyText(), "orig() + draft()")
	}
	if pg.form.bodyResetGen != resetGenBefore {
		t.Fatalf("bodyResetGen changed (%d -> %d): must not call Buffer.Reset when source has only parse Problem",
			resetGenBefore, pg.form.bodyResetGen)
	}
	if !pg.form.bodyBuf.CanUndo() {
		t.Fatal("undo history must be preserved when conflict reload fails to parse source")
	}
	if stA.Cursor() != 3 || stB.Cursor() != 7 {
		t.Fatalf("split cursors must be preserved on failed conflict reload: got (%d, %d), want (3, 7)", stA.Cursor(), stB.Cursor())
	}
	if pg.form.sourceMissing {
		t.Fatal("parse problem on source file must not mark sourceMissing")
	}
	if len(w.toasts) == 0 || !strings.HasPrefix(w.toasts[len(w.toasts)-1].Title, locales.SnippetsReloadFailed("")) {
		t.Fatalf("expected reload failure toast, got toasts=%+v", w.toasts)
	}

	// Once disk file is repaired with valid JSON, conflict reload loads the valid disk entry cleanly.
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"BadReload": { "prefix": "br", "body": ["repaired()"] }
	}`)
	w.saveSnippetsPage(nil)
	if pg.conflict == nil || !pg.conflict.open {
		t.Fatal("expected conflict dialog before reloading repaired file")
	}
	w.reloadSnippetFromConflict()
	if pg.dirty() || pg.form.bodyText() != "repaired()" {
		t.Fatalf("expected repaired entry loaded cleanly: dirty=%v body=%q", pg.dirty(), pg.form.bodyText())
	}
}

func TestSnippetPageNameExistsRecomputedWhenSourceDeleted(t *testing.T) {
	userData := t.TempDir()
	userDir := filepath.Join(userData, "snippets")
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"Alpha": { "prefix": "aa", "body": ["alpha()"] },
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	helpersFile := filepath.Join(userDir, "helpers.code-snippets")
	defaultFile := filepath.Join(userDir, "default.code-snippets")

	w := New(Options{UserData: userData})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()
	w.openSnippetsPage()
	pg := &w.snippets.page

	// 1. Rename Alpha -> Beta in helpers.code-snippets -> ErrNameExists blocks save.
	alpha, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: helpersFile, name: "Alpha"})
	if !ok {
		t.Fatal("expected Alpha in helpers.code-snippets")
	}
	w.requestSelectSnippet(alpha)
	pg.form.name = "Beta"
	pg.form.draftRev++
	savedOK := true
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if savedOK || pg.form.activeNameExistsErr() == "" || w.canSaveSnippetsPage() {
		t.Fatalf("expected ErrNameExists on helpers.code-snippets: savedOK=%v err=%q canSave=%v",
			savedOK, pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}

	// Externally remove only Alpha from helpers.code-snippets (Beta stays in helpers.code-snippets).
	// Actual save target switches to default.code-snippets (which has no Beta), so ErrNameExists must clear.
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	w.reloadSnippets()
	if !pg.form.sourceMissing {
		t.Fatal("expected sourceMissing after Alpha was deleted")
	}
	if pg.form.activeNameExistsErr() != "" || !w.canSaveSnippetsPage() {
		t.Fatalf("ErrNameExists must clear once actual save target moves to default.code-snippets: err=%q canSave=%v",
			pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}

	// Saving now creates Beta in default.code-snippets without touching helpers.code-snippets's Beta.
	savedOK = false
	w.saveSnippetsPage(func(ok bool) { savedOK = ok })
	if !savedOK {
		t.Fatal("expected save to succeed into default.code-snippets")
	}
	if _, ok := findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: defaultFile, name: "Beta"}); !ok {
		t.Fatal("expected Beta persisted in default.code-snippets")
	}

	// 2. When default.code-snippets ALREADY has Beta, deleting Alpha keeps ErrNameExists
	//    against default.code-snippets until default.code-snippets's Beta is removed.
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"Alpha": { "prefix": "aa", "body": ["alpha2()"] },
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	w.reloadSnippets()
	alpha, ok = findSnippetByTarget(w.snippetLibrary(), snippetTarget{level: snippets.LevelUser, file: helpersFile, name: "Alpha"})
	if !ok {
		t.Fatal("expected recreated Alpha in helpers.code-snippets")
	}
	w.requestSelectSnippet(alpha)
	pg.form.name = "Beta"
	pg.form.draftRev++
	w.saveSnippetsPage(nil)
	if pg.form.activeNameExistsErr() == "" || w.canSaveSnippetsPage() {
		t.Fatal("expected ErrNameExists before deleting Alpha")
	}
	// Delete Alpha while Beta exists in BOTH helpers.code-snippets and default.code-snippets.
	writeSnippetTestFile(t, userDir, "helpers.code-snippets", `{
		"Beta": { "prefix": "bb", "body": ["beta()"] }
	}`)
	w.reloadSnippets()
	if !pg.form.sourceMissing || pg.form.activeNameExistsErr() == "" || w.canSaveSnippetsPage() {
		t.Fatalf("ErrNameExists must remain active when new target default.code-snippets also has Beta: missing=%v err=%q canSave=%v",
			pg.form.sourceMissing, pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}
	// Removing Beta from default.code-snippets (while helpers.code-snippets still has Beta) clears ErrNameExists.
	writeSnippetTestFile(t, userDir, "default.code-snippets", `{}`)
	w.reloadSnippets()
	if pg.form.activeNameExistsErr() != "" || !w.canSaveSnippetsPage() {
		t.Fatalf("removing Beta from actual target default.code-snippets must clear ErrNameExists: err=%q canSave=%v",
			pg.form.activeNameExistsErr(), w.canSaveSnippetsPage())
	}
}

func TestSnippetPagePreviewRefLanguageCommentsAndClipboardFocusRefresh(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.stopSnippets)
	w.reloadSnippets()

	pyBuf := editor.NewBuffer("print('hi')\n")
	pyBuf.SetLanguage(editor.LanguageFor("main.py"))
	refTab := &docTab{
		id:   w.nextID,
		path: filepath.Join(t.TempDir(), "main.py"),
		kind: kindText,
		st:   &editor.State{Buffer: pyBuf},
	}
	w.nextID++
	w.tabs = append(w.tabs, refTab)
	w.active = refTab.id
	w.groupActive[0] = refTab.id

	w.openSnippetsPage()
	pg := &w.snippets.page
	pg.form.startNew(snippets.LevelUser)
	pg.form.languages = nil // all languages

	// 1. Comment variables prioritize the reference file's editor language (Python -> '#').
	pg.form.setBodyText("${LINE_COMMENT} note")
	got, err := w.snippetPreviewResult()
	if err != nil || got != "# note" {
		t.Fatalf("all-language preview with Python ref = (%q, %v), want (# note, nil)", got, err)
	}
	// Switching reference tab editor language invalidates cache and updates comment syntax.
	pyBuf.SetLanguage(editor.LanguageFor("main.go"))
	got, err = w.snippetPreviewResult()
	if err != nil || got != "// note" {
		t.Fatalf("preview after ref language changed to Go = (%q, %v), want (// note, nil)", got, err)
	}
	// Non-clipboard preview stays cached across window focus.
	if !pg.preview.valid || pg.preview.usesClipboard {
		t.Fatalf("expected valid non-clipboard cache, valid=%v usesClipboard=%v", pg.preview.valid, pg.preview.usesClipboard)
	}
	w.snippetsPageFocused()
	if !pg.preview.valid {
		t.Fatal("non-clipboard preview cache should stay valid on window focus")
	}

	// 2. Clipboard preview refreshes when window regains focus.
	clip := "clip-v1"
	w.readClipboardFn = func() string { return clip }
	pg.form.setBodyText("paste: ${CLIPBOARD}")
	got, err = w.snippetPreviewResult()
	if err != nil || got != "paste: clip-v1" {
		t.Fatalf("initial clipboard preview = (%q, %v), want (paste: clip-v1, nil)", got, err)
	}
	clip = "clip-v2"
	// Cached until focus returns.
	if cached, _ := w.snippetPreviewResult(); cached != "paste: clip-v1" {
		t.Fatalf("expected cached preview before refocus, got %q", cached)
	}
	// Window focus invalidates clipboard-using preview cache so next read sees new clipboard text.
	w.snippetsPageFocused()
	got, err = w.snippetPreviewResult()
	if err != nil || got != "paste: clip-v2" {
		t.Fatalf("clipboard preview after focus refresh = (%q, %v), want (paste: clip-v2, nil)", got, err)
	}
}
