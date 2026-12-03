package lsp

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestManagerRecoversFromMissing(t *testing.T) {
	for _, trigger := range []string{"Open", "Restart"} {
		t.Run(trigger, func(t *testing.T) {
			testManagerRecoversFromMissing(t, trigger)
		})
	}
}

func testManagerRecoversFromMissing(t *testing.T, trigger string) {
	t.Helper()
	root := t.TempDir()
	gate := filepath.Join(root, "initialize")
	value, transcript := fakeServerConfig(t, fakeConfig{Gate: gate})
	const command = "fake-lsp.exe"
	env := append(os.Environ(), "PATH="+root, "PATHEXT=.EXE", fakeServerEnv+"="+value)
	m := NewManager(root, env, []ServerSpec{{Name: "fake", Languages: []string{"go"}, Command: []string{command}}})
	cleanupManager(t, m)
	m.Open("first.go", "go", 1, "a")
	waitFor(t, 5*time.Second, "Missing state", func() bool { return m.Status()[0].State == Missing })
	copyTestExecutable(t, filepath.Join(root, command))
	wantOpens := 3
	if trigger == "Open" {
		m.Open("second.go", "go", 1, "b")
		wantOpens++
	} else if err := m.Restart("fake"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "initialize request", func() bool {
		return len(matchingEvents(t, transcript, "initialize")) > 0
	})
	var opens sync.WaitGroup
	for _, name := range []string{"third.go", "fourth.go"} {
		opens.Go(func() { m.Open(name, "go", 1, "new") })
	}
	opens.Wait()
	testFile(t, gate)
	if status := managerReady(t, m); status.Restarts != 0 {
		t.Errorf("recovered status = %+v, want no crash retries", status)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Completion(ctx, "first.go", 0); err != nil {
		t.Fatal(err)
	}
	if boots := matchingEvents(t, transcript, "start"); len(boots) != 1 {
		t.Errorf("boot count = %d, want 1", len(boots))
	}
	if got := len(matchingEvents(t, transcript, "textDocument/didOpen")); got != wantOpens {
		t.Errorf("didOpen count = %d, want %d", got, wantOpens)
	}
}
