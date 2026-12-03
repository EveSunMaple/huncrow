package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestFormatPickerMarksDefaultAndRejectsChangedTarget(t *testing.T) {
	w := newTestWorkbench(t, "")
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "sample.go"), "package sample\n")
	w.tabs, w.active = []*docTab{tab}, tab.id
	for _, name := range []string{"alpha", "beta"} {
		w.set.FormatFormatters[name] = settings.Formatter{Command: []string{name}, FileTypes: []string{".go"}}
	}
	w.set.FormatDefault[".go"] = "beta"
	w.gitEnv.env = []string{"PATH="}
	tab.formatting.runExternal = func(_ context.Context, job format.Job) (string, error) {
		return job.Text, nil
	}

	w.run(actionFormatWith)
	w.refreshOmni()
	items := w.omni.items
	if !w.omni.open || w.omni.picker != pickFormatter || len(items) != 2 {
		t.Fatalf("expected an open formatter picker with two entries, got %d entries", len(items))
	}
	if items[0].on || items[1].title != "beta" || !items[1].on || w.omni.sel != 1 {
		t.Fatal("the picker should mark and focus the configured default")
	}

	// A rename away and back can leave the same path with a new generation.
	tab.pathGen++
	w.chooseOmni(0, false)
	if w.omni.open || len(w.toasts) != 1 || w.toasts[0].Title != locales.FormatErrorTargetChanged() {
		t.Fatalf("choosing a formatter for a changed tab did not report the stale target: %v", w.toasts)
	}
	if got := w.set.FormatDefault[".go"]; got != "beta" {
		t.Fatalf("format.default[.go] = %q, want beta", got)
	}
}
