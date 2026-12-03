package appupdate

import "fmt"

// Failure identifies a safe update diagnostic for the application's UI.
type Failure string

const (
	ErrHTTPS       Failure = "updates need HTTPS URLs without credentials"
	ErrRedirects   Failure = "stopped after 10 redirects"
	ErrPrereleases Failure = "prerelease updates are unsupported"
	ErrTLS         Failure = "update TLS verification failed"
	ErrTimeout     Failure = "update request timed out"
	ErrNetwork     Failure = "update request failed"
	ErrStalled     Failure = "the update download stalled"
)

func (f Failure) Error() string { return string(f) }

// HTTPStatusError reports a non-200 response without the upstream reason phrase.
type HTTPStatusError int

func (e HTTPStatusError) Error() string { return fmt.Sprintf("update server returned HTTP %d", e) }

// A transport error may contain an endpoint, signed URL or server text.
// Keep the cause for error matching and show only the safe failure category.
type downloadError struct {
	failure Failure
	cause   error
}

func (e *downloadError) Error() string        { return e.failure.Error() }
func (e *downloadError) Unwrap() error        { return e.cause }
func (e *downloadError) Is(target error) bool { return target == e.failure }
