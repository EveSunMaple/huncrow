package agents

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func TestTranscriptReplayAndUserMessages(t *testing.T) {
	var tr Transcript
	size := int64(3)
	file := acp.ContentBlock{Type: "resource_link", Name: "file", Size: &size}
	image := acp.ContentBlock{Type: "image", Data: "image-data"}
	for _, update := range []acp.Update{
		acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock("old")},
		acp.UpdateMessageChunk{Role: "user", Content: image},
		acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock(" prompt")},
		acp.UpdateMessageChunk{Role: "thought", Content: acp.TextBlock("thinking")},
		acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock("first")},
		acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock(" part")},
		acp.UpdateToolCall{ToolCallID: "read", Title: "Read file"},
		acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock("second part")},
	} {
		tr.Apply(update)
	}
	tr.AddUser([]acp.ContentBlock{acp.TextBlock("new"), file, acp.TextBlock(" prompt"), image})
	tr.AddUser([]acp.ContentBlock{acp.TextBlock("another prompt")})
	size = 20
	want := []Entry{
		{Kind: EntryUser, Text: "old prompt", Blocks: []acp.ContentBlock{image}, Rev: 3},
		{Kind: EntryThought, Text: "thinking", Rev: 4},
		{Kind: EntryAgent, Text: "first part", Rev: 6},
		{Kind: EntryTool, Tool: &ToolCall{ID: "read", Title: "Read file"}, Rev: 7},
		{Kind: EntryAgent, Text: "second part", Rev: 8},
		{Kind: EntryUser, Text: "new prompt", Blocks: []acp.ContentBlock{
			{Type: "resource_link", Name: "file", Size: new(int64(3))}, image,
		}, Rev: 9},
		{Kind: EntryUser, Text: "another prompt", Rev: 10},
	}
	if tr.Rev != 10 || tr.Running || !reflect.DeepEqual(tr.Entries, want) {
		t.Fatalf("replayed entries = %#v at rev %d, running = %t; want %#v at rev 10", tr.Entries, tr.Rev, tr.Running, want)
	}
}

func TestTranscriptUserIDEContext(t *testing.T) {
	selection := Ref{Kind: RefSelection, Path: "/work/view.go", Implicit: true, StartLine: 2, EndLine: 3, Text: "two\nthree\n"}
	diff := Ref{Kind: RefDiff, Path: "/work/view.go", Text: "-two\n+second"}
	selectionTag := FormatIDEContext(selection, "/work")
	diffTag := FormatIDEContext(diff, "/work")
	want := []Ref{selection, diff}

	var local Transcript
	local.AddUser([]acp.ContentBlock{acp.TextBlock("  question\n\n"), acp.TextBlock(selectionTag), acp.TextBlock(diffTag + "\n ")})
	assertTranscriptUserContext(t, local, "question", want)

	var merged Transcript
	merged.Apply(acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock("question" + selectionTag + diffTag)})
	assertTranscriptUserContext(t, merged, "question", want)
	merged.Apply(replayFinished{})
	if merged.Rev != 1 {
		t.Fatalf("complete replay changed revision to %d", merged.Rev)
	}
	for _, role := range []string{"thought", "agent"} {
		merged.Apply(acp.UpdateMessageChunk{Role: role, Content: acp.TextBlock(selectionTag)})
		entry := merged.Entries[len(merged.Entries)-1]
		if entry.Text != selectionTag || len(entry.Context) != 0 {
			t.Fatalf("%s entry parsed IDE context: %#v", role, entry)
		}
	}

	var split Transcript
	split.Apply(acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock("question" + selectionTag[:6])})
	assertTranscriptUserContext(t, split, "question", nil)
	split.Apply(acp.UpdateSessionInfo{Title: new("History")})
	split.Apply(acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock(selectionTag[6:] + diffTag[:len(diffTag)/2])})
	assertTranscriptUserContext(t, split, "question", want[:1])
	split.Apply(acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock(diffTag[len(diffTag)/2:])})
	assertTranscriptUserContext(t, split, "question", want)
	if split.Title != "History" {
		t.Fatalf("interleaved session title = %q", split.Title)
	}
}

func TestTranscriptEndsIncompleteUserIDEContextAtNextMessage(t *testing.T) {
	const raw = "question<ide_context kind=\"file\" path=\"/work/view.go\" line=\"2\" implicit=\"true\">\nThe user is viewing"
	var tr Transcript
	tr.Apply(acp.UpdateMessageChunk{Role: "user", Content: acp.TextBlock(raw)})
	assertTranscriptUserContext(t, tr, "question", nil)
	tr.Apply(acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock("answer")})
	if len(tr.Entries) != 2 || tr.Entries[0].Text != raw || tr.Entries[0].Rev != 2 ||
		tr.Entries[1].Kind != EntryAgent || tr.Entries[1].Text != "answer" || tr.Rev != 3 {
		t.Fatalf("transcript after next message = %#v at revision %d", tr.Entries, tr.Rev)
	}

	var local Transcript
	local.AddUser([]acp.ContentBlock{acp.TextBlock(raw)})
	assertTranscriptUserContext(t, local, raw, nil)
}

func assertTranscriptUserContext(t *testing.T, tr Transcript, text string, refs []Ref) {
	t.Helper()
	if len(tr.Entries) != 1 || tr.Entries[0].Kind != EntryUser || tr.Entries[0].Text != text ||
		!reflect.DeepEqual(tr.Entries[0].Context, refs) {
		t.Fatalf("transcript = %#v; want one user entry with text %q and context %#v", tr.Entries, text, refs)
	}
}

func TestTranscriptToolCallUpdates(t *testing.T) {
	var tr Transcript
	tr.Apply(acp.UpdateToolCallUpdate{ToolCallID: "edit", Title: new("Editing")})
	oldText, line := "old text", 7
	content := []acp.ToolCallContent{{Type: "diff", OldText: &oldText, NewText: "new text"}}
	locations := []acp.ToolCallLocation{{Path: "file.go", Line: &line}}
	input := json.RawMessage(`{"file":"file.go"}`)
	tr.Apply(acp.UpdateToolCallUpdate{
		ToolCallID: "edit", Kind: new("edit"), Status: new("in_progress"),
		Content: &content, Locations: &locations, RawInput: input,
	})
	oldText, line, input[0] = "changed", 100, '!'
	want := &ToolCall{
		ID: "edit", Title: "Editing", Kind: "edit", Status: "in_progress",
		Content:   []acp.ToolCallContent{{Type: "diff", OldText: new("old text"), NewText: "new text"}},
		Locations: []acp.ToolCallLocation{{Path: "file.go", Line: new(7)}},
		RawInput:  json.RawMessage(`{"file":"file.go"}`),
	}
	if len(tr.Entries) != 1 || !reflect.DeepEqual(tr.Entries[0].Tool, want) {
		t.Fatalf("tool after partial updates = %#v; want %#v", tr.Entries, want)
	}
	tr.Apply(acp.UpdateToolCallUpdate{
		ToolCallID: "edit", Title: new(""), Status: new("completed"),
		Content: new([]acp.ToolCallContent{}), RawOutput: json.RawMessage(`null`),
	})
	want.Title, want.Status = "", "completed"
	want.Content, want.RawOutput = []acp.ToolCallContent{}, json.RawMessage(`null`)
	if got := tr.Entries[0]; got.Rev != 3 || !reflect.DeepEqual(got.Tool, want) {
		t.Fatalf("tool after clearing fields = %#v at rev %d; want %#v at rev 3", got.Tool, got.Rev, want)
	}
	tr.Apply(acp.UpdateToolCall{ToolCallID: "edit", Title: "Replacement", Status: "pending"})
	want = &ToolCall{ID: "edit", Title: "Replacement", Status: "pending"}
	if len(tr.Entries) != 1 || tr.Entries[0].Rev != 4 || !reflect.DeepEqual(tr.Entries[0].Tool, want) {
		t.Fatalf("tool after full replacement = %#v at rev %d; want %#v at rev 4", tr.Entries, tr.Rev, want)
	}
}

func TestTranscriptPermissions(t *testing.T) {
	var tr Transcript
	tr.Begin()
	tr.Begin()
	req := acp.PermissionRequest{
		ToolCall: acp.UpdateToolCallUpdate{ToolCallID: "edit", Title: new("Editing"), Status: new("pending")},
		Options:  []acp.PermissionOption{{OptionID: "once", Kind: "allow_once"}},
	}
	tr.SetPermission(EventPermission{ID: "first", Request: req})
	req.Options[0].OptionID = "changed"
	edit := tr.Entries[0].Tool
	if !tr.Running || tr.Rev != 2 || edit.Title != "Editing" || edit.Status != "pending" || edit.Permission == nil ||
		len(edit.Permission.Options) != 1 || edit.Permission.Options[0].OptionID != "once" {
		t.Fatalf("tool on permission request = %#v, transcript rev = %d, running = %t", edit, tr.Rev, tr.Running)
	}
	tr.Apply(acp.UpdateToolCall{ToolCallID: "edit", Title: "New title", Status: "in_progress"})
	if tr.Entries[0].Tool.Permission == nil || tr.Entries[0].Tool.Permission.ID != "first" {
		t.Fatal("replacing the tool cleared a pending permission")
	}
	tr.ClearPermission("missing")
	tr.ClearPermission("first")
	tr.ClearPermission("first")
	if got := tr.Entries[0]; tr.Rev != 4 || got.Rev != 4 || got.Tool.Permission != nil {
		t.Fatalf("resolved permission = %#v at rev %d; transcript rev = %d", got.Tool.Permission, got.Rev, tr.Rev)
	}
	tr.SetPermission(EventPermission{ID: "second", Request: req})
	tr.SetPermission(EventPermission{ID: "third", Request: acp.PermissionRequest{
		ToolCall: acp.UpdateToolCallUpdate{ToolCallID: "read", Status: new("pending")},
	}})
	tr.End(acp.StopCancelled, errors.New("turn interrupted"))
	tr.ClearPermission("second")
	tr.End(acp.StopEndTurn, nil)
	// The second request's tool details were merged into the existing entry.
	if tr.Running || tr.Rev != 7 || tr.Entries[0].Tool.Status != "pending" || tr.Entries[0].Tool.Title != "Editing" ||
		tr.Entries[1].Tool.Status != "pending" {
		t.Fatalf("cancelled transcript = %+v", tr)
	}
	for _, entry := range tr.Entries {
		if entry.Rev != tr.Rev || entry.Tool.Permission != nil {
			t.Fatalf("tool %q has permission %#v at rev %d; want nil at rev %d", entry.Tool.ID, entry.Tool.Permission, entry.Rev, tr.Rev)
		}
	}
}

func TestTranscriptSetOptions(t *testing.T) {
	var tr Transcript
	opts := []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: "a"}}
	tr.SetOptions(opts)
	opts[0].ID = "changed"
	if tr.Rev != 1 || len(tr.Options) != 1 || tr.Options[0].ID != "model" {
		t.Fatalf("SetOptions = %#v at rev %d", tr.Options, tr.Rev)
	}
}

func TestTranscriptSessionMetadata(t *testing.T) {
	options := []acp.ConfigOption{{ID: syntheticModeID, Category: "mode", CurrentValue: "plan"}}
	tr := Transcript{Options: options}
	tr.Apply(acp.UpdateCurrentMode{ModeID: "build"})
	if tr.Options[0].CurrentValue != "build" || options[0].CurrentValue != "plan" || tr.Rev != 1 {
		t.Fatalf("legacy mode update = %#v; original = %#v at rev %d", tr.Options, options, tr.Rev)
	}
	unknownValue := []any{map[string]any{"key": "original"}}
	native := []acp.ConfigOption{
		{ID: "mode", Category: "mode", CurrentValue: "plan",
			Options: []acp.ConfigSelectOption{{Value: "plan"}},
			Groups:  []acp.ConfigSelectGroup{{Options: []acp.ConfigSelectOption{{Value: "build"}}}}},
		{ID: "future", CurrentValue: unknownValue},
	}
	tr.Apply(acp.UpdateConfigOptions{Options: native})
	tr.Apply(acp.UpdateCurrentMode{ModeID: "unrelated"})
	native[0].Options[0].Value = "changed"
	native[0].Groups[0].Options[0].Value = "changed"
	unknownValue[0].(map[string]any)["key"] = "changed"
	if got := tr.Options[0]; got.CurrentValue != "plan" || got.Options[0].Value != "plan" || got.Groups[0].Options[0].Value != "build" || tr.Rev != 2 {
		t.Fatalf("native options = %#v at rev %d", tr.Options, tr.Rev)
	}
	if got := tr.Options[1].CurrentValue; !reflect.DeepEqual(got, []any{map[string]any{"key": "original"}}) {
		t.Fatalf("future config value = %#v", got)
	}
	tr.Apply(acp.UpdatePlan{Entries: []acp.PlanEntry{{Content: "Initial"}}})
	tr.Apply(acp.UpdatePlan{Entries: []acp.PlanEntry{{Content: "Replacement"}}})
	tr.Apply(acp.UpdateAvailableCommands{Commands: []acp.Command{{Name: "old"}}})
	tr.Apply(acp.UpdateAvailableCommands{Commands: []acp.Command{{Name: "new"}}})
	tr.Apply(acp.UpdateSessionInfo{Title: new("A chat"), HasTitle: true})
	tr.Apply(acp.UpdateSessionInfo{UpdatedAt: new("now"), HasUpdatedAt: true})
	if tr.Title != "A chat" || tr.Rev != 7 {
		t.Fatalf("timestamp update changed title to %q at rev %d", tr.Title, tr.Rev)
	}
	tr.Apply(acp.UpdateSessionInfo{HasTitle: true})
	cost := acp.UsageCost{Amount: 0.25, Currency: "USD"}
	tr.Apply(acp.UpdateUsage{Used: 3, Size: 100, Cost: &cost})
	cost.Amount = 1
	tr.Apply(acp.UpdateUnknown{Kind: "future"})
	if tr.Title != "" || tr.Rev != 9 || tr.Usage == nil || tr.Usage.Used != 3 || tr.Usage.Size != 100 ||
		tr.Usage.Cost == nil || tr.Usage.Cost.Amount != 0.25 {
		t.Fatalf("session metadata = %+v, usage = %+v", tr, tr.Usage)
	}
	if !reflect.DeepEqual(tr.Plan, []acp.PlanEntry{{Content: "Replacement"}}) || !reflect.DeepEqual(tr.Commands, []acp.Command{{Name: "new"}}) {
		t.Fatalf("plan = %#v, commands = %#v", tr.Plan, tr.Commands)
	}
}
