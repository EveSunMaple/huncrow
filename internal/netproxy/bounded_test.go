package netproxy

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestBoundedCallCanceledWorkerReleasesSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		slots := make(chan struct{}, 1)
		release := make(chan struct{})
		returned := make(chan error, 1)
		go func() {
			_, err := boundedCall(ctx, slots, func(context.Context) (int, error) {
				<-release
				return 1, nil
			})
			returned <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-returned:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled call returned %v", err)
			}
		default:
			t.Error("canceled caller waited for its worker")
		}
		if len(slots) != 1 {
			t.Error("cancellation released the slot before the worker returned")
		}
		close(release)
		synctest.Wait()
		if len(slots) != 0 {
			t.Error("worker did not release its slot after returning")
		}
	})
}
