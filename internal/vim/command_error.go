package vim

import "fmt"

// CommandError reports a localized message for a rejected or failed command.
// It can be shared across goroutines for read-only use, including Message.Args.
type CommandError struct {
	Message
	cause error
}

func (e *CommandError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %v", e.Code, e.cause)
	}
	if len(e.Args) != 0 {
		return fmt.Sprintf("%s: %q", e.Code, e.Args)
	}
	return string(e.Code)
}

func (e *CommandError) Unwrap() error { return e.cause }

func commandError(code MessageCode, args ...string) *CommandError {
	return &CommandError{Message: Message{Code: code, Args: args, Severity: SeverityError}}
}
