package workspace

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWatchRequiresAdapter(t *testing.T) {
	w, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Watch(t.Context(), func([]Change) {}); err == nil {
		t.Fatal("Watch accepted a nil adapter")
	}
}

func TestWatchCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		workers := make(chan *fakeWatcher, 2)
		w, err := Open(t.TempDir(), Options{Watcher: func(_ context.Context, _ string, opts WatchOptions) (Watcher, error) {
			if opts.Recursive {
				return nil, ErrWatchLimit
			}
			handle := newFakeWatcher()
			workers <- handle
			return handle, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		batches := make(chan []Change, 2)
		w.WatchDirs([]string{"one", "two"})
		if err := w.Watch(ctx, func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		assertWatchBatch(t, <-batches, []Change{{Op: Degraded}})
		handles := []*fakeWatcher{<-workers, <-workers}
		cancel()
		for _, handle := range handles {
			<-handle.closed
		}
		synctest.Wait()
		if len(batches) != 0 {
			t.Fatal("received a callback after context cancellation")
		}
	})
}

func TestWatchCloseFromCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handle := newFakeWatcher()
		closeErr := errors.New("adapter close failed")
		handle.closeErr = closeErr
		w, err := Open(t.TempDir(), Options{Watcher: func(context.Context, string, WatchOptions) (Watcher, error) {
			return handle, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		if err := w.Watch(t.Context(), func([]Change) {
			w.WatchDirs([]string{"."})
			closed <- w.Close()
		}); err != nil {
			t.Fatal(err)
		}
		handle.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "file"}}}
		if err := <-closed; !errors.Is(err, closeErr) {
			t.Fatalf("Close from callback = %v, want %v", err, closeErr)
		}
		<-handle.closed
		if err := w.Close(); !errors.Is(err, closeErr) {
			t.Fatalf("second Close = %v, want %v", err, closeErr)
		}
		if err := w.Watch(t.Context(), func([]Change) {}); err == nil {
			t.Fatal("Watch started after Close")
		}
	})
}

func TestWatchCloseDuringCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, opens := openRecordingWorkspace(t, nil)
		defer w.Close()
		called, release := make(chan []Change, 2), make(chan struct{})
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		if err := w.Watch(t.Context(), func(batch []Change) {
			called <- batch
			<-release
		}); err != nil {
			t.Fatal(err)
		}
		handle := (<-opens).watcher
		handle.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "first"}}}
		assertWatchBatch(t, <-called, []Change{{Op: Created, Path: filepath.Join(w.Root(), "first")}})
		handle.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "queued"}}}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		<-handle.closed
		close(release)
		synctest.Wait()
		if len(called) != 0 {
			t.Fatal("queued events reached the callback after Close")
		}
	})
}

func TestWatchConcurrentLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, opens := openRecordingWorkspace(t, nil)
		defer w.Close()
		var starts atomic.Int32
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				if err := w.Watch(t.Context(), func([]Change) {}); err == nil {
					starts.Add(1)
				}
			})
			wg.Go(func() {
				w.WatchDirs([]string{"one", "two", "../outside"})
			})
		}
		wg.Wait()
		if got := starts.Load(); got != 1 {
			t.Fatalf("%d concurrent calls started a subscription, want 1", got)
		}
		opened := <-opens
		for range 12 {
			wg.Go(func() {
				if err := w.Close(); err != nil {
					t.Error(err)
				}
			})
			wg.Go(func() { w.WatchDirs([]string{"."}) })
		}
		wg.Wait()
		<-opened.watcher.closed
	})
}

func TestWatchRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type attempt struct {
			at     time.Time
			handle *fakeWatcher
		}
		attempts := make(chan attempt, 8)
		temporary := errors.New("temporary watch failure")
		calls := 0
		w, err := Open(t.TempDir(), Options{Watcher: func(_ context.Context, _ string, _ WatchOptions) (Watcher, error) {
			calls++
			if calls%2 != 0 {
				attempts <- attempt{at: time.Now()}
				return nil, temporary
			}
			watcher := newFakeWatcher()
			attempts <- attempt{at: time.Now(), handle: watcher}
			return watcher, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		batches := make(chan []Change, 1)
		start := time.Now()
		if err := w.Watch(t.Context(), func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		for _, seconds := range []time.Duration{0, 1, 3, 7} {
			opened := <-attempts
			if got, want := opened.at.Sub(start), seconds*time.Second; got != want {
				t.Fatalf("attempt started at %v, want %v", got, want)
			}
			if opened.handle != nil {
				opened.handle.replies <- watchReply{err: temporary}
				<-opened.handle.closed
			}
		}
		assertWatchBatch(t, <-batches, []Change{{Op: Hint, Path: w.Root(), IsDir: true}})
		synctest.Wait()
		if len(attempts) != 0 || calls != 4 {
			t.Fatalf("retry count = %d, want three retries after the first attempt", calls-1)
		}
	})
}

func TestWatchFallsBackToRecursiveHints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opens := make(chan fakeWatchOpen, 4)
		first := true
		w, err := Open(t.TempDir(), Options{
			Exclude: []string{"build/**"},
			Watcher: func(_ context.Context, dir string, options WatchOptions) (Watcher, error) {
				opened := fakeWatchOpen{dir: dir, options: options}
				if first {
					first = false
					opens <- opened
					return nil, ErrWatchLimit
				}
				opened.watcher = newFakeWatcher()
				opens <- opened
				return opened.watcher, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		w.WatchDirs([]string{"expanded"})
		batches := make(chan []Change, 4)
		if err := w.Watch(t.Context(), func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		root := w.Root()
		snapshot := <-opens
		if snapshot.dir != root || !snapshot.options.Recursive || snapshot.options.HintsOnly {
			t.Fatalf("unexpected snapshot watch: %+v", snapshot)
		}
		hints := <-opens
		if hints.dir != root || !hints.options.Recursive || !hints.options.HintsOnly ||
			!hints.options.Ignore("build", true) || hints.options.Ignore("src/pkg", true) {
			t.Fatalf("unexpected hints watch or exclusions: %+v", hints)
		}
		hints.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Hint, Path: "src/pkg"},
			{Op: Hint, Path: "build"},
		}}
		assertWatchBatch(t, <-batches, []Change{{Op: Hint, Path: filepath.Join(root, "src", "pkg"), IsDir: true}})
		synctest.Wait()
		if len(batches) > 0 || len(opens) > 0 {
			t.Fatal("recursive hints emitted extra batches or subscribed to expanded directories")
		}

		start := time.Now()
		hints.watcher.replies <- watchReply{err: errors.New("temporary watch failure")}
		retried := <-opens
		if time.Since(start) != time.Second || retried.dir != root ||
			!retried.options.Recursive || !retried.options.HintsOnly {
			t.Fatalf("watch retried at %v with %+v", time.Since(start), retried)
		}
		retried.watcher.replies <- watchReply{events: []WatchEvent{{Op: Removed, Path: ".", IsDir: true}}, err: io.EOF}
		assertWatchBatch(t, <-batches, []Change{{Op: Hint, Path: root, IsDir: true}})
	})
}

func TestWatchCancelRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := make(chan time.Time, 4)
		w, err := Open(t.TempDir(), Options{Watcher: func(context.Context, string, WatchOptions) (Watcher, error) {
			attempts <- time.Now()
			return nil, errors.New("temporary watch failure")
		}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		defer w.Close()
		if err := w.Watch(ctx, func(batch []Change) {
			t.Errorf("unexpected callback: %+v", batch)
		}); err != nil {
			t.Fatal(err)
		}
		first := <-attempts
		synctest.Wait()
		cancel()
		synctest.Wait()
		if got := time.Since(first); got != 0 || len(attempts) != 0 {
			t.Fatalf("cancellation left the retry running at %v", got)
		}
	})
}
