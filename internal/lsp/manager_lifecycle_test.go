package lsp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestManagerStartupCrashDoesNotRetry(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{CrashImmediately: true})
	var log lockedLog
	m.SetLog(&log)
	changes := make(chan ServerStatus, 8)
	m.OnStatus(func(status []ServerStatus) { changes <- status[0] })
	m.Open(filepath.Join(root, "file.go"), "go", 1, "a")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, want := range []State{Starting, Crashed} {
		select {
		case got := <-changes:
			if got.State != want || got.Restarts != 0 {
				t.Fatalf("status = %+v, want state %v without retries", got, want)
			}
			if want == Crashed && (got.Err == "" || !strings.Contains(got.Stderr, "intentional startup crash")) {
				t.Fatalf("crashed status = %+v", got)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	m.workers.Wait()
	m.Open(filepath.Join(root, "second.go"), "go", 1, "b")
	m.workers.Wait()
	if status := m.Status()[0]; status.State != Crashed || status.Restarts != 0 {
		t.Fatalf("status after another open = %+v, want Crashed without retries", status)
	}
	if boots := matchingEvents(t, transcript, "start"); len(boots) != 1 {
		t.Fatalf("boot count = %d, want 1", len(boots))
	}
	if got := strings.Count(log.String(), "intentional startup crash"); got != 1 {
		t.Fatalf("startup stderr logged %d times, want 1", got)
	}
	if err := m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if stopped := m.Status()[0]; stopped.State != Stopped || stopped.Stderr != "" {
		t.Errorf("stopped status = %+v", stopped)
	}
}

func TestManagerCrashBackoffAndExhaustion(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{CrashAt: 1, CrashAfterFirst: true})
	path := filepath.Join(root, "file.go")
	m.Open(path, "go", 1, "a")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Completion(ctx, path, 0); err == nil {
		t.Fatal("the first request should crash the initialized server")
	}
	waitFor(t, 25*time.Second, "restart exhaustion", func() bool { return m.Status()[0].State == Crashed })
	status := m.Status()[0]
	if status.Restarts != 3 || status.Err == "" || !strings.Contains(status.Stderr, "intentional startup crash") {
		t.Fatalf("exhausted status = %+v", status)
	}
	boots := matchingEvents(t, transcript, "start")
	if len(boots) != 4 {
		t.Fatalf("boot count = %d, want 4", len(boots))
	}
	for i, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		actual := boots[i+1].Time.Sub(boots[i].Time)
		if actual < delay-50*time.Millisecond || actual > delay+4*time.Second {
			t.Errorf("backoff %d = %v, expected %v plus process startup time", i+1, actual, delay)
		}
	}
	if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "explicit restart crashed immediately", func() bool { return m.Status()[0].State == Crashed })
	if count := len(matchingEvents(t, transcript, "start")); count != 5 {
		t.Errorf("boot count after explicit restart = %d, want 5", count)
	}
	if got := m.Status()[0].Restarts; got != 0 {
		t.Errorf("explicit restart inherited %d previous attempts", got)
	}
}

func TestManagerReopensCurrentDocuments(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{CrashAt: 2, CrashFirstOnly: true})
	path, secondary := filepath.Join(root, "file.go"), filepath.Join(root, "other.js")
	m.Open(path, "go", 1, "initial")
	m.Open(secondary, "javascript", 1, "old")
	managerReady(t, m)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := m.Completion(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Hover(ctx, path, 0); err == nil {
		t.Fatal("second request should fail when the process crashes")
	}
	waitFor(t, 5*time.Second, "automatic restart scheduled", func() bool {
		status := m.Status()[0]
		return status.State == Starting && status.Err != ""
	})
	m.Change(path, 3, nil, "unsaved")
	m.Close(secondary)
	waitFor(t, 5*time.Second, "automatic restart ready", func() bool {
		status := m.Status()[0]
		return status.State == Ready && status.Restarts == 1
	})
	if _, err := m.Completion(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	verifyReopened(t, transcript, path, 2)
	if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Completion(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	verifyReopened(t, transcript, path, 3)
	if got := managerReady(t, m).Restarts; got != 0 {
		t.Errorf("explicit restart inherited %d previous attempts", got)
	}
}

func verifyReopened(t *testing.T, transcript, path string, attempts int) {
	t.Helper()
	boots := matchingEvents(t, transcript, "start")
	if len(boots) != attempts {
		t.Fatalf("boot count = %d, want %d", len(boots), attempts)
	}
	var opens []fakeEvent
	for _, event := range matchingEvents(t, transcript, "textDocument/didOpen") {
		if event.PID == boots[attempts-1].PID {
			opens = append(opens, event)
		}
	}
	if len(opens) != 1 {
		t.Fatalf("reopened %d documents, want the one still open", len(opens))
	}
	doc := decodeParams[struct {
		TextDocument struct {
			URI, Text string
			Version   int
		}
	}](t, opens[0]).TextDocument
	if doc.URI != fileURI(path) || doc.Text != "unsaved" || doc.Version != 3 {
		t.Errorf("reopened document = %+v", doc)
	}
}

func TestManagerMissingDoesNotRetry(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, []string{}, []ServerSpec{{
		Name: "missing", Languages: []string{"go"}, Command: []string{filepath.Join(root, "absent")},
		InstallHint: "install the fake",
	}})
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	changes := make(chan State, 16)
	m.OnStatus(func(status []ServerStatus) { changes <- status[0].State })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, filename := range []string{"file.go", "second.go"} {
		m.Open(filepath.Join(root, filename), "go", 1, "a")
		for _, want := range []State{Starting, Missing} {
			select {
			case got := <-changes:
				if got != want {
					t.Fatalf("callback state for %s = %v, want %v", filename, got, want)
				}
			case <-ctx.Done():
				t.Fatalf("missing server status callback for %s: want %v", filename, want)
			}
		}
		m.mu.Lock()
		s := m.servers[0]
		status, run := s.status, s.run
		m.mu.Unlock()
		if status.State != Missing || status.Restarts != 0 || status.Err == "" || status.InstallHint != "install the fake" || run != nil {
			t.Fatalf("server after opening %s: status = %+v, active run = %v", filename, status, run != nil)
		}
	}
	select {
	case extra := <-changes:
		t.Errorf("unexpected automatic restart, callback state %v", extra)
	case <-time.After(1200 * time.Millisecond):
	}
	if err := m.Restart("unknown"); err == nil {
		t.Error("unknown server restart succeeded")
	}
}

func TestManagerShutdownTimeout(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{IgnoreShutdown: true})
	m.Open(filepath.Join(root, "file.go"), "go", 1, "a")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := m.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want deadline exceeded", err)
	}
	if len(matchingEvents(t, transcript, "shutdown")) != 1 {
		t.Error("the server did not receive its shutdown request")
	}
	select {
	case <-m.stopped:
		if state := m.Status()[0].State; state != Stopped {
			t.Errorf("state = %v, want Stopped", state)
		}
	default:
		t.Fatal("Shutdown returned before the supervisor stopped")
	}
}

func TestManagerShutdownDuringInitialize(t *testing.T) {
	t.Run("graceful", func(t *testing.T) {
		root := t.TempDir()
		gate := filepath.Join(root, "gate")
		m, transcript := fakeManager(t, root, fakeConfig{Gate: gate})
		m.Open(filepath.Join(root, "file.go"), "go", 1, "a")
		waitFor(t, 5*time.Second, "initialize request", func() bool {
			return len(matchingEvents(t, transcript, "initialize")) == 1
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		finished := make(chan error, 1)
		go func() { finished <- m.Shutdown(ctx) }()
		waitFor(t, time.Second, "Stopped state", func() bool { return m.Status()[0].State == Stopped })
		testFile(t, gate)
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
		var methods []string
		for _, event := range events(t, transcript) {
			methods = append(methods, event.Method)
		}
		if want := []string{"start", "initialize", "initialized", "shutdown", "exit"}; !slices.Equal(methods, want) {
			t.Errorf("shutdown while starting: got %v, want %v", methods, want)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		root := t.TempDir()
		m, transcript := fakeManager(t, root, fakeConfig{Gate: filepath.Join(root, "gate")})
		m.Open(filepath.Join(root, "file.go"), "go", 1, "a")
		waitFor(t, 5*time.Second, "initialize request", func() bool {
			return len(matchingEvents(t, transcript, "initialize")) == 1
		})
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		if err := m.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("shutdown stuck initialize: got %v, want deadline exceeded", err)
		}
	})
}

func TestServerRoot(t *testing.T) {
	outside := t.TempDir()
	root := filepath.Join(outside, "workspace")
	file := filepath.Join(root, "a", "b", "file.go")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	testFile(t, filepath.Join(outside, "marker"))
	markers := []string{"marker"}
	if got := serverRoot(root, file, markers); got != root {
		t.Errorf("root with marker above workspace = %q, want %q", got, root)
	}
	if got := serverRoot(root, filepath.Join(outside, "file.go"), markers); got != root {
		t.Errorf("root for external file = %q, want %q", got, root)
	}
	nested := filepath.Join(root, "a")
	testFile(t, filepath.Join(nested, "marker"))
	if got := serverRoot(root, file, markers); got != nested {
		t.Errorf("marker root = %q, want %q", got, nested)
	}
	// A module below another (a Maven module under its reactor) is served by
	// the server of the outer one.
	testFile(t, filepath.Join(root, "a", "b", "marker"))
	if got := serverRoot(root, file, markers); got != nested {
		t.Errorf("multi-module root = %q, want outermost %q", got, nested)
	}
	testFile(t, filepath.Join(root, "marker"))
	if got := serverRoot(root, file, markers); got != root {
		t.Errorf("root with marker at workspace = %q, want %q", got, root)
	}
}
