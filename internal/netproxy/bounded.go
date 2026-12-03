package netproxy

import "context"

// A canceled caller returns immediately. Keep each slot occupied until its
// callback finishes so blocked platform APIs cannot accumulate unbounded work.
const platformCallLimit = 4

var (
	environmentCalls = make(chan struct{}, platformCallLimit)
	systemProxyCalls = make(chan struct{}, platformCallLimit)
	credentialCalls  = make(chan struct{}, platformCallLimit)
)

func boundedCall[T any](ctx context.Context, slots chan struct{}, call func(context.Context) (T, error)) (T, error) {
	var zero T
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case slots <- struct{}{}:
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-slots }()
		if ctx.Err() != nil {
			return
		}
		value, err := call(ctx)
		done <- result{value, err}
	}()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case result := <-done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return result.value, result.err
	}
}

// operationLookup remembers the first success for this client, allowing any
// request waiting for the lookup to leave independently on cancellation.
func operationLookup[T any](load func(context.Context) (T, error)) func(context.Context) (T, error) {
	gate := make(chan struct{}, 1)
	var value T
	var ready bool
	return func(ctx context.Context) (T, error) {
		var zero T
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case gate <- struct{}{}:
		}
		defer func() { <-gate }()
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if ready {
			return value, nil
		}
		result, err := load(ctx)
		if err == nil {
			value, ready = result, true
		}
		return result, err
	}
}
