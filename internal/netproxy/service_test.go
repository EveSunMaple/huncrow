package netproxy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/settings"
)

const testPassword = "fake-test-password@:%"

func TestProxySaveTransaction(t *testing.T) {
	t.Run("conflict and failed rollback", testProxyConflictRollbackFailure)
	t.Run("rollback keeps credential referenced by invalid disk source", testProxyRollbackActiveCredential)
	t.Run("publication and rotation", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		previousKey := credentialKey(service.options.Path, saved.Config)
		draft := edit(saved)
		draft.Config.TestURL = "https://example.test/proxy-check"
		retained := saveProxy(t, service, draft)
		if retained.Config.CredentialRef != saved.Config.CredentialRef || secrets.sets != 1 || secrets.deletes != 0 || secrets.gets != 0 {
			t.Fatal("public-only change must retain the credential without accessing it")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stop := service.OnChange(func(snapshot Snapshot) {
			if snapshot.Revision > retained.Revision {
				cancel()
			}
		})
		defer stop()
		draft = edit(retained)
		draft.Password = []byte("second-fake-test-password")
		rotated, err := service.Save(ctx, draft)
		if err != nil || rotated.Revision != retained.Revision+1 || ctx.Err() != context.Canceled {
			t.Fatalf("completed save with post-commit cancellation: revision=%d err=%v", rotated.Revision, err)
		}
		if secrets.sets != 2 || secrets.deletes != 1 || len(secrets.values) != 1 || secrets.has(previousKey) {
			t.Fatal("post-commit cancellation interfered with rotation")
		}
		if got := readProxyBytes(t, path); bytes.Contains(got, []byte("fake-test-password")) {
			t.Fatal("password serialized to disk")
		}
		if got, err := rotated.state.password(t.Context()); err != nil || !bytes.Equal(got, draft.Password) {
			t.Fatal("new snapshot could not read its own credential")
		}
		_, err = retained.state.password(t.Context())
		requireProxyError(t, err, KindCredentialMissing, "")
	})

	t.Run("store denies writes", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		before := readProxyBytes(t, path)
		secrets.beforeSet = func() error { return errors.Join(errors.ErrUnsupported, errors.New(testPassword)) }
		draft := edit(saved)
		draft.Password = []byte("new-fake-test-password")
		result, err := service.Save(t.Context(), draft)
		requireProxyError(t, err, KindCredentialUnavailable, "")
		if !errors.Is(err, errors.ErrUnsupported) || strings.Contains(err.Error(), testPassword) {
			t.Fatalf("unavailable cause was not safely classified: %v", err)
		}
		if result.Revision != saved.Revision || !bytes.Equal(before, readProxyBytes(t, path)) || len(secrets.values) != 1 || secrets.deletes != 0 {
			t.Fatal("rejected credential write altered the saved configuration")
		}
	})

	t.Run("cancel while storing", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		before := readProxyBytes(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		secrets.afterSet = cancel
		draft := edit(saved)
		draft.Password = []byte("new-fake-test-password")
		result, err := service.Save(ctx, draft)
		if !errors.Is(err, context.Canceled) || result.Revision != saved.Revision ||
			!bytes.Equal(before, readProxyBytes(t, path)) || len(secrets.values) != 1 || secrets.deletes != 1 {
			t.Fatalf("canceled save must clean up its new entry and retain the old revision: %v", err)
		}
	})

	t.Run("CAS before and after storing", func(t *testing.T) {
		for _, afterSet := range []bool{false, true} {
			path, secrets, service, saved := savedProxy(t)
			source := []byte(`{"network.proxy":{"mode":"direct"}}`)
			change := func() { writeProxyBytes(t, path, source) }
			if afterSet {
				secrets.afterSet = change
			} else {
				change()
			}
			draft := edit(saved)
			draft.Password = []byte("new-fake-test-password")
			result, err := service.Save(t.Context(), draft)
			requireProxyError(t, err, KindConflict, "")
			if !errors.Is(err, fsutil.ErrDestinationChanged) || result.Revision != saved.Revision || !bytes.Equal(source, readProxyBytes(t, path)) {
				t.Fatal("conflicting save changed effective config or external edit")
			}
			if afterSet && (secrets.sets != 2 || secrets.deletes != 1) ||
				!afterSet && (secrets.sets != 1 || secrets.deletes != 0) || len(secrets.values) != 1 {
				t.Fatal("credential write/compensation did not match the CAS outcome")
			}
		}
	})

	t.Run("settings path refused after storing", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		before := readProxyBytes(t, path)
		backup := filepath.Join(t.TempDir(), "settings.json")
		writeProxyBytes(t, backup, before)
		link := filepath.Join(filepath.Dir(path), "link.json")
		if err := os.Symlink(backup, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		secrets.afterSet = func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(link, path); err != nil {
				t.Fatal(err)
			}
		}
		draft := edit(saved)
		draft.Password = []byte("new-fake-test-password")
		result, err := service.Save(t.Context(), draft)
		requireProxyError(t, err, KindSave, "")
		if result.Revision != saved.Revision || secrets.deletes != 1 || len(secrets.values) != 1 || !bytes.Equal(before, readProxyBytes(t, path)) {
			t.Fatal("unwritable settings source did not preserve effective revision or roll back the password")
		}
	})
}

func TestProxyCredentialIdentity(t *testing.T) {
	t.Run("repair invalid test URL", testProxyRepairCredential)
	t.Run("reject fallback identity from an invalid field type", testProxyRejectFallbackCredential)
	path, secrets, service, saved := savedProxy(t)
	bytesOnDisk := readProxyBytes(t, path)
	draft := edit(saved)
	draft.Config.Host = "PROXY.EXAMPLE"
	draft.Config.CredentialRef = "arbitrary-platform-key"
	result := saveProxy(t, service, draft)
	if result.Revision != saved.Revision || result.Config.CredentialRef != saved.Config.CredentialRef || secrets.sets != 1 {
		t.Fatal("same normalized identity should retain the service's reference")
	}
	for _, editIdentity := range []func(*settings.ProxyConfig){
		func(c *settings.ProxyConfig) { c.Host = "other.example" },
		func(c *settings.ProxyConfig) { c.Port++ },
		func(c *settings.ProxyConfig) { c.Username = "another-user" },
		func(c *settings.ProxyConfig) { c.Mode = settings.ProxyModeSOCKS5 },
	} {
		draft := edit(saved)
		editIdentity(&draft.Config)
		_, err := service.Save(t.Context(), draft)
		requireProxyError(t, err, KindConfig, "password")

		otherPath := filepath.Join(t.TempDir(), "settings.json")
		if err := settings.SaveProxy(otherPath, settings.Defaults().Proxy, draft.Config); err != nil {
			t.Fatal(err)
		}
		writeProxyBytes(t, path, readProxyBytes(t, otherPath))
		if err := service.Reload(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, err = service.Current().state.password(t.Context())
		requireProxyError(t, err, KindCredentialMissing, "")
		if !errors.Is(err, ErrSecretNotFound) {
			t.Fatalf("identity mismatch must have missing-secret classification: %v", err)
		}
		writeProxyBytes(t, path, bytesOnDisk)
		if err := service.Reload(t.Context()); err != nil {
			t.Fatal(err)
		}
		saved = service.Current()
	}
	otherPath := filepath.Join(t.TempDir(), "settings.json")
	writeProxyBytes(t, otherPath, bytesOnDisk)
	other := newProxy(t, otherPath, secrets)
	_, err := other.Current().state.password(t.Context())
	requireProxyError(t, err, KindCredentialMissing, "")
	if secrets.sets != 1 || secrets.deletes != 0 {
		t.Fatal("loading different identities modified the credential store")
	}

	secrets.getError = errors.Join(errors.ErrUnsupported, errors.New(testPassword))
	_, err = saved.state.password(t.Context())
	requireProxyError(t, err, KindCredentialUnavailable, "")
	if !errors.Is(err, errors.ErrUnsupported) || strings.Contains(err.Error(), testPassword) {
		t.Fatalf("read error was not safely classified: %v", err)
	}

	t.Run("validate passwords before platform calls", func(t *testing.T) {
		noStore := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
		draft := edit(noStore.Current())
		draft.Config.Mode = settings.ProxyModeHTTP
		draft.Config.Auth = true
		draft.Config.Username = "example-user"
		for _, password := range [][]byte{
			{}, []byte("contains\x00nul"), bytes.Repeat([]byte{'a'}, maxHTTPPassword+1),
		} {
			draft.Password = password
			_, err := noStore.Save(t.Context(), draft)
			requireProxyError(t, err, KindConfig, "password")
		}
		draft.Config.Mode = settings.ProxyModeSOCKS5
		draft.Password = bytes.Repeat([]byte{'a'}, maxSOCKSPassword+1)
		_, err := noStore.Save(t.Context(), draft)
		requireProxyError(t, err, KindConfig, "password")
		draft.Password = bytes.Repeat([]byte{'a'}, maxSOCKSPassword)
		_, err = noStore.Save(t.Context(), draft)
		requireProxyError(t, err, KindCredentialUnavailable, "")
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("missing platform credential store lost its classification: %v", err)
		}
	})
}

func TestProxySecretCleanup(t *testing.T) {
	t.Run("cleanup keeps credential referenced by invalid disk source", testProxyCleanupActiveCredential)
	t.Run("committed warning and retry", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		previousKey := credentialKey(service.options.Path, saved.Config)
		secrets.deleteError = errors.New(testPassword)
		draft := edit(saved)
		draft.Password = []byte("new-fake-test-password")
		updated, err := service.Save(t.Context(), draft)
		requireProxyError(t, err, KindCleanup, "")
		if strings.Contains(err.Error(), testPassword) || updated.Revision != saved.Revision+1 ||
			service.Current().Revision != updated.Revision || len(secrets.values) != 2 {
			t.Fatal("cleanup warning did not preserve the committed state")
		}
		if got := newProxy(t, path, secrets).Current().Config.CredentialRef; got != updated.Config.CredentialRef {
			t.Fatal("successful commit was not visible after restart")
		}
		if err := service.Reload(t.Context()); err != nil || secrets.deletes != 1 {
			t.Fatal("watcher echo triggered credential cleanup")
		}
		secrets.deleteError = nil
		if got := saveProxy(t, service, edit(updated)); got.Revision != updated.Revision || secrets.deletes != 2 ||
			secrets.has(previousKey) || len(secrets.values) != 1 {
			t.Fatal("explicit retry did not remove known orphan without republishing")
		}
	})

	t.Run("rollback failure retry", func(t *testing.T) {
		_, secrets, service, saved := savedProxy(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		secrets.afterSet = cancel
		secrets.deleteError = errors.New(testPassword)
		draft := edit(saved)
		draft.Password = []byte("new-fake-test-password")
		result, err := service.Save(ctx, draft)
		requireProxyError(t, err, KindRollback, "")
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), testPassword) ||
			result.Revision != saved.Revision || len(secrets.values) != 2 {
			t.Fatalf("rollback failure was not reported or affected live revision: %v", err)
		}
		secrets.deleteError = nil
		saveProxy(t, service, edit(saved))
		if len(secrets.values) != 1 || secrets.deletes != 2 {
			t.Fatal("known failed rollback was not retried")
		}
	})

	t.Run("external recovery keeps disk password", func(t *testing.T) {
		path, secrets, service, saved := savedProxy(t)
		before := readProxyBytes(t, path)
		stop := service.OnChange(func(s Snapshot) {
			if s.Revision > saved.Revision {
				writeProxyBytes(t, path, before)
			}
		})
		defer stop()
		draft := edit(saved)
		draft.Config.Mode = settings.ProxyModeDirect
		changed := saveProxy(t, service, draft)
		if changed.Config.Auth || changed.Config.Username != "" || changed.Config.CredentialRef != "" {
			t.Fatal("direct mode retained authentication")
		}
		if secrets.deletes != 0 || len(secrets.values) != 1 {
			t.Fatal("cleanup deleted a credential restored by an intervening disk edit")
		}
	})
}
