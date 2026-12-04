package agents

import (
	"context"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
)

type earlyTextUpdate struct {
	sessionOptions
	tool bool
}

// textTurn is guarded by textProcess.updateMu. The tool signal can also be
// observed while waiting for an RPC without taking the update lock.
type textTurn struct {
	sessionOptions
	sessionID string
	early     map[string]*earlyTextUpdate
	tool      chan struct{}
	interrupt context.CancelCauseFunc
	collect   bool
	text      strings.Builder
	tooLarge  bool
}

func (t *textTurn) toolError() error {
	select {
	case <-t.tool:
		return ErrUnexpectedTool
	default:
		return nil
	}
}

func (p *textProcess) SessionUpdate(n acp.SessionNotification) {
	p.updateMu.Lock()
	defer p.updateMu.Unlock()
	t := p.turn
	if t == nil {
		return
	}
	if t.sessionID == "" {
		t.saveEarly(n)
		return
	}
	if n.SessionID != t.sessionID {
		return
	}
	switch u := n.Update.(type) {
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		if t.toolError() == nil {
			close(t.tool)
			if t.interrupt != nil {
				t.interrupt(ErrUnexpectedTool)
			}
		}
	case acp.UpdateMessageChunk:
		if t.collect && !t.tooLarge && u.Role == "agent" && u.Content.Type == "text" {
			if len(u.Content.Text) > maxTextBytes-t.text.Len() {
				t.tooLarge = true
				return
			}
			t.text.WriteString(u.Content.Text)
		}
	default:
		t.updateOptions(u)
	}
}

func (t *textTurn) saveEarly(n acp.SessionNotification) {
	switch n.Update.(type) {
	case acp.UpdateConfigOptions, acp.UpdateCurrentMode, acp.UpdateToolCall, acp.UpdateToolCallUpdate:
	default:
		return
	}
	u := t.early[n.SessionID]
	if u == nil {
		u = &earlyTextUpdate{}
		t.early[n.SessionID] = u
	}
	switch n.Update.(type) {
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		u.tool = true
	default:
		u.updateOptions(n.Update)
	}
}

// ACP rejects these in the text-only dispatcher before invoking the client.
func (*textProcess) ReadTextFile(context.Context, acp.ReadTextFileRequest) (string, error) {
	return "", acp.ErrNotSupported
}

func (*textProcess) WriteTextFile(context.Context, acp.WriteTextFileRequest) error {
	return acp.ErrNotSupported
}

func (*textProcess) RequestPermission(context.Context, acp.PermissionRequest) (acp.PermissionOutcome, error) {
	return acp.PermissionOutcome{Cancelled: true}, nil
}

func (p *textProcess) promptText(ctx context.Context, t *textTurn, prompt string) (string, error) {
	promptCtx, interrupt := context.WithCancelCause(ctx)
	defer interrupt(nil)
	p.updateMu.Lock()
	if err := t.toolError(); err != nil {
		p.updateMu.Unlock()
		return "", err
	}
	t.collect = true
	t.interrupt = interrupt
	p.updateMu.Unlock()
	reason, tainted, err := p.conn.PromptWithCancel(promptCtx, t.sessionID, []acp.ContentBlock{acp.TextBlock(prompt)}, textGrace)
	p.updateMu.Lock()
	t.collect = false
	t.interrupt = nil
	cause := t.toolError()
	p.updateMu.Unlock()
	if tainted {
		p.cancel()
	}
	if cause != nil {
		return "", cause
	}
	if err != nil {
		return "", err
	}
	return textResult(t, reason)
}
