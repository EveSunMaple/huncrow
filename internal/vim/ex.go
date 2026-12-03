package vim

import "strings"

// Action is an application intent from a complete Ex command.
type Action uint8

const (
	ActionNone Action = iota
	Save
	Close
	SaveAndClose
	Redo
)

// ParseEx accepts the entire submitted text after the colon. A blank command
// has no action, and an invalid command never yields a partial action.
func ParseEx(text string) (Action, error) {
	command := strings.TrimSpace(text)
	switch command {
	case "":
		return ActionNone, nil
	case "w":
		return Save, nil
	case "q":
		return Close, nil
	case "wq":
		return SaveAndClose, nil
	case "redo":
		return Redo, nil
	default:
		return ActionNone, commandError(UnknownCommand, command)
	}
}
