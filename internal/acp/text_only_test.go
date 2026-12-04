package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func init() {
	fakeAgentModes["text-capabilities"] = fakeTextCapabilities
	fakeAgentInitialize["text-capabilities"] = json.RawMessage(`{
		"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"additionalDirectories":{}}}
	}`)
	fakeAgentModes["text-callbacks"] = fakeTextCallbacks
	fakeAgentModes["text-cancel"] = fakeTextCancel
	fakeAgentModes["text-close"] = fakeTextClose
	fakeAgentInitialize["text-close"] = json.RawMessage(`{
		"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"close":{}}}
	}`)
}

func startTextTestConn(t *testing.T, spec LaunchSpec, client Client, opts ...Option) (*Conn, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	conn, err := Start(ctx, spec, ClientInfo{Name: "test", Version: "1"}, client, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	return conn, ctx
}

func TestTextOnlyCapabilities(t *testing.T) {
	spec := fakeSpec(t, "text-capabilities")
	conn, ctx := startTextTestConn(t, spec, nil, WithTextOnly(), WithRoots([]string{"invalid-relative-root"}))
	state, err := conn.NewSession(ctx, NewSessionRequest{
		CWD: spec.Dir, AdditionalDirectories: []string{filepath.Join(spec.Dir, "other")},
		MCPServers: []json.RawMessage{json.RawMessage(`{"name":"unwanted"}`)},
	})
	if err != nil || state.SessionID != "text" {
		t.Fatalf("NewSession = %q, %v", state.SessionID, err)
	}
	if err := conn.CloseSession(ctx, state.SessionID); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("unsupported CloseSession = %v", err)
	}
}

func fakeTextCapabilities(w *testWire) error {
	msg, err := expectSessionRequest(w, "session/new", func(p map[string]json.RawMessage) bool {
		return len(p) == 2 && string(p["mcpServers"]) == "[]"
	})
	if err != nil {
		return err
	}
	if err := w.send(testMessage{ID: msg.ID, Result: json.RawMessage(`{"sessionId":"text"}`)}); err != nil {
		return err
	}
	return fakeTextWaitEOF(w)
}

type textCallbackSpy struct{ calls atomic.Int32 }

func (s *textCallbackSpy) ReadTextFile(context.Context, ReadTextFileRequest) (string, error) {
	s.calls.Add(1)
	return "private", nil
}

func (s *textCallbackSpy) WriteTextFile(context.Context, WriteTextFileRequest) error {
	s.calls.Add(1)
	return nil
}

func (s *textCallbackSpy) RequestPermission(context.Context, PermissionRequest) (PermissionOutcome, error) {
	s.calls.Add(1)
	return PermissionOutcome{OptionID: "allow"}, nil
}

func (*textCallbackSpy) SessionUpdate(SessionNotification) {}

func TestTextOnlyCallbacks(t *testing.T) {
	spy := &textCallbackSpy{}
	conn, ctx := startTextTestConn(t, fakeSpec(t, "text-callbacks"), spy, WithTextOnly())
	if reason, err := conn.Prompt(ctx, "text", nil); err != nil || reason != StopEndTurn {
		t.Fatalf("Prompt = %q, %v", reason, err)
	}
	if n := spy.calls.Load(); n != 0 {
		t.Fatalf("client received %d restricted callbacks", n)
	}
}

func fakeTextCallbacks(w *testWire) error {
	prompt, err := expectSessionRequest(w, "session/prompt", func(map[string]json.RawMessage) bool { return true })
	if err != nil {
		return err
	}
	for _, method := range []string{"fs/read_text_file", "fs/write_text_file", "terminal/create", "unknown/tool"} {
		response, err := fakeTextCallback(w, method, json.RawMessage(`{"sessionId":"text","path":"unused"}`))
		if err != nil || response.Error == nil || response.Error.Code != -32601 {
			return fmt.Errorf("expected %s to be rejected: %v", method, err)
		}
	}
	for _, tc := range []struct {
		options, outcome string
	}{
		{`[{"kind":"allow_once","optionId":"allow"},{"kind":"reject_once","optionId":"deny"}]`, `{"outcome":{"outcome":"selected","optionId":"deny"}}`},
		{`[{"kind":"allow_once","optionId":"allow"},{"kind":"reject_always","optionId":"deny"}]`, `{"outcome":{"outcome":"cancelled"}}`},
		{`[{"kind":"allow_once","optionId":"same"},{"kind":"reject_once","optionId":"same"},{"kind":"reject_once","optionId":""}]`, `{"outcome":{"outcome":"cancelled"}}`},
	} {
		params := json.RawMessage(`{"sessionId":"text","toolCall":{"toolCallId":"tool"},"options":` + tc.options + `}`)
		response, err := fakeTextCallback(w, "session/request_permission", params)
		if err != nil || response.Error != nil || string(response.Result) != tc.outcome {
			return fmt.Errorf("unexpected permission response: %s, %v", response.Result, err)
		}
	}
	if err := w.send(testMessage{ID: prompt.ID, Result: json.RawMessage(`{"stopReason":"end_turn"}`)}); err != nil {
		return err
	}
	return fakeTextWaitEOF(w)
}

func fakeTextCallback(w *testWire, method string, params json.RawMessage) (testMessage, error) {
	if err := w.send(testMessage{ID: json.RawMessage(`"callback"`), Method: method, Params: params}); err != nil {
		return testMessage{}, err
	}
	msg, err := w.receive()
	if err == nil && string(msg.ID) != `"callback"` {
		err = errors.New("callback response id did not match")
	}
	return msg, err
}

func TestCancelWithContext(t *testing.T) {
	t.Run("wire", func(t *testing.T) {
		conn, ctx := startTextTestConn(t, fakeSpec(t, "text-cancel"), nil)
		if err := conn.CancelWithContext(ctx, "text"); err != nil {
			t.Fatal(err)
		}
		var received bool
		if err := conn.call(ctx, "test/check", struct{}{}, &received); err != nil || !received {
			t.Fatalf("agent received cancellation = %v, %v", received, err)
		}
	})
	t.Run("blocked pipe", func(t *testing.T) {
		spec := fakeSpec(t, "transport-block-writer")
		conn, ctx := startTextTestConn(t, spec, nil)
		blocked := make(chan error, 1)
		go func() { blocked <- conn.call(ctx, "test/large", strings.Repeat("x", 8<<20), nil) }()
		waitAgentMarker(t, ctx, spec, "blocked")
		cancelCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if err := conn.CancelWithContext(cancelCtx, "text"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked CancelWithContext = %v", err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		checkTransportError(t, ctx, blocked, ErrClosed)
	})
}

func fakeTextCancel(w *testWire) error {
	msg, err := w.receive()
	if err != nil || msg.Method != "session/cancel" || msg.ID != nil || string(msg.Params) != `{"sessionId":"text"}` {
		return fmt.Errorf("invalid session/cancel notification: %+v, %v", msg, err)
	}
	check, err := expectSessionRequest(w, "test/check", func(map[string]json.RawMessage) bool { return true })
	if err != nil {
		return err
	}
	return w.send(testMessage{ID: check.ID, Result: json.RawMessage(`true`)})
}

func TestCloseSession(t *testing.T) {
	conn, ctx := startTextTestConn(t, fakeSpec(t, "text-close"), nil)
	if err := conn.CloseSession(ctx, "text"); err != nil {
		t.Fatal(err)
	}
}

func fakeTextClose(w *testWire) error {
	msg, err := expectSessionRequest(w, "session/close", func(p map[string]json.RawMessage) bool {
		return len(p) == 1 && string(p["sessionId"]) == `"text"`
	})
	if err != nil {
		return err
	}
	return w.send(testMessage{ID: msg.ID, Result: json.RawMessage(`{}`)})
}

func fakeTextWaitEOF(w *testWire) error {
	_, err := w.receive()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return fmt.Errorf("expected EOF: %v", err)
}
