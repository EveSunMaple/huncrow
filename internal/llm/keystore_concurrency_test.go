package llm

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func testConcurrentKeyStore(t *testing.T) {
	k, store := fakeKeyStore(t)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range 8 {
		workers.Go(func() {
			<-start
			exerciseProviderKeys(t, k, fmt.Sprintf("provider-%d", i))
		})
	}
	close(start)
	workers.Wait()
	if n := len(store.values); n != 0 {
		t.Errorf("%d keys remain after all providers were deleted", n)
	}
}

func exerciseProviderKeys(t *testing.T, k *KeyStore, provider string) {
	t.Helper()
	ctx := t.Context()
	var published string
	for _, version := range []string{"initial", "rotated"} {
		oldRef := published
		key := provider + "-" + version + "-test-key"
		ref, err := k.ReplaceKey(ctx, provider, oldRef, []byte(key), false, func(newRef string) error {
			published = newRef
			return nil
		})
		if err != nil || ref == "" || ref != published || ref == oldRef {
			t.Errorf("%s: ReplaceKey failed to publish a new reference: %v", provider, err)
			return
		}
		if got, err := k.Load(ctx, provider, ref); err != nil || got != key {
			t.Errorf("%s: Load failed to read the published key: %v", provider, err)
			return
		}
		if oldRef != "" {
			if _, err := k.Load(ctx, provider, oldRef); !errors.Is(err, ErrSecretNotFound) {
				t.Errorf("%s: loading the retired key returned %v", provider, err)
			}
		}
	}
	deleted := published
	err := k.DeleteWithCommit(ctx, provider, deleted, func() error {
		published = ""
		return nil
	})
	if err != nil || published != "" {
		t.Errorf("%s: DeleteWithCommit failed to clear the reference: %v", provider, err)
	}
	if _, err := k.Load(ctx, provider, deleted); !errors.Is(err, ErrSecretNotFound) {
		t.Errorf("%s: loading the deleted key returned %v", provider, err)
	}
}
