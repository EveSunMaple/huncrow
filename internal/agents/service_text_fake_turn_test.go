package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
)

func (f *textFake) prompt(msg serviceFakeMessage, prompt string) error {
	if err := f.log("prompt", f.active, prompt); err != nil {
		return err
	}
	reason := acp.StopEndTurn
	text := "ok"
	switch prompt {
	case "wire":
		if err := f.mixedUpdates(); err != nil {
			return err
		}
		text = "World"
	case "cancel", "tool", "tool-update":
		if err := f.waitCancel(prompt); err != nil {
			return err
		}
		return f.reply(msg.ID, map[string]any{"stopReason": acp.StopCancelled})
	case "block":
		time.Sleep(time.Minute)
		return errors.New("client did not reap the blocked agent")
	case "exit":
		fmt.Fprintln(os.Stderr, textFakeSensitive)
		os.Exit(23)
	case "auth":
		return f.replyError(msg.ID, acp.RPCError{Code: -32000, Message: textFakeSensitive, Data: json.RawMessage(`"` + textFakeSensitive + `"`)})
	case "hold":
		if err := textFakeWaitGate(os.Getenv(textFakeTurnGate)); err != nil {
			return err
		}
	case "boundary", "overflow":
		if err := f.chunk(f.active, "agent_message_chunk", acp.TextBlock(strings.Repeat("x", (16<<10)-len("界")))); err != nil {
			return err
		}
		text = "界"
		if prompt == "overflow" {
			text += "!"
		}
	case "blank":
		text = " \n\t"
	case "refusal", "max_tokens", "max_turn_requests", "cancelled":
		reason, text = acp.StopReason(prompt), textFakeSensitive
	case "unknown":
		reason, text = acp.StopReason(textFakeSensitive), textFakeSensitive
	}
	if err := f.chunk(f.active, "agent_message_chunk", acp.TextBlock(text)); err != nil {
		return err
	}
	return f.reply(msg.ID, map[string]any{"stopReason": reason})
}

func (f *textFake) replyBeforeReadingPrompt() error {
	for _, want := range []json.Token{json.Delim('{'), "jsonrpc", "2.0", "id"} {
		if got, err := f.decoder.Token(); err != nil || got != want {
			return fmt.Errorf("unexpected prompt header token %v, want %v, read error %v", got, want, err)
		}
	}
	var id json.RawMessage
	if err := f.decoder.Decode(&id); err != nil {
		return err
	}
	for _, want := range []string{"method", "session/prompt"} {
		if got, err := f.decoder.Token(); err != nil || got != want {
			return fmt.Errorf("unexpected prompt method token %v, want %q, read error %v", got, want, err)
		}
	}
	if err := f.log("prompt-header", f.active, ""); err != nil {
		return err
	}
	if err := textFakeWaitGate(os.Getenv(textFakeTurnGate)); err != nil {
		return err
	}
	if err := f.reply(id, map[string]any{"stopReason": acp.StopEndTurn}); err != nil {
		return err
	}
	// The client routes the early reply before this notification interrupts the
	// turn. The rest of the oversized prompt stays unread in the pipe.
	if err := f.update(f.active, map[string]string{"sessionUpdate": "tool_call", "toolCallId": "early"}); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return errors.New("client did not reap the agent with a partial prompt")
}

func (f *textFake) mixedUpdates() error {
	for _, chunk := range []struct{ session, kind, text string }{
		{f.active, "user_message_chunk", "user"},
		{f.active, "agent_thought_chunk", "thought"},
		{"other", "agent_message_chunk", "other"},
		{f.active, "agent_message_chunk", "Hello, "},
	} {
		if err := f.chunk(chunk.session, chunk.kind, acp.TextBlock(chunk.text)); err != nil {
			return err
		}
	}
	if err := f.update(f.active, map[string]any{"sessionUpdate": "plan", "entries": []any{}}); err != nil {
		return err
	}
	if err := f.chunk(f.active, "agent_message_chunk", map[string]string{"type": "image", "mimeType": "image/png", "data": "AA=="}); err != nil {
		return err
	}
	if err := f.update("other", map[string]string{"sessionUpdate": "tool_call_update", "toolCallId": "outside"}); err != nil {
		return err
	}
	for i, method := range []string{"fs/read_text_file", "fs/write_text_file", "terminal/create"} {
		err := f.call(70+i, method, map[string]string{"sessionId": f.active, "path": f.dir}, nil)
		var rpcErr *acp.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
			return fmt.Errorf("unexpected response to %s: %v", method, err)
		}
	}
	return nil
}

func (f *textFake) chunk(session, kind string, text any) error {
	return f.update(session, map[string]any{"sessionUpdate": kind, "content": text})
}

func (f *textFake) waitCancel(prompt string) error {
	if prompt != "cancel" {
		kind := "tool_call"
		if prompt == "tool-update" {
			kind = "tool_call_update"
		}
		if err := f.update(f.active, map[string]string{"sessionUpdate": kind, "toolCallId": "tool"}); err != nil {
			return err
		}
		if err := f.sendRequest(41, "session/request_permission", map[string]any{
			"sessionId": f.active, "toolCall": map[string]string{"toolCallId": "tool"},
			"options": []map[string]string{{"kind": "allow_once", "optionId": "allow"}, {"kind": "reject_once", "optionId": "deny"}},
		}); err != nil {
			return err
		}
	}
	gotCancel, gotPermission := false, prompt == "cancel"
	for !gotCancel || !gotPermission {
		msg, err := f.read()
		if err != nil {
			return err
		}
		switch {
		case !gotCancel && msg.Method == "session/cancel" && msg.ID == nil:
			var params struct {
				SessionID string `json:"sessionId"`
			}
			if err := json.Unmarshal(msg.Params, &params); err != nil || params.SessionID != f.active {
				return errors.New("invalid cancel notification")
			}
			gotCancel = true
		case !gotPermission && string(msg.ID) == "41" && string(msg.Result) == `{"outcome":{"outcome":"selected","optionId":"deny"}}`:
			gotPermission = true
		default:
			return errors.New("unexpected request while cancelling text turn")
		}
	}
	return f.log("cancel", f.active, prompt)
}

func (f *textFake) listSessions(msg serviceFakeMessage) error {
	var req acp.ListSessionsRequest
	if err := json.Unmarshal(msg.Params, &req); err != nil {
		return err
	}
	events, err := readTextWireEvents(os.Getenv(textFakeLog))
	if err != nil {
		return err
	}
	var privateID string
	for _, ev := range events {
		if ev.Method == "new" && ev.Value == "true" {
			privateID = ev.Session
		}
	}
	page := acp.ListSessionsResponse{}
	switch req.Cursor {
	case "":
		page.Sessions = []acp.SessionSummary{{SessionID: privateID}, {SessionID: "public-without-cwd"}}
		page.NextCursor = "next"
	case "next":
		page.Sessions = []acp.SessionSummary{{SessionID: privateID, CWD: "bad-relative-cwd"},
			{SessionID: privateID, CWD: req.CWD},
			{SessionID: "public-here", CWD: req.CWD}, {SessionID: "other-project", CWD: os.TempDir()}}
		if f.mode == "relative-public" {
			page.Sessions = append(page.Sessions, acp.SessionSummary{SessionID: "public-relative", CWD: "relative-public-cwd"})
		}
	default:
		return errors.New("invalid list cursor")
	}
	if err := f.reply(msg.ID, page); err != nil {
		return err
	}
	return f.log("list", privateID, req.Cursor)
}

func readTextWireEvents(path string) ([]textWireEvent, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var events []textWireEvent
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var ev textWireEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}
