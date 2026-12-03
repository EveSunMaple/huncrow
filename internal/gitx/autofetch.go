package gitx

import (
	"context"
	"sync"
	"time"
)

// AutoFetcher periodically runs a fetch callback while enabled. Construct it
// with NewAutoFetcher. Its methods are safe for concurrent use.
type AutoFetcher struct {
	interval time.Duration
	fetch    func(context.Context) error
	wake     chan struct{}

	mu          sync.Mutex
	enabled     bool
	closed      bool
	pauses      int
	due         time.Time
	done        chan struct{} // Non-nil while the worker owns the timer.
	cancelFetch context.CancelFunc
	lastTime    time.Time
	lastErr     error
}

// NewAutoFetcher creates a disabled AutoFetcher. Interval must be positive
// and fetch must be non-nil. In production, fetch calls Repo.FetchUpstream.
// Fetch must return after its context is canceled and must not call Close.
func NewAutoFetcher(interval time.Duration, fetch func(ctx context.Context) error) *AutoFetcher {
	if interval <= 0 {
		panic("gitx: autofetch interval must be positive")
	}
	if fetch == nil {
		panic("gitx: autofetch callback must be non-nil")
	}
	return &AutoFetcher{interval: interval, fetch: fetch, wake: make(chan struct{}, 1)}
}

// SetEnabled starts or stops fetching. On enabling, the first fetch is due
// after one interval, or immediately if the previous fetch finished at least
// one interval ago. Disabling cancels an in-progress fetch.
func (a *AutoFetcher) SetEnabled(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.enabled == on {
		return
	}
	if !on {
		a.stopLocked()
		return
	}
	a.enabled = true
	now := time.Now()
	a.due = now.Add(a.interval)
	if !a.lastTime.IsZero() && !now.Before(a.lastTime.Add(a.interval)) {
		a.due = now
	}
	if a.done == nil {
		a.done = make(chan struct{})
		go a.run()
	}
	a.wakeWorker()
}

// Pause defers scheduled fetches without interrupting an in-progress fetch.
// Each call must be matched by a Resume.
func (a *AutoFetcher) Pause() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.pauses++
		a.wakeWorker()
	}
}

// Resume releases a pause. When the last pause ends, an overdue fetch is due
// immediately.
func (a *AutoFetcher) Resume() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed && a.pauses > 0 {
		a.pauses--
		a.wakeWorker()
	}
}

// Last reports the completion time and error of the last fetch. The time is
// zero until a fetch completes.
func (a *AutoFetcher) Last() (time.Time, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastTime, a.lastErr
}

// Close cancels an in-progress fetch and waits for the worker to exit.
func (a *AutoFetcher) Close() {
	a.mu.Lock()
	a.closed = true
	a.stopLocked()
	done := a.done
	a.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (a *AutoFetcher) stopLocked() {
	a.enabled = false
	if a.cancelFetch != nil {
		a.cancelFetch()
	}
	a.wakeWorker()
}

func (a *AutoFetcher) wakeWorker() {
	select {
	case a.wake <- struct{}{}:
	default:
		// The worker will check the current state when it consumes the signal.
	}
}

func (a *AutoFetcher) run() {
	timer := time.NewTimer(a.interval)
	timer.Stop()
	for {
		a.mu.Lock()
		if !a.enabled {
			close(a.done)
			a.done = nil
			a.mu.Unlock()
			return
		}
		if a.pauses > 0 {
			a.mu.Unlock()
			<-a.wake
			continue
		}
		if delay := time.Until(a.due); delay > 0 {
			a.mu.Unlock()
			timer.Reset(delay)
			select {
			case <-timer.C:
			case <-a.wake:
			}
			timer.Stop()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		a.cancelFetch = cancel
		a.mu.Unlock()

		err := a.fetch(ctx)
		cancel()

		a.mu.Lock()
		a.cancelFetch = nil
		a.lastTime, a.lastErr = time.Now(), err
		a.due = a.lastTime.Add(a.interval)
		a.mu.Unlock()
	}
}
