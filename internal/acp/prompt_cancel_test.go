package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const blockedFrameSize = 2 << 20

func init() {
	fakeAgentModes["prompt-cancel-before-write"] = fakeCancelBeforePromptWrite
	fakeAgentModes["prompt-cancel-during-write"] = fakeCancelDuringPromptWrite
	fakeAgentModes["prompt-cancel-after-reply"] = fakeCancelAfterPromptReply
}

func TestPromptWithCancel(t *testing.T) {
	t.Run("unwritten prompt leaves connection reusable", func(t *testing.T) {
		spec := fakeSpec(t, "prompt-cancel-before-write")
		conn, ctx := startTextTestConn(t, spec, nil)
		blocker := startBlockedRPCTestCall(ctx, conn)
		waitAgentMarker(t, ctx, spec, "blocked")
		promptCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := startPromptCancelTestCall(promptCtx, conn, "skip this prompt")
		waitPendingPromptTestCall(t, ctx, conn)
		cancel()
		assertInterruptedPrompt(t, ctx, done, context.Canceled)
		openPromptTestGate(t, spec, "drain")
		checkTransportError(t, ctx, blocker, nil)
		assertPromptCancelWireReusable(t, ctx, conn)
	})
	t.Run("cancel follows the complete prompt frame", func(t *testing.T) {
		spec := fakeSpec(t, "prompt-cancel-during-write")
		conn, ctx := startTextTestConn(t, spec, nil)
		promptCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		done := startPromptCancelTestCall(promptCtx, conn, strings.Repeat("p", blockedFrameSize))
		waitAgentMarker(t, ctx, spec, "blocked")
		tool := errors.New("test tool interruption")
		cancel(tool)
		openPromptTestGate(t, spec, "drain")
		assertInterruptedPrompt(t, ctx, done, tool)
		assertPromptCancelWireReusable(t, ctx, conn)
	})
	t.Run("reply suppresses a cancel queued behind another write", func(t *testing.T) {
		spec := fakeSpec(t, "prompt-cancel-after-reply")
		conn, ctx := startTextTestConn(t, spec, nil)
		promptCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := startPromptCancelTestCall(promptCtx, conn, "reply without cancel")
		waitAgentMarker(t, ctx, spec, "prompt")
		blocker := startBlockedRPCTestCall(ctx, conn)
		waitAgentMarker(t, ctx, spec, "blocked")
		cancel()
		openPromptTestGate(t, spec, "reply")
		// The reply must end the interruption even while the writer is busy.
		assertInterruptedPrompt(t, ctx, done, context.Canceled)
		openPromptTestGate(t, spec, "drain")
		checkTransportError(t, ctx, blocker, nil)
		assertPromptCancelWireReusable(t, ctx, conn)
	})
}

type promptCancelTestResult struct {
	reason  StopReason
	tainted bool
	err     error
}

func startPromptCancelTestCall(ctx context.Context, c *Conn, text string) <-chan promptCancelTestResult {
	done := make(chan promptCancelTestResult, 1)
	go func() {
		reason, tainted, err := c.PromptWithCancel(ctx, "text", []ContentBlock{TextBlock(text)}, 4*time.Second)
		done <- promptCancelTestResult{reason, tainted, err}
	}()
	return done
}

func startBlockedRPCTestCall(ctx context.Context, c *Conn) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.call(ctx, "test/block", strings.Repeat("x", blockedFrameSize), nil) }()
	return done
}

func waitPendingPromptTestCall(t *testing.T, ctx context.Context, c *Conn) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		n := len(c.pending)
		c.mu.Unlock()
		if n == 2 {
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("prompt did not reach the busy writer")
		}
	}
}

func assertInterruptedPrompt(t *testing.T, ctx context.Context, done <-chan promptCancelTestResult, want error) {
	t.Helper()
	select {
	case result := <-done:
		if result.reason != "" || result.tainted || !errors.Is(result.err, want) {
			t.Fatalf("interrupted prompt = %+v, want %v and a reusable connection", result, want)
		}
	case <-ctx.Done():
		t.Fatal("interrupted prompt did not return")
	}
}

func assertPromptCancelWireReusable(t *testing.T, ctx context.Context, conn *Conn) {
	t.Helper()
	var ready bool
	if err := conn.call(ctx, "test/check", struct{}{}, &ready); err != nil || !ready {
		t.Fatalf("wire did not reach the reuse check = %v, %v", ready, err)
	}
}

func openPromptTestGate(t *testing.T, spec LaunchSpec, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(spec.Dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func fakeCancelBeforePromptWrite(w *testWire) error {
	if err := fakeStartHeldWrite(w); err != nil {
		return err
	}
	return fakeFinishBlockedRPC(w)
}

func fakeCancelDuringPromptWrite(w *testWire) error {
	if err := fakeStartHeldWrite(w); err != nil {
		return err
	}
	if err := fakeWaitPromptTestGate("drain"); err != nil {
		return err
	}
	prompt, err := fakeReadPromptForCancel(w)
	if err != nil {
		return err
	}
	cancel, err := w.receive()
	if err != nil || cancel.Method != "session/cancel" || cancel.ID != nil || string(cancel.Params) != `{"sessionId":"text"}` {
		return fmt.Errorf("cancel did not follow the full prompt frame: %s, %v", cancel.Method, err)
	}
	if err := w.send(testMessage{ID: prompt.ID, Result: json.RawMessage(`{"stopReason":"cancelled"}`)}); err != nil {
		return err
	}
	return fakePromptReuseCheck(w)
}

func fakeCancelAfterPromptReply(w *testWire) error {
	prompt, err := fakeReadPromptForCancel(w)
	if err != nil {
		return err
	}
	if err := os.WriteFile("prompt", nil, 0o600); err != nil {
		return err
	}
	if err := fakeStartHeldWrite(w); err != nil {
		return err
	}
	if err := fakeWaitPromptTestGate("reply"); err != nil {
		return err
	}
	if err := w.send(testMessage{ID: prompt.ID, Result: json.RawMessage(`{"stopReason":"end_turn"}`)}); err != nil {
		return err
	}
	return fakeFinishBlockedRPC(w)
}

func fakeReadPromptForCancel(w *testWire) (testMessage, error) {
	return expectSessionRequest(w, "session/prompt", func(p map[string]json.RawMessage) bool {
		return string(p["sessionId"]) == `"text"` && len(p["prompt"]) > 0
	})
}

func fakeStartHeldWrite(w *testWire) error {
	if _, err := w.reader.Peek(1); err != nil {
		return err
	}
	return os.WriteFile("blocked", nil, 0o600)
}

func fakeFinishBlockedRPC(w *testWire) error {
	if err := fakeWaitPromptTestGate("drain"); err != nil {
		return err
	}
	msg, err := w.receive()
	if err != nil || msg.Method != "test/block" || msg.ID == nil {
		return fmt.Errorf("unexpected frame at blocked RPC: %q, %v", msg.Method, err)
	}
	if err := w.send(testMessage{ID: msg.ID, Result: json.RawMessage(`{}`)}); err != nil {
		return err
	}
	return fakePromptReuseCheck(w)
}

func fakePromptReuseCheck(w *testWire) error {
	msg, err := expectSessionRequest(w, "test/check", func(map[string]json.RawMessage) bool { return true })
	if err != nil {
		return err
	}
	return w.send(testMessage{ID: msg.ID, Result: json.RawMessage(`true`)})
}

func fakeWaitPromptTestGate(name string) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("test did not open gate %q", name)
}
