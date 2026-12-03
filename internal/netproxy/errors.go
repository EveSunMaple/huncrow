package netproxy

import (
	"context"
	"errors"
	"io/fs"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/settings"
)

const (
	KindConfig                = "config"
	KindConflict              = "conflict"
	KindCredentialUnavailable = "credential_unavailable"
	KindCredentialMissing     = "credential_missing"
	KindSave                  = "save"
	KindRollback              = "rollback"
	KindCommitWarning         = "commit_warning"
	KindCleanup               = "cleanup"
)

// Error carries safe categories for display and standard error matching.
// Use it on one goroutine at a time when editing its fields.
type Error struct {
	Kind       string
	Field      string
	StatusCode int
	cause      error
	detail     string
}

func (e *Error) Error() string {
	message := "proxy: " + e.Kind
	if e.Field != "" {
		message += " (" + e.Field + ")"
	}
	if e.detail != "" {
		message += ": " + e.detail
	}
	return message
}

func (e *Error) Unwrap() error { return e.cause }

type rollbackFailure struct {
	primary  error
	rollback *Error
}

func (e *rollbackFailure) Error() string { return e.primary.Error() + "\n" + e.rollback.Error() }

func (e *rollbackFailure) Unwrap() []error { return []error{e.primary, e.rollback} }

// RollbackError returns the separate rollback diagnostic from a failed Save,
// or nil if the save error contains no failed rollback.
func RollbackError(err error) *Error {
	var failure *rollbackFailure
	if errors.As(err, &failure) {
		return failure.rollback
	}
	return nil
}

func newError(kind, field string, err error) *Error {
	return &Error{Kind: kind, Field: field, cause: safeCause(err)}
}

func safeCause(err error) error {
	for _, known := range []error{
		context.Canceled, context.DeadlineExceeded, errors.ErrUnsupported, ErrSecretNotFound,
		fsutil.ErrDestinationChanged, settings.ErrProxyCommitted,
		fs.ErrPermission, fs.ErrNotExist, fs.ErrExist, fs.ErrInvalid,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	return nil
}

func configError(err error) *Error {
	if err == nil {
		return nil
	}
	var field *settings.ProxyFieldError
	if errors.As(err, &field) {
		return newError(KindConfig, field.Field, nil)
	}
	return newError(KindConfig, "", err)
}

func saveError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, fsutil.ErrDestinationChanged):
		return newError(KindConflict, "", err)
	}
	return newError(KindSave, "", err)
}

func settingsFileError(kind string, err error) *Error {
	result := newError(kind, "", err)
	result.detail = "settings file is unreadable or malformed"
	return result
}
