package session

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/document"
)

func TestDraftsRoundTripUntitled(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	snapshot := DraftSnapshot{Sequence: 1, Drafts: []Draft{
		{Untitled: 2, Text: "未命名\n", Encoding: document.UTF8, EOL: document.LF},
		{Path: filepath.Join(root, "Untitled-1"), Text: "named file"},
		{Untitled: 1, Text: "another untitled buffer"},
	}}
	if err := SaveDrafts(dir, root, snapshot); err != nil {
		t.Fatal(err)
	}
	wantDrafts(t, dir, root, snapshot)
}

func TestStandaloneDraftsRoundTripUntitled(t *testing.T) {
	dir := t.TempDir()
	open := func(recoverOnly bool) *DraftOwner {
		t.Helper()
		owner, err := ClaimStandaloneDrafts(dir, recoverOnly)
		if err != nil || owner == nil {
			t.Fatalf("claim standalone drafts (recoverOnly=%t): %v, %v", recoverOnly, owner, err)
		}
		t.Cleanup(func() {
			if err := owner.Close(); err != nil {
				t.Error(err)
			}
		})
		return owner
	}
	snapshot := DraftSnapshot{Sequence: 1, Drafts: []Draft{
		{Untitled: 1, Text: "standalone untitled buffer"},
		{Path: filepath.Join(t.TempDir(), "named.txt"), External: true, Text: "standalone file"},
	}}
	owner := open(false)
	if err := owner.Save(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := open(true).Load()
	if err != nil || !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("standalone drafts = %+v, %v, want %+v", got, err, snapshot)
	}
}

func TestDraftsRejectInvalidUntitled(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file.txt")
	for _, tt := range []struct {
		name   string
		drafts []Draft
	}{
		{name: "negative number", drafts: []Draft{{Untitled: -1, Path: path}}},
		{name: "with path", drafts: []Draft{{Untitled: 1, Path: path}}},
		{name: "with stamp", drafts: []Draft{{Untitled: 1, Stamp: document.Stamp{Size: 1}}}},
		{name: "external", drafts: []Draft{{Untitled: 1, External: true}}},
		{name: "invalid UTF-8", drafts: []Draft{{Untitled: 1, Text: "\xff"}}},
		{name: "duplicate number", drafts: []Draft{{Untitled: 1, Text: "first"}, {Untitled: 1, Text: "second"}}},
		{name: "zero number without path", drafts: []Draft{{Text: "missing path"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := SaveDrafts(t.TempDir(), root, DraftSnapshot{Sequence: 1, Drafts: tt.drafts}); err == nil {
				t.Fatalf("invalid drafts were accepted: %+v", tt.drafts)
			}
		})
	}
}

func TestDraftsLoadLegacySnapshot(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "legacy.txt")
	snapshotPath, err := draftFilePath(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{
		"version":  1,
		"root":     root,
		"sequence": 7,
		"drafts": []map[string]any{{
			"path": path, "text": "older draft", "encoding": document.UTF8, "eol": document.LF,
			"stamp": document.Stamp{},
		}},
	}
	if err := writeJSON(snapshotPath, legacy); err != nil {
		t.Fatal(err)
	}
	wantDrafts(t, dir, root, DraftSnapshot{Sequence: 7, Drafts: []Draft{
		{Path: path, Text: "older draft", Encoding: document.UTF8, EOL: document.LF},
	}})
}

func TestDraftsPersistDeletedOriginalIndependentlyOfLayout(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "lost.txt")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp, err := document.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := DraftSnapshot{Sequence: 1, Drafts: []Draft{{
		Path: path, Text: "未保存\n", Encoding: document.UTF16LE, EOL: document.CRLF,
		Stamp: stamp, SavedEncoding: document.UTF8, SavedEOL: document.LF,
	}}}
	if err := SaveDrafts(dir, root, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, State{Root: root, Tabs: []Tab{{Path: path}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if state, err := Load(dir, root); err != nil || len(state.Tabs) != 0 {
		t.Fatalf("layout tabs = %v, %v", state.Tabs, err)
	}
	if err := Delete(dir, root); err != nil {
		t.Fatal(err)
	}
	wantDrafts(t, dir, root, snapshot)
	wantDrafts(t, dir, t.TempDir(), DraftSnapshot{})
	if runtime.GOOS != "windows" {
		file, err := draftFilePath(dir, root)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{file, filepath.Dir(file)} {
			info, err := os.Stat(name)
			if err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Fatalf("%s is not private: %v, %v", name, info, err)
			}
		}
	}
}

func TestDraftsRenameFailedSaveAndExplicitDiscard(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	old := DraftSnapshot{Sequence: 1, Drafts: []Draft{{Path: filepath.Join(root, "old"), Text: "dirty"}}}
	if err := SaveDrafts(dir, root, old); err != nil {
		t.Fatal(err)
	}
	renamed := DraftSnapshot{Sequence: 2, Drafts: []Draft{{Path: filepath.Join(root, "new"), Text: "dirty"}}}
	invalid := renamed.Drafts[0]
	invalid.Stamp.ModTime = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := SaveDrafts(dir, root, DraftSnapshot{Sequence: 2, Drafts: []Draft{invalid}}); err == nil {
		t.Fatal("invalid snapshot was written")
	}
	wantDrafts(t, dir, root, old)
	if err := SaveDrafts(dir, root, renamed); err != nil {
		t.Fatal(err)
	}
	wantDrafts(t, dir, root, renamed)
	cleared := DraftSnapshot{Sequence: 3}
	if err := SaveDrafts(dir, root, cleared); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []DraftSnapshot{old, renamed, {Sequence: 3, Drafts: old.Drafts}} {
		if err := SaveDrafts(dir, root, stale); !errors.Is(err, ErrStaleDrafts) {
			t.Fatalf("stale snapshot %d: %v", stale.Sequence, err)
		}
	}
	wantDrafts(t, dir, root, cleared)
}

func TestDraftsRejectCorruptSnapshotWithoutReplacingIt(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path, err := draftFilePath(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const corrupt = `{"version":1}`
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDrafts(dir, root); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("load corrupt: %v", err)
	}
	if err := SaveDrafts(dir, root, DraftSnapshot{Sequence: 1}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("save corrupt: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != corrupt {
		t.Fatalf("corrupt snapshot changed: %s, %v", data, err)
	}
}

func wantDrafts(t *testing.T, dir, root string, want DraftSnapshot) {
	t.Helper()
	got, err := LoadDrafts(dir, root)
	if err != nil || got.Sequence != want.Sequence || len(got.Drafts) != len(want.Drafts) {
		t.Fatalf("loaded drafts = %+v, %v, want %+v", got, err, want)
	}
	for i, draft := range got.Drafts {
		draft.Stamp.ModTime = draft.Stamp.ModTime.UTC()
		expected := want.Drafts[i]
		expected.Stamp.ModTime = expected.Stamp.ModTime.UTC()
		if !reflect.DeepEqual(draft, expected) {
			t.Fatalf("loaded draft = %+v, want %+v", draft, expected)
		}
	}
}
