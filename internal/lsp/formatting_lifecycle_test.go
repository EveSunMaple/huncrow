package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestManagerFormattingWaitsForInitialize(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "initialize-gate")
	m, transcript := fakeManager(t, root, fakeConfig{Gate: gate, Capabilities: json.RawMessage(formatCapabilities)})
	defer testFile(t, gate)
	const path, source = "file.go", "starting"
	if got := m.FormatSupport(path); got != (FormatSupport{}) {
		t.Fatalf("support for unopened document = %+v, want unavailable", got)
	}
	m.Open(path, "go", 1, source)
	waitFor(t, 5*time.Second, "initialize request", func() bool {
		return len(matchingEvents(t, transcript, "initialize")) == 1
	})
	if got := m.FormatSupport(path); got != (FormatSupport{Server: true}) {
		t.Fatalf("support while starting = %+v, want pending", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	canceled, cancelQuery := context.WithCancel(ctx)
	defer cancelQuery()
	opts := FormattingOptions{TabSize: 4}
	rangeFinished := make(chan error, 1)
	go func() {
		_, err := m.FormatRange(symbolWaitContext{canceled, cancelQuery}, path, 0, 1, opts)
		rangeFinished <- err
	}()
	if err := waitForFormatting(t, ctx, rangeFinished); !errors.Is(err, context.Canceled) {
		t.Fatalf("FormatRange canceled during initialize = %v, want context.Canceled", err)
	}

	waiting := make(chan struct{})
	queryCtx := symbolWaitContext{ctx, sync.OnceFunc(func() { close(waiting) })}
	finished := make(chan error, 1)
	go func() {
		got, err := m.Format(queryCtx, path, opts)
		if err == nil && (got.Text != source || len(got.Edits) != 0) {
			err = fmt.Errorf("unexpected result %+v", got)
		}
		finished <- err
	}()
	select {
	case <-waiting:
	case err := <-finished:
		t.Fatalf("Format completed before initialization: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	testFile(t, gate)
	if err := waitForFormatting(t, ctx, finished); err != nil {
		t.Fatal(err)
	}
	if count := len(matchingEvents(t, transcript, formatRangeRequest)); count != 0 {
		t.Errorf("canceled range request reached server %d times", count)
	}
}

func waitForFormatting(t *testing.T, ctx context.Context, finished <-chan error) error {
	t.Helper()
	select {
	case err := <-finished:
		return err
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return ctx.Err()
	}
}

func TestManagerFormattingUsesRequestSnapshot(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "formatting-gate")
	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities:   json.RawMessage(formatCapabilities),
		Formatting:     formatFixture(t, formatLineEdit(1, 3, "emoji")),
		FormattingGate: gate,
	})
	defer testFile(t, gate)
	const path, previous = "file.go", "a😀z"
	m.Open(path, "go", 1, previous)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		got, err := m.Format(ctx, path, FormattingOptions{TabSize: 4})
		if err == nil && (got.Text != previous || !slices.Equal(got.Edits, []TextEdit{{1, 5, "emoji"}})) {
			err = fmt.Errorf("Format = %+v, want edits against snapshot %q", got, previous)
		}
		finished <- err
	}()
	waitFor(t, 5*time.Second, "formatting request", func() bool {
		return len(matchingEvents(t, transcript, formatRequest)) == 1
	})
	m.Change(path, 2, nil, "abc")
	testFile(t, gate)
	if err := waitForFormatting(t, ctx, finished); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Hover(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, event := range events(t, transcript) {
		if event.Method == formatRequest || event.Method == "textDocument/didChange" {
			methods = append(methods, event.Method)
		}
	}
	if want := []string{formatRequest, "textDocument/didChange"}; !slices.Equal(methods, want) {
		t.Errorf("format and change order = %v, want %v", methods, want)
	}
}

func TestManagerFormattingSupportAfterCrash(t *testing.T) {
	m, _ := fakeManager(t, t.TempDir(), fakeConfig{
		Capabilities: json.RawMessage(formatCapabilities), CrashAt: 1,
	})
	const path = "file.go"
	m.Open(path, "go", 1, "package p")
	managerReady(t, m)
	m.SetStartGuard(func() error { return errors.New("restart blocked for test") })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Format(ctx, path, FormattingOptions{TabSize: 4}); err == nil {
		t.Fatal("the formatting request should crash the server")
	}
	waitFor(t, 5*time.Second, "crashed state", func() bool { return m.Status()[0].State == Crashed })
	if got := m.FormatSupport(path); got != (FormatSupport{}) {
		t.Errorf("support after server crash = %+v, want unavailable", got)
	}
}

func TestManagerFormattingSupportWithoutServer(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, nil, []ServerSpec{{
		Name: "missing", Languages: []string{"go"}, Command: []string{filepath.Join(root, "absent")},
	}})
	cleanupManager(t, m)
	m.Open("note.txt", "text", 1, "plain text")
	if got := m.FormatSupport("note.txt"); got != (FormatSupport{}) {
		t.Errorf("support for a document without a registered server = %+v, want unavailable", got)
	}
	const path = "file.go"
	m.Open(path, "go", 1, "package p")
	waitFor(t, 5*time.Second, "missing state", func() bool { return m.Status()[0].State == Missing })
	if got := m.FormatSupport(path); got != (FormatSupport{}) {
		t.Errorf("support with a missing server executable = %+v, want unavailable", got)
	}
}
