package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func TestGenerateTextHistory(t *testing.T) {
	t.Run("concurrent registration and restart", testTextConcurrentHistory)
	t.Run("reject relative cwd on public session", func(t *testing.T) {
		f := newTextFixture(t, "relative-public", ServiceOptions{})
		f.generate(f.agent)
		entries, err := f.svc.Sessions(f.ctx, f.agent, Workspace{Root: t.TempDir()})
		if entries != nil || err == nil || !strings.Contains(err.Error(), "relative working directory") {
			t.Fatalf("public relative cwd = %+v, %v", entries, err)
		}
	})
	t.Run("cancelled creation is still registered", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		gate := filepath.Join(t.TempDir(), "return-new-session")
		f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+gate)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := f.start(ctx, "do not send")
		event := f.waitEvent("new", "true")
		cancel()
		releaseTextTestGate(t, gate)
		if result := f.wait(done); result.text != "" || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancelled session creation = %+v", result)
		}
		if len(f.events("prompt")) != 0 || len(f.events("close")) != 1 {
			t.Fatal("cancelled creation prompted or skipped session close")
		}
		assertPrivateMarker(t, f.svc, f.agent.ID, event.Session)
		assertVisibleTextHistory(t, f.ctx, f.svc, f.agent, Workspace{Root: t.TempDir()})
	})
	t.Run("marker creation fails before options or prompt", func(t *testing.T) {
		f := newTextFixture(t, "modern", ServiceOptions{})
		gate := filepath.Join(t.TempDir(), "return-new-session")
		f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+gate)
		done := make(chan generatedResult, 1)
		go func() {
			got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "do not send", Model: "advanced"})
			done <- generatedResult{got, err}
		}()
		event := f.waitEvent("new", "true")
		p := f.process()
		if err := os.Mkdir(f.svc.privateSessionPath(f.agent.ID, event.Session), 0o700); err != nil {
			t.Fatal(err)
		}
		releaseTextTestGate(t, gate)
		if result := f.wait(done); result.text != "" || result.err == nil {
			t.Fatalf("invalid marker generation = %+v", result)
		}
		if len(f.events("set_config_option")) != 0 || len(f.events("prompt")) != 0 {
			t.Fatal("sent options or prompt before successfully recording ownership")
		}
		f.assertReaped(p)
	})
	t.Run("validation before waiting for the slot", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		svc := NewService(ServiceOptions{Client: f.svc.opts.Client})
		t.Cleanup(svc.Shutdown)
		ctx, cancel := context.WithCancel(f.ctx)
		cancel()
		for _, check := range []struct {
			service *Service
			agent   Agent
			want    string
		}{
			{f.svc, Agent{}, "background agent is not ready"},
			{svc, f.agent, "private session directory is required"},
		} {
			check.service.text.serial <- struct{}{}
			got, err := check.service.GenerateText(ctx, TextRequest{Agent: check.agent})
			<-check.service.text.serial
			if got != "" || err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatalf("validation while the slot is busy = %q, %v, want %q", got, err, check.want)
			}
		}
		if len(f.events("initialize")) != 0 {
			t.Fatal("started a background agent without a marker directory")
		}
	})
}

func testTextConcurrentHistory(t *testing.T) {
	f := newTextFixture(t, "", ServiceOptions{})
	gateDir := t.TempDir()
	newGate, turnGate := filepath.Join(gateDir, "new"), filepath.Join(gateDir, "turn")
	f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+newGate, textFakeTurnGate+"="+turnGate)
	ws := Workspace{Root: t.TempDir()}
	otherWindow := NewService(f.svc.opts)
	t.Cleanup(otherWindow.Shutdown)
	generation := f.start(f.ctx, "hold")
	private := f.waitEvent("new", "true")
	marker := f.svc.privateSessionPath(f.agent.ID, private.Session)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker should await session/new response: %v", err)
	}
	type listResult struct {
		entries []acp.SessionSummary
		err     error
	}
	blocked, cancel := context.WithCancel(f.ctx)
	defer cancel()
	list := make(chan listResult, 1)
	go func() {
		entries, err := otherWindow.Sessions(blocked, f.agent, ws)
		list <- listResult{entries, err}
	}()
	f.waitEvent("list", "next")
	cancel()
	select {
	case result := <-list:
		if result.entries != nil || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("history escaped private registration: %+v", result)
		}
	case <-f.ctx.Done():
		t.Fatal("history did not cancel while registration was pending")
	}
	go func() {
		entries, err := otherWindow.Sessions(f.ctx, f.agent, ws)
		list <- listResult{entries, err}
	}()
	releaseTextTestGate(t, newGate)
	f.waitEvent("prompt", "hold")
	assertPrivateMarker(t, f.svc, f.agent.ID, private.Session)
	select {
	case result := <-list:
		checkVisibleTextHistory(t, result.entries, result.err)
	case <-f.ctx.Done():
		t.Fatal("history waited for the entire generation")
	}
	releaseTextTestGate(t, turnGate)
	if got := f.wait(generation); got.text != "ok" || got.err != nil {
		t.Fatalf("text result = %+v", got)
	}
	p := f.process()
	f.svc.Shutdown()
	f.assertReaped(p)
	assertPrivateMarker(t, f.svc, f.agent.ID, private.Session)
	restarted := NewService(f.svc.opts)
	t.Cleanup(restarted.Shutdown)
	assertVisibleTextHistory(t, f.ctx, restarted, f.agent, ws)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if sessions, err := restarted.Sessions(f.ctx, f.agent, ws); sessions != nil || err == nil {
		t.Fatalf("unreadable ownership returned history: %+v, %v", sessions, err)
	}
}

func assertPrivateMarker(t *testing.T, svc *Service, agent, session string) {
	t.Helper()
	path := svc.privateSessionPath(agent, session)
	data, err := os.ReadFile(path)
	if len(filepath.Base(path)) != 64 || err != nil || len(data) != 0 {
		t.Fatalf("expected an empty hashed ownership marker: size %d, %v", len(data), err)
	}
	if err := writePrivateSessionMarker(path); err != nil {
		t.Fatalf("repeated registration: %v", err)
	}
}

func releaseTextTestGate(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertVisibleTextHistory(t *testing.T, ctx context.Context, svc *Service, agent Agent, ws Workspace) {
	t.Helper()
	entries, err := svc.Sessions(ctx, agent, ws)
	checkVisibleTextHistory(t, entries, err)
}

func checkVisibleTextHistory(t *testing.T, entries []acp.SessionSummary, err error) {
	t.Helper()
	if err != nil || len(entries) != 2 || entries[0].SessionID != "public-without-cwd" || entries[1].SessionID != "public-here" {
		t.Fatalf("visible history = %+v, %v", entries, err)
	}
}
