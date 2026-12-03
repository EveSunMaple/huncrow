package agents

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/Licoy/huncrow/internal/acp"
)

// Transcript accumulates a conversation for display. Use it from a single
// goroutine and treat its exported fields as read-only after initialization.
type Transcript struct {
	Entries  []Entry
	Plan     []acp.PlanEntry
	Commands []acp.Command
	Options  []acp.ConfigOption
	Title    string
	Usage    *acp.UpdateUsage
	Running  bool
	Rev      uint64

	replayUserText *string // original text for the current replayed user entry
}

// EntryKind identifies the source of a transcript entry.
type EntryKind int

const (
	EntryUser EntryKind = iota
	EntryAgent
	EntryThought
	EntryTool
)

// Entry is part of a Transcript and must be used on its goroutine. Rev records
// the transcript revision at which this entry last changed.
type Entry struct {
	Kind   EntryKind
	Text   string
	Blocks []acp.ContentBlock
	Tool   *ToolCall
	Rev    uint64
	// Context lists the IDE context tags parsed from a user entry, in order.
	Context []Ref
}

// ToolCall is the latest state of a tool. Use it on the Transcript's goroutine.
type ToolCall struct {
	ID, Title, Kind, Status string
	Content                 []acp.ToolCallContent
	Locations               []acp.ToolCallLocation
	RawInput, RawOutput     json.RawMessage
	Permission              *PendingPermission
}

// PendingPermission is attached to a ToolCall until a decision or cancellation.
// Use it on the Transcript's goroutine.
type PendingPermission struct {
	ID      PermissionID
	Options []acp.PermissionOption
}

// AddUser adds one locally composed user message.
func (t *Transcript) AddUser(blocks []acp.ContentBlock) {
	if len(blocks) == 0 {
		return
	}
	t.finishUserReplay()
	entry := Entry{Kind: EntryUser}
	for _, block := range blocks {
		entry.appendBlock(block)
	}
	entry.Text, entry.Context = parseIDEContext(entry.Text, true)
	t.revise(&entry)
	t.Entries = append(t.Entries, entry)
}

// Apply incorporates a live or replayed session update.
func (t *Transcript) Apply(update acp.Update) {
	switch u := update.(type) {
	case acp.UpdateMessageChunk:
		t.applyChunk(u)
		return
	case replayFinished:
		t.finishUserReplay()
		return
	case acp.UpdateToolCall:
		t.replaceTool(u)
		return
	case acp.UpdateToolCallUpdate:
		entry, _ := t.toolEntry(u.ToolCallID)
		*entry.Tool = updatedTool(*entry.Tool, u)
		t.revise(entry)
		return
	case acp.UpdatePlan:
		t.Plan = slices.Clone(u.Entries)
	case acp.UpdateAvailableCommands:
		t.Commands = slices.Clone(u.Commands)
	case acp.UpdateConfigOptions:
		t.Options = cloneOptions(u.Options)
	case acp.UpdateCurrentMode:
		options, changed := setSyntheticOptionCurrent(t.Options, syntheticModeID, u.ModeID)
		if !changed {
			return
		}
		t.Options = options
	case acp.UpdateSessionInfo:
		if !t.updateTitle(u) {
			return
		}
	case acp.UpdateUsage:
		u.Cost = clonePtr(u.Cost)
		t.Usage = &u
	default:
		return
	}
	t.Rev++
}

func (t *Transcript) applyChunk(u acp.UpdateMessageChunk) {
	var kind EntryKind
	switch u.Role {
	case "user":
		t.applyUserChunk(u.Content)
		return
	case "agent":
		kind = EntryAgent
	case "thought":
		kind = EntryThought
	default:
		return
	}
	t.finishUserReplay()
	if n := len(t.Entries); n == 0 || t.Entries[n-1].Kind != kind {
		t.Entries = append(t.Entries, Entry{Kind: kind})
	}
	entry := &t.Entries[len(t.Entries)-1]
	entry.appendBlock(u.Content)
	t.revise(entry)
}

func (t *Transcript) applyUserChunk(block acp.ContentBlock) {
	if t.replayUserText == nil {
		t.replayUserText = new(string)
		t.Entries = append(t.Entries, Entry{Kind: EntryUser})
	}
	entry := &t.Entries[len(t.Entries)-1]
	if block.Type == "text" {
		*t.replayUserText += block.Text
		entry.Text, entry.Context = parseIDEContext(*t.replayUserText, false)
	} else {
		entry.appendBlock(block)
	}
	t.revise(entry)
}

func (t *Transcript) finishUserReplay() {
	if t.replayUserText == nil {
		return
	}
	entry := &t.Entries[len(t.Entries)-1]
	text, refs := parseIDEContext(*t.replayUserText, true)
	t.replayUserText = nil
	if text != entry.Text || !slices.Equal(refs, entry.Context) {
		entry.Text, entry.Context = text, refs
		t.revise(entry)
	}
}

func (e *Entry) appendBlock(block acp.ContentBlock) {
	if block.Type == "text" {
		e.Text += block.Text
	} else {
		e.Blocks = append(e.Blocks, cloneBlock(block))
	}
}

func (t *Transcript) updateTitle(u acp.UpdateSessionInfo) bool {
	if !u.HasTitle && u.Title == nil {
		return false
	}
	var title string
	if u.Title != nil {
		title = *u.Title
	}
	if t.Title == title {
		return false
	}
	t.Title = title
	return true
}

func (t *Transcript) revise(entry *Entry) {
	t.Rev++
	entry.Rev = t.Rev
}

func (t *Transcript) toolEntry(id string) (entry *Entry, created bool) {
	for i := len(t.Entries) - 1; i >= 0; i-- {
		entry := &t.Entries[i]
		if entry.Tool != nil && entry.Tool.ID == id {
			return entry, false
		}
	}
	t.finishUserReplay()
	t.Entries = append(t.Entries, Entry{Kind: EntryTool, Tool: &ToolCall{ID: id}})
	return &t.Entries[len(t.Entries)-1], true
}

func (t *Transcript) replaceTool(u acp.UpdateToolCall) {
	entry, _ := t.toolEntry(u.ToolCallID)
	entry.Tool = &ToolCall{
		ID: u.ToolCallID, Title: u.Title, Kind: u.Kind, Status: u.Status,
		Content: cloneToolContent(u.Content), Locations: cloneLocations(u.Locations),
		RawInput: bytes.Clone(u.RawInput), RawOutput: bytes.Clone(u.RawOutput),
		Permission: entry.Tool.Permission,
	}
	t.revise(entry)
}

func updatedTool(tool ToolCall, u acp.UpdateToolCallUpdate) ToolCall {
	if u.Title != nil {
		tool.Title = *u.Title
	}
	if u.Kind != nil {
		tool.Kind = *u.Kind
	}
	if u.Status != nil {
		tool.Status = *u.Status
	}
	if u.Content != nil {
		tool.Content = cloneToolContent(*u.Content)
	}
	if u.Locations != nil {
		tool.Locations = cloneLocations(*u.Locations)
	}
	if u.RawInput != nil {
		tool.RawInput = bytes.Clone(u.RawInput)
	}
	if u.RawOutput != nil {
		tool.RawOutput = bytes.Clone(u.RawOutput)
	}
	return tool
}

// SetPermission attaches a pending decision to the corresponding tool entry.
// The request's tool call is an update: fields it carries are merged into the
// entry, creating it when no update has arrived yet.
func (t *Transcript) SetPermission(ev EventPermission) {
	u := ev.Request.ToolCall
	entry, _ := t.toolEntry(u.ToolCallID)
	*entry.Tool = updatedTool(*entry.Tool, u)
	entry.Tool.Permission = &PendingPermission{ID: ev.ID, Options: slices.Clone(ev.Request.Options)}
	t.revise(entry)
}

// ClearPermission removes the indicated pending decision, if it is still open.
func (t *Transcript) ClearPermission(id PermissionID) {
	for i := range t.Entries {
		entry := &t.Entries[i]
		if entry.Tool != nil && entry.Tool.Permission != nil && entry.Tool.Permission.ID == id {
			entry.Tool.Permission = nil
			t.revise(entry)
			return
		}
	}
}

// SetOptions replaces the session options, e.g. with the list returned by
// Service.SetOption.
func (t *Transcript) SetOptions(opts []acp.ConfigOption) {
	t.Options = slices.Clone(opts)
	t.Rev++
}

// Begin marks the start of a prompt turn.
func (t *Transcript) Begin() {
	if !t.Running {
		t.Running = true
		t.Rev++
	}
}

// End finishes a prompt and clears pending permissions. Tool statuses remain
// as reported by the agent, even when the turn fails or is cancelled.
func (t *Transcript) End(_ acp.StopReason, _ error) {
	t.finishUserReplay()
	changed := t.Running
	t.Running = false
	for i := range t.Entries {
		entry := &t.Entries[i]
		if entry.Tool != nil && entry.Tool.Permission != nil {
			entry.Tool.Permission = nil
			entry.Rev = t.Rev + 1
			changed = true
		}
	}
	if changed {
		t.Rev++
	}
}
