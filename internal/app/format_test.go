package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestFormatProxyOnManualAndSave(t *testing.T) {
	const helperArg = "format-proxy-test-helper"
	if os.Args[len(os.Args)-1] == helperArg {
		if len(os.Args) != 4 {
			t.Fatal("formatter proxy data reached argv")
		}
		os.Stdout.WriteString(os.Getenv("http_proxy") + "\nformatted\n")
		os.Exit(0)
	}
	w, tab, updates := formatSaveWorkbench(t, t.TempDir())
	service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	w.opts.Proxy = service
	const endpoint = "http://format.invalid"
	w.gitEnv.env = append(w.gitEnv.env, "http_proxy="+endpoint, "GORACE=atexit_sleep_ms=0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w.set.FormatFormatters["test"] = settings.Formatter{
		Command:   []string{exe, "-test.run=^TestFormatProxyOnManualAndSave$", "--", helperArg},
		FileTypes: []string{".txt"},
	}

	w.runFormatAction(tab, actionFormatDocument)
	runNextUpdate(t, updates, "manual format completion")
	if got := tab.st.Buffer.String(); got != endpoint+"\nformatted\n" {
		t.Fatalf("manual formatter did not use system proxy: %q", got)
	}

	current := service.Current()
	current.Config.Mode = settings.ProxyModeDirect
	if _, err := service.Save(t.Context(), netproxy.Draft{
		Config: current.Config, BaseRevision: current.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	w.saveActive()
	runNextUpdate(t, updates, "save formatter completion")
	runNextUpdate(t, updates, "write completion")
	checkFormatSavedFile(t, tab.path, "\nformatted\n")
}

func TestFormatNewestSplitRequestWinsAndUndoesTogether(t *testing.T) {
	const original = "first\nkeep\nlast\n"
	const formatted = "FIRST\nkeep\nLAST\n"
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "nginx.conf"), original)
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.lsp.wordIdx.stop)
	w.splitTab(tab.id)
	peer := w.groupTabs(1)[0]
	w.gitEnv.env = []string{"PATH=format-test"}
	updates := make(chan func(), 2)
	w.updateFn = func(fn func()) { updates <- fn }

	firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
	secondStarted, releaseSecond := make(chan struct{}), make(chan struct{})
	tab.formatting.runExternal = func(ctx context.Context, _ format.Job) (string, error) {
		close(firstStarted)
		select {
		case <-releaseFirst:
			return "older result\n", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	peer.formatting.runExternal = func(ctx context.Context, job format.Job) (string, error) {
		close(secondStarted)
		if job.Text != original || len(job.Env) != 1 || job.Env[0] != "PATH=format-test" {
			t.Errorf("formatter received text %q and environment %q", job.Text, job.Env)
		}
		select {
		case <-releaseSecond:
			return formatted, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	candidate := format.Candidate{Kind: format.KindExternal, Name: "test"}
	completed := 0
	w.startFormat(tab, candidate, nil, func() { completed++ })
	waitSignal(t, firstStarted, "first formatter")
	w.startFormat(peer, candidate, nil, nil)
	waitSignal(t, secondStarted, "second formatter")
	close(releaseFirst)
	runNextUpdate(t, updates, "older format result")
	if got := tab.st.Buffer.String(); got != original || completed != 1 || len(w.toasts) != 0 {
		t.Fatalf("obsolete format result: text=%q, completions=%d, toasts=%v", got, completed, w.toasts)
	}
	close(releaseSecond)
	runNextUpdate(t, updates, "newer format result")
	if got := tab.st.Buffer.String(); got != formatted || completed != 1 || len(w.toasts) != 0 {
		t.Fatalf("new format result: text=%q, completions=%d, toasts=%v", got, completed, w.toasts)
	}
	if !peer.st.Buffer.Undo() || tab.st.Buffer.String() != original || peer.st.Buffer.CanUndo() {
		t.Fatal("one undo should restore the shared buffer before all formatting edits")
	}
}

func TestFormatRestrictedWorkspaceAllowsStandaloneFormatter(t *testing.T) {
	root := t.TempDir()
	work, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = work.Close() })
	tab := makeEditorTab(1, filepath.Join(root, "nginx.conf"), "input\n")
	tab.scope = work
	standalone := makeEditorTab(2, filepath.Join(t.TempDir(), "nginx.conf"), "input\n")
	standalone.access = standaloneDocument
	w := setupSplitWorkbench(tab, standalone)
	t.Cleanup(w.lsp.wordIdx.stop)
	w.ws = work
	w.gitEnv.env = []string{"PATH=format-test"}
	w.set.FormatFormatters = map[string]settings.Formatter{
		"test": {Command: []string{"test"}, FileTypes: []string{"nginx.conf"}},
	}
	res, _ := w.formatResolution(tab)
	if res.Chosen != nil || len(res.Candidates) != 0 || !errors.Is(res.Err, errFormatRestricted) {
		t.Fatalf("restricted workspace resolution = %+v", res)
	}
	res, _ = w.formatResolution(standalone)
	if res.Chosen == nil || res.Err != nil {
		t.Fatalf("standalone resolution = %+v", res)
	}
	updates := make(chan func(), 1)
	w.updateFn = func(fn func()) { updates <- fn }
	tab.formatting.runExternal = func(context.Context, format.Job) (string, error) {
		t.Error("restricted workspace invoked the formatter")
		return "restricted result\n", nil
	}
	w.startFormat(tab, *res.Chosen, nil, nil)
	if len(w.toasts) != 1 || tab.st.Buffer.String() != "input\n" {
		t.Fatal("a stale external candidate must be rejected before invoking it")
	}
	standalone.formatting.runExternal = func(_ context.Context, job format.Job) (string, error) {
		if job.Workspace != "" || job.Path != standalone.path {
			t.Errorf("standalone formatter received workspace %q and path %q", job.Workspace, job.Path)
		}
		return "formatted\n", nil
	}
	w.startFormat(standalone, *res.Chosen, nil, nil)
	runNextUpdate(t, updates, "standalone format result")
	if got := standalone.st.Buffer.String(); got != "formatted\n" {
		t.Fatalf("standalone format result = %q", got)
	}
}

func TestFormatLSPAppliesOrderedInsertsOnlyToMatchingSnapshot(t *testing.T) {
	tab := makeEditorTab(1, "doc.go", "abc\n")
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.lsp.wordIdx.stop)
	req := w.captureFormatRequest(tab, format.Candidate{Kind: format.KindLSP}, false)
	result := formatResult{text: "abc\n", edits: []editor.Edit{
		{Start: 1, End: 1, Text: "x"},
		{Start: 1, End: 1, Text: "y"},
		{Start: 1, End: 2, Text: "z"},
	}}
	buf := tab.st.Buffer
	tab.pathGen++
	done := false
	w.finishFormat(tab, req, result, nil, func() { done = true })
	if !done || buf.String() != "abc\n" {
		t.Fatal("changing the path generation must discard edits and run the save continuation")
	}
	req = w.captureFormatRequest(tab, format.Candidate{Kind: format.KindLSP}, false)
	buf.Edit(editor.Edit{Start: 0, End: 1, Text: "A"})
	w.finishFormat(tab, req, result, nil, nil)
	if buf.String() != "Abc\n" || len(w.toasts) != 0 || len(w.output.lines(outputLSP)) != 1 {
		t.Fatal("a stale manual LSP result must be logged and leave the buffer unchanged")
	}
	buf.Undo()
	req = w.captureFormatRequest(tab, format.Candidate{Kind: format.KindLSP}, false)
	w.finishFormat(tab, req, result, nil, nil)
	if got := buf.String(); got != "axyzc\n" {
		t.Fatalf("same-offset LSP edits lost ordering: %q", got)
	}
	if !buf.Undo() || buf.String() != "abc\n" || buf.CanUndo() {
		t.Fatal("one undo should restore the unformatted LSP snapshot")
	}
}

func TestFormatLogsAllStderrAndDeduplicatesSaveFailures(t *testing.T) {
	tab := makeEditorTab(1, "doc.go", "input\n")
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.lsp.wordIdx.stop)
	const stderr = "first diagnostic\nsecond diagnostic"
	err := &format.RunError{Name: "test", ExitCode: 1, Stderr: stderr, Err: errors.New("exit status 1")}
	candidate := format.Candidate{Kind: format.KindExternal, Name: "test"}
	for range 2 {
		req := w.captureFormatRequest(tab, candidate, false)
		w.finishFormat(tab, req, formatResult{}, err, func() {})
	}
	lines := w.output.lines(outputApp)
	if len(w.toasts) != 1 || strings.Contains(w.toasts[0].Title, "diagnostic") || len(lines) != 4 ||
		!strings.Contains(lines[0].text, "first diagnostic") || lines[1].text != "second diagnostic" {
		t.Fatalf("failure did not preserve stderr and deduplicate toasts: toasts=%v, output=%+v", w.toasts, lines)
	}
	req := w.captureFormatRequest(tab, candidate, false)
	w.finishFormat(tab, req, formatResult{}, nil, func() {})
	req = w.captureFormatRequest(tab, candidate, false)
	w.finishFormat(tab, req, formatResult{}, err, func() {})
	if len(w.toasts) != 2 {
		t.Fatal("successful formatting should reset save failure deduplication")
	}
	for _, detail := range []string{"first issue", "new issue", "new issue"} {
		req := w.captureFormatRequest(tab, candidate, false)
		err := &format.RunError{Name: "test", ExitCode: -1, Stderr: detail + " diagnostic", Err: errors.New(detail)}
		w.finishFormat(tab, req, formatResult{}, err, func() {})
	}
	if len(w.toasts) != 4 {
		t.Fatalf("different underlying failures should each show once, got %v", w.toasts)
	}
}
