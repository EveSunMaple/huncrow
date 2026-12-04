package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
)

type textFixture struct {
	t     *testing.T
	ctx   context.Context
	svc   *Service
	agent Agent
	log   string
}

func newTextFixture(t *testing.T, mode string, opts ServiceOptions) textFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	base := t.TempDir()
	opts.Client = acp.ClientInfo{Name: "test", Version: "1"}
	if opts.PrivateSessionDir == "" {
		opts.PrivateSessionDir = filepath.Join(base, "private-sessions")
	}
	svc := NewService(opts)
	t.Cleanup(svc.Shutdown)
	agent := serviceFakeAgent(t, "text-service")
	log := filepath.Join(base, "events")
	agent.Launch.Env = append(agent.Launch.Env, textFakeLog+"="+log, textFakeMode+"="+mode)
	return textFixture{t, ctx, svc, agent, log}
}

func (f textFixture) events(method string) []textWireEvent {
	f.t.Helper()
	events, err := readTextWireEvents(f.log)
	if err != nil {
		f.t.Fatal(err)
	}
	var result []textWireEvent
	for _, ev := range events {
		if ev.Method == method {
			result = append(result, ev)
		}
	}
	return result
}

func (f textFixture) waitEvent(method, value string) textWireEvent {
	f.t.Helper()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		for _, ev := range f.events(method) {
			if ev.Value == value {
				return ev
			}
		}
		select {
		case <-ticker.C:
		case <-f.ctx.Done():
			f.t.Fatalf("no wire event %s %q: %v", method, value, f.ctx.Err())
		}
	}
}

func (f textFixture) generate(agent Agent) {
	f.t.Helper()
	if got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: agent, Prompt: "ok"}); err != nil || got != "ok" {
		f.t.Fatalf("GenerateText = %q, %v", got, err)
	}
}

func (f textFixture) process() *textProcess {
	f.t.Helper()
	f.svc.mu.Lock()
	defer f.svc.mu.Unlock()
	p := f.svc.text.process
	if p == nil {
		f.t.Fatal("background process slot is empty")
	}
	select {
	case <-p.ready:
		return p
	default:
		f.t.Fatal("background process was not initialized")
		return nil
	}
}

func (f textFixture) assertReaped(p *textProcess) {
	f.t.Helper()
	select {
	case <-p.done:
	case <-f.ctx.Done():
		f.t.Fatal("background process did not finish cleanup")
	}
	select {
	case <-p.conn.Done():
	default:
		f.t.Fatal("background connection is still running")
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("background working directory still present: %v", err)
	}
}

func TestGenerateTextReuse(t *testing.T) {
	for _, mode := range []string{"", "no-close"} {
		name := "with-close"
		if mode != "" {
			name = mode
		}
		t.Run(name, func(t *testing.T) {
			f := newTextFixture(t, mode, ServiceOptions{})
			if len(f.events("initialize")) != 0 {
				t.Fatal("background agent started eagerly")
			}
			f.generate(f.agent)
			f.generate(f.agent)
			if _, err := f.svc.ProbeTextOptions(f.ctx, f.agent, ""); err != nil {
				t.Fatal(err)
			}
			starts, sessions := f.events("initialize"), f.events("new")
			if len(starts) != 1 || starts[0].Value != "true" || len(sessions) != 3 {
				t.Fatalf("initialize = %+v, session/new = %+v", starts, sessions)
			}
			seen := make(map[string]bool)
			for _, ev := range sessions {
				if ev.PID != starts[0].PID || seen[ev.Session] || ev.Dir != starts[0].Dir {
					t.Fatalf("session is not independent on the reused process: %+v", ev)
				}
				seen[ev.Session] = true
			}
			closed := f.events("close")
			if mode == "no-close" && len(closed) != 0 || mode == "" && len(closed) != len(sessions) {
				t.Fatalf("session/close = %+v", closed)
			}
			for i, ev := range closed {
				if ev.Session != sessions[i].Session || ev.PID != starts[0].PID {
					t.Fatalf("closed wrong session: %+v", ev)
				}
			}
		})
	}
}

func TestGenerateTextWire(t *testing.T) {
	host := newServiceTestHost(t)
	f := newTextFixture(t, "", ServiceOptions{Host: host})
	got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "wire"})
	if err != nil || got != "Hello, World" {
		t.Fatalf("mixed GenerateText = %q, %v", got, err)
	}
	checkQuietTextHost(t, host)
	chat := openServiceChat(t, f.ctx, f.svc, f.agent, Workspace{Root: t.TempDir(), Extra: []string{t.TempDir()}})
	if reason, err := f.svc.Prompt(f.ctx, chat.ID, []acp.ContentBlock{acp.TextBlock("ok")}); err != nil || reason != acp.StopEndTurn {
		t.Fatalf("ordinary Prompt = %q, %v", reason, err)
	}
	starts := f.events("initialize")
	if len(starts) != 2 || starts[0].Value != "true" || starts[1].Value != "false" || starts[0].PID == starts[1].PID {
		t.Fatalf("private and ordinary handshakes = %+v", starts)
	}
}

func checkQuietTextHost(t *testing.T, host *serviceTestHost) {
	t.Helper()
	select {
	case ev := <-host.events:
		t.Fatalf("background session emitted Host event %T", ev)
	default:
	}
}

func TestGenerateTextOptions(t *testing.T) {
	t.Run("grouped and linked", func(t *testing.T) {
		f := newTextFixture(t, "modern", ServiceOptions{})
		if got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "ok", Model: "advanced", ThoughtLevel: "high"}); err != nil || got != "ok" {
			t.Fatalf("GenerateText = %q, %v", got, err)
		}
		var calls []string
		for _, ev := range f.events("set_config_option") {
			calls = append(calls, ev.Value)
		}
		if !reflect.DeepEqual(calls, []string{"model-id=advanced", "effort-id=high"}) {
			t.Fatalf("option calls = %v", calls)
		}
		for _, req := range []TextRequest{{Model: "missing"}, {ThoughtLevel: "high"}, {Model: "advanced", ThoughtLevel: "low"}} {
			req.Agent, req.Prompt = f.agent, "do not send"
			if got, err := f.svc.GenerateText(f.ctx, req); got != "" || !errors.Is(err, ErrOptionUnavailable) {
				t.Fatalf("invalid option GenerateText = %q, %v", got, err)
			}
		}
		f.generate(f.agent)
		if len(f.events("prompt")) != 2 || len(f.events("set_config_option")) != 3 {
			t.Fatal("invalid options sent a prompt or unspecified options were set")
		}
	})
	t.Run("legacy", func(t *testing.T) {
		f := newTextFixture(t, "legacy", ServiceOptions{})
		if got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "ok", Model: "advanced"}); err != nil || got != "ok" {
			t.Fatalf("legacy GenerateText = %q, %v", got, err)
		}
		calls := f.events("set_model")
		if len(calls) != 1 || calls[0].Value != "advanced" || len(f.events("set_config_option")) != 0 {
			t.Fatalf("wrong legacy option RPCs: %+v", calls)
		}
		if _, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, ThoughtLevel: "low"}); !errors.Is(err, ErrOptionUnavailable) {
			t.Fatalf("absent thought level = %v", err)
		}
	})
}

func TestProbeTextOptions(t *testing.T) {
	for _, mode := range []string{"modern", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			f := newTextFixture(t, mode, ServiceOptions{})
			for _, model := range []string{"", "advanced"} {
				opts, err := f.svc.ProbeTextOptions(f.ctx, f.agent, model)
				if err != nil {
					t.Fatal(err)
				}
				want := model
				if want == "" {
					want = "basic"
				}
				opt, ok := acp.FindOption(opts, "model")
				if !ok || opt.CurrentValue != want || mode == "legacy" && opt.ID != syntheticModelID {
					t.Fatalf("model = %+v, want %q", opt, want)
				}
				if mode == "modern" {
					thought, ok := acp.FindOption(opts, "thought_level")
					if !ok || model == "advanced" && (thought.CurrentValue != "medium" || len(thought.Values()) != 2) || len(opt.Groups) != 1 {
						t.Fatalf("linked or grouped options = %+v", opts)
					}
				}
			}
			if opts, err := f.svc.ProbeTextOptions(f.ctx, f.agent, "missing"); opts != nil || !errors.Is(err, ErrOptionUnavailable) {
				t.Fatalf("invalid probe = %+v, %v", opts, err)
			}
			if len(f.events("prompt")) != 0 || len(f.events("initialize")) != 1 {
				t.Fatal("probe sent a prompt or did not reuse the process")
			}
		})
	}
}

func TestGenerateTextOutcomes(t *testing.T) {
	host := newServiceTestHost(t)
	f := newTextFixture(t, "", ServiceOptions{Host: host})
	for _, tc := range []struct {
		prompt string
		want   error
		reason acp.StopReason
	}{
		{prompt: "boundary"}, {prompt: "overflow", want: ErrTextTooLarge}, {prompt: "blank", want: ErrEmptyText},
		{prompt: "tool", want: ErrUnexpectedTool}, {prompt: "tool-update", want: ErrUnexpectedTool},
		{prompt: "refusal", reason: acp.StopRefusal}, {prompt: "max_tokens", reason: acp.StopMaxTokens},
		{prompt: "max_turn_requests", reason: acp.StopMaxTurnRequests}, {prompt: "unknown", reason: textFakeSensitive},
		{prompt: "cancelled", want: context.Canceled}, {prompt: "auth"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: tc.prompt})
			if tc.prompt == "boundary" {
				if err != nil || len(got) != 16<<10 || !strings.HasSuffix(got, "界") {
					t.Fatalf("16 KiB boundary = %d bytes, %v", len(got), err)
				}
				return
			}
			if got != "" || err == nil || strings.Contains(err.Error(), textFakeSensitive) {
				t.Fatalf("unexpected error or text disclosure: text length %d, error %v", len(got), err)
			}
			switch {
			case tc.want != nil:
				if !errors.Is(err, tc.want) {
					t.Fatalf("error = %v, want %v", err, tc.want)
				}
			case tc.reason != "":
				var stopped *TurnStoppedError
				if !errors.As(err, &stopped) || stopped.Reason != tc.reason {
					t.Fatalf("error = %v, want TurnStoppedError", err)
				}
			default:
				assertTextAuth(t, f.agent.ID, err)
			}
		})
	}
	if len(f.events("cancel")) != 2 || len(f.events("initialize")) != 1 {
		t.Fatal("tool cancellation did not complete on the reused process")
	}
	checkQuietTextHost(t, host)
	t.Run("tool before prompt leaves process reusable", func(t *testing.T) {
		f := newTextFixture(t, "early-tool", ServiceOptions{})
		got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "do not send"})
		if got != "" || !errors.Is(err, ErrUnexpectedTool) || len(f.events("prompt")) != 0 || len(f.events("cancel")) != 0 {
			t.Fatalf("early tool = %q, %v, prompts %v, cancels %v", got, err, f.events("prompt"), f.events("cancel"))
		}
		p := f.process()
		f.generate(f.agent)
		if f.process() != p {
			t.Fatal("tool before prompt stopped a reusable process")
		}
	})
	t.Run("auth on new", func(t *testing.T) {
		f := newTextFixture(t, "auth-new", ServiceOptions{})
		got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "do not send"})
		if got != "" || len(f.events("prompt")) != 0 {
			t.Fatal("prompt was sent without an authenticated session")
		}
		assertTextAuth(t, f.agent.ID, err)
	})
}

func assertTextAuth(t *testing.T, agent string, err error) {
	t.Helper()
	var auth *AuthRequiredError
	var rpcErr *acp.RPCError
	if !errors.As(err, &auth) || auth.AgentID != agent || len(auth.Methods) != 1 || auth.Methods[0].ID != "login" ||
		!errors.As(err, &rpcErr) || rpcErr.Code != -32000 || len(rpcErr.Data) != 0 || strings.Contains(rpcErr.Error(), textFakeSensitive) {
		t.Fatalf("authentication error = %v", err)
	}
}
