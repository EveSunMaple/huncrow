package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/settings"
)

const (
	formatSaveOriginal  = "original\n"
	formatSaveDraft     = "draft café\n"
	formatSaveFormatted = "formatted café\n"
)

func formatSaveWorkbench(t *testing.T, dir string) (*Workbench, *docTab, <-chan func()) {
	t.Helper()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte(formatSaveOriginal), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := document.Load(path, document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tab := makeEditorTab(1, path, doc.Text)
	tab.stamp = doc.Stamp
	tab.st.Buffer.Set(formatSaveDraft)
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.stop)
	w.set.EditorFormatOnSave = true
	w.set.FormatFormatters["test"] = settings.Formatter{Command: []string{"test-formatter"}, FileTypes: []string{".txt"}}
	w.gitEnv.env = []string{"PATH="}
	updates := make(chan func(), 8)
	w.updateFn = func(update func()) { updates <- update }
	return w, tab, updates
}

func checkFormatSavedFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("saved file = %q, %v; want %q", got, err, want)
	}
}

func pendingSaveFormatter(tab *docTab) (started <-chan struct{}, release chan<- struct{}) {
	entered, unblock := make(chan struct{}), make(chan struct{})
	tab.formatting.runExternal = func(ctx context.Context, _ format.Job) (string, error) {
		close(entered)
		select {
		case <-unblock:
			return formatSaveFormatted, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return entered, unblock
}

func TestFormatOnSaveSources(t *testing.T) {
	for _, tc := range []struct {
		name     string
		want     string
		formats  bool
		callSave func(*Workbench, *docTab)
	}{
		{"manual", formatSaveFormatted, true, func(w *Workbench, _ *docTab) { w.saveActive() }},
		{"onFocusChange", formatSaveFormatted, true, func(w *Workbench, tab *docTab) {
			w.set.FilesAutoSave = autoSaveOnFocus
			w.autoSaveFocusChanged(tab.st.Buffer)
			w.autoSaveFocusChanged(nil)
		}},
		{"afterDelay", formatSaveDraft, false, func(w *Workbench, tab *docTab) {
			w.set.FilesAutoSave, w.set.FilesAutoSaveDelay = autoSaveAfterDelay, 60_000
			w.scheduleAutoSaves()
			job := w.autoSaveJobs[tab.st.Buffer]
			job.timer.Stop()
			w.runAutoSave(tab.st.Buffer, job)
		}},
		{"encoding", "draft caf\xe9\n", false, func(w *Workbench, tab *docTab) {
			w.saveTabWithEncoding(tab, document.Latin1)
		}},
		{"off", formatSaveDraft, false, func(w *Workbench, tab *docTab) {
			w.set.FormatDefault[".txt"] = "off"
			w.save(tab)
		}},
		{"no candidate", formatSaveDraft, false, func(w *Workbench, tab *docTab) {
			clear(w.set.FormatFormatters)
			w.save(tab)
		}},
		{"preview tab", formatSaveFormatted, true, func(w *Workbench, tab *docTab) {
			tab.preview = true
			w.save(tab)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, tab, updates := formatSaveWorkbench(t, t.TempDir())
			var calls atomic.Int32
			tab.formatting.runExternal = func(_ context.Context, job format.Job) (string, error) {
				calls.Add(1)
				if job.Text != formatSaveDraft {
					t.Errorf("formatter text = %q; want %q", job.Text, formatSaveDraft)
				}
				return formatSaveFormatted, nil
			}
			tc.callSave(w, tab)
			if tc.formats {
				runNextUpdate(t, updates, "formatter completion")
			}
			runNextUpdate(t, updates, "write completion")
			checkFormatSavedFile(t, tab.path, tc.want)
			if got := calls.Load(); (got == 1) != tc.formats || got > 1 || tab.saving || tab.dirty() {
				t.Fatalf("formatter calls = %d, dirty = %t, saving = %t", got, tab.dirty(), tab.saving)
			}
		})
	}
}

func TestFormatOnSaveSkipsCleanAndReadOnly(t *testing.T) {
	w, tab, _ := formatSaveWorkbench(t, t.TempDir())
	tab.st.ReadOnly = true
	w.save(tab)
	if tab.saving {
		t.Fatal("read-only file entered the save pipeline")
	}
	tab.st.ReadOnly = false
	tab.st.Buffer.Undo()
	w.save(tab)
	if tab.saving {
		t.Fatal("clean file entered the save pipeline")
	}
	checkFormatSavedFile(t, tab.path, formatSaveOriginal)
}

func TestFormatOnSaveFailureAndTimeoutStillWrite(t *testing.T) {
	for _, name := range []string{"failure", "timeout"} {
		t.Run(name, func(t *testing.T) {
			w, tab, updates := formatSaveWorkbench(t, t.TempDir())
			tab.formatting.runExternal = func(ctx context.Context, _ format.Job) (string, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 3*time.Second {
					t.Errorf("save format deadline = %v, %t; want at most 3 seconds", deadline, ok)
				}
				if name == "timeout" {
					<-ctx.Done()
					return "", ctx.Err()
				}
				return "", errors.New("formatter failed")
			}
			var calls []bool
			for _, text := range []string{formatSaveDraft, "second draft\n"} {
				tab.st.Buffer.Set(text)
				w.saveTabAfter(tab, false, func(ok bool) { calls = append(calls, ok) })
				runNextUpdate(t, updates, "formatter failure")
				runNextUpdate(t, updates, "write after formatter failure")
				checkFormatSavedFile(t, tab.path, text)
			}
			if !slices.Equal(calls, []bool{true, true}) || len(w.toasts) != 1 {
				t.Fatalf("save callbacks = %v, toasts = %v; want two successful writes and one toast", calls, w.toasts)
			}
		})
	}
}

func TestFormatOnSaveWritesCurrentEdit(t *testing.T) {
	w, tab, updates := formatSaveWorkbench(t, t.TempDir())
	started, release := pendingSaveFormatter(tab)
	w.save(tab)
	waitSignal(t, started, "formatter start")
	checkFormatSavedFile(t, tab.path, formatSaveOriginal)
	tab.st.Buffer.Set("newer edit\n")
	close(release)
	runNextUpdate(t, updates, "discard stale formatter output")
	runNextUpdate(t, updates, "save newer edit")
	checkFormatSavedFile(t, tab.path, "newer edit\n")
	if tab.dirty() || tab.st.Buffer.String() != "newer edit\n" {
		t.Fatal("format result replaced an edit made during the save")
	}
}

func TestFormatOnSaveSplitCoalescesSaveAllCloseAndGit(t *testing.T) {
	repo, dir := openTempGitRepo(t, map[string]string{"note.txt": formatSaveOriginal})
	w, tab, updates := formatSaveWorkbench(t, dir)
	w.splitTab(tab.id)
	peer := w.groupTabs(1)[0]
	started, release := pendingSaveFormatter(tab)
	peer.formatting.runExternal = tab.formatting.runExternal
	closed := 0
	w.askClose(w.tabIDs(), func() { closed++ })
	if w.confirm == nil {
		t.Fatal("closing dirty split views did not ask to save")
	}
	w.saveAndClose(w.confirm)
	waitSignal(t, started, "one formatter for close in both views")
	w.saveAll()
	var saves []bool
	w.saveTabAfter(tab, false, func(ok bool) { saves = append(saves, ok) })
	w.saveTabAfter(peer, false, func(ok bool) { saves = append(saves, ok) })
	rs := &repoState{repo: repo, wsRoot: dir}
	gitChecks := 0
	w.applyGitLinesFor(rs, gitLineRequest{file: tab.path}, func() bool {
		gitChecks++
		return false
	}, nil)
	if !rs.busy || !tab.saving || peer.saving || closed != 0 || len(saves) != 0 || gitChecks != 0 {
		t.Fatal("a second save or a waiting callback ran before formatting finished")
	}
	close(release)
	runNextUpdate(t, updates, "finish shared formatting")
	runNextUpdate(t, updates, "finish shared write")
	checkFormatSavedFile(t, tab.path, formatSaveFormatted)
	if !slices.Equal(saves, []bool{true, true}) || gitChecks != 1 || rs.busy || closed != 1 || len(w.tabs) != 0 {
		t.Fatalf("save callbacks=%v, Git check=%d busy=%t, close=%d, tabs=%d", saves, gitChecks, rs.busy, closed, len(w.tabs))
	}
}

func TestFormatOnSavePreservesExternalChange(t *testing.T) {
	w, tab, updates := formatSaveWorkbench(t, t.TempDir())
	started, release := pendingSaveFormatter(tab)
	var saves []bool
	w.saveTabAfter(tab, false, func(ok bool) { saves = append(saves, ok) })
	waitSignal(t, started, "formatter start")
	if err := os.WriteFile(tab.path, []byte("outside edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.check(tab)
	close(release)
	runNextUpdate(t, updates, "finish formatting")
	runNextUpdate(t, updates, "reject changed destination")
	runNextUpdate(t, updates, "recheck changed destination")
	checkFormatSavedFile(t, tab.path, "outside edit\n")
	if !slices.Equal(saves, []bool{false}) || !tab.conflict || !tab.dirty() || tab.saving {
		t.Fatalf("save callbacks=%v, conflict=%t dirty=%t saving=%t", saves, tab.conflict, tab.dirty(), tab.saving)
	}
}

func TestFormatOnSaveSaveAsWritesWithoutFormatting(t *testing.T) {
	w, tab, updates := formatSaveWorkbench(t, t.TempDir())
	tab.formatting.runExternal = func(context.Context, format.Job) (string, error) {
		return formatSaveFormatted, nil
	}
	before := snapshotReload(tab)
	tab.saving = true // The native Save As dialog is open.
	var saves []bool
	w.saveTabAfter(tab, false, func(ok bool) { saves = append(saves, ok) })
	destination := filepath.Join(filepath.Dir(tab.path), "copy.txt")
	w.saveAsPicked(tab, before, destination, nil)
	runNextUpdate(t, updates, "finish Save As")
	checkFormatSavedFile(t, before.path, formatSaveOriginal)
	checkFormatSavedFile(t, destination, formatSaveDraft)
	if !slices.Equal(saves, []bool{false}) || tab.path != destination || tab.saving {
		t.Fatalf("original save callbacks=%v, tab path=%q saving=%t", saves, tab.path, tab.saving)
	}
}

func TestFormatOnSaveTakesQueuedEncoding(t *testing.T) {
	for _, duringWrite := range []bool{false, true} {
		name := "formatting"
		if duringWrite {
			name = "writing"
		}
		t.Run(name, func(t *testing.T) {
			w, tab, updates := formatSaveWorkbench(t, t.TempDir())
			started, release := pendingSaveFormatter(tab)
			var saves []bool
			done := func(ok bool) { saves = append(saves, ok) }
			w.saveTabAfter(tab, false, done)
			waitSignal(t, started, "formatter start")
			if duringWrite {
				close(release)
				runNextUpdate(t, updates, "start initial write")
			}
			w.saveTabWithEncoding(tab, document.Latin1)
			w.saveTabAfter(tab, true, done)
			if !duringWrite {
				close(release)
				runNextUpdate(t, updates, "start write with current encoding")
			}
			runNextUpdate(t, updates, "initial write completion")
			if duringWrite {
				if len(saves) != 0 {
					t.Fatalf("callbacks ran before the queued encoding was written: %v", saves)
				}
				runNextUpdate(t, updates, "queued encoding write completion")
			}
			checkFormatSavedFile(t, tab.path, "formatted caf\xe9\n")
			if !slices.Equal(saves, []bool{true, true}) || tab.dirty() || tab.saving {
				t.Fatalf("callbacks=%v, dirty=%t saving=%t", saves, tab.dirty(), tab.saving)
			}
		})
	}
}
