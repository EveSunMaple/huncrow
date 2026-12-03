package netproxy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxySaveRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	service := newProxy(t, path, nil)
	initial := service.Current()
	initial.Config.NoProxy[0] = "mutated-copy"
	if service.Current().Config.NoProxy[0] != "localhost" || initial.state.config.NoProxy[0] != "localhost" {
		t.Fatal("display copy altered live or operational config")
	}
	firstEntered := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var received []uint64
	stop := service.OnChange(func(value Snapshot) {
		received = append(received, value.Revision)
		value.Config.NoProxy[0] = "observer-specific"
		if value.Revision == initial.Revision+1 {
			close(firstEntered)
			<-release
		}
	})
	defer stop()

	var canceledReceived []uint64
	stopCanceled := service.OnChange(func(value Snapshot) {
		canceledReceived = append(canceledReceived, value.Revision)
	})
	defer stopCanceled()
	result := make(chan error, 1)
	go func() {
		draft := edit(service.Current())
		draft.Config.Mode = settings.ProxyModeDirect
		_, err := service.Save(t.Context(), draft)
		result <- err
	}()
	select {
	case <-firstEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("revision callback did not run")
	}
	second := make(chan error, 1)
	go func() {
		draft := edit(service.Current())
		draft.Config.TestURL = "https://example.test"
		_, err := service.Save(t.Context(), draft)
		second <- err
	}()
	waitSave(t, second)
	stopCanceled()
	close(release)
	waitSave(t, result)
	if !slices.Equal(received, []uint64{initial.Revision, initial.Revision + 1, initial.Revision + 2}) {
		t.Fatalf("callbacks should receive every revision in order: %v", received)
	}
	if !slices.Equal(canceledReceived, []uint64{initial.Revision}) {
		t.Fatalf("removed subscriber received a queued revision: %v", canceledReceived)
	}
	if service.Current().Config.NoProxy[0] != "localhost" {
		t.Fatal("callback changed another snapshot's display data")
	}
	_, err := service.Save(t.Context(), edit(initial))
	requireProxyError(t, err, KindConflict, "")
}

func TestProxyReload(t *testing.T) {
	t.Run("prepare a new data directory", testProxyNewDataDirectory)
	t.Run("cold invalid reload publishes editable source", testProxyReloadColdInvalidEdit)
	t.Run("runtime deduplication and invalid edits", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		legacy := []byte(`{"unrelated": true}`)
		writeProxyBytes(t, path, legacy)
		secrets := newMemorySecrets()
		service := newProxy(t, path, secrets)
		initial := service.Current()
		if initial.Config.Mode != settings.ProxyModeSystem || initial.Config.Terminal ||
			initial.Config.TestURL != "https://github.com" || !bytes.Equal(legacy, readProxyBytes(t, path)) {
			t.Fatal("reading legacy config should preserve file and use proxy defaults")
		}
		var received []uint64
		stop := service.OnChange(func(value Snapshot) {
			received = append(received, value.Revision)
		})
		defer stop()
		for _, source := range []string{
			`{"network.proxy":{"mode":"direct"}}`,
			`{"network.proxy":{"mode":" DIRECT ", /* unknown */ "future": 5}}`,
		} {
			writeProxyBytes(t, path, []byte(source))
			if err := service.Reload(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(received, []uint64{initial.Revision, initial.Revision + 1}) {
			t.Fatalf("equivalent reload published a new revision: %v", received)
		}
		for _, source := range []string{
			`{"network.proxy":{"mode":"http","port":70000}}`,
			`{"network.proxy":`,
		} {
			writeProxyBytes(t, path, []byte(source))
			var err *Error
			if got := service.Reload(t.Context()); !errors.As(got, &err) || err.Kind != KindConfig {
				t.Fatalf("invalid external reload did not report configuration error: %v", got)
			}
			if now := service.Current(); now.Config.Mode != settings.ProxyModeDirect || now.Revision != initial.Revision+1 ||
				now.state.invalid != nil || string(readProxyBytes(t, path)) != source {
				t.Fatal("invalid reload affected the last live revision or the disk source")
			}
		}
		writeProxyBytes(t, path, []byte(`{"network.proxy":{"mode":"system"}}`))
		if err := service.Reload(t.Context()); err != nil || service.Current().Revision != initial.Revision+2 ||
			secrets.gets != 0 || secrets.sets != 0 || secrets.deletes != 0 {
			t.Fatalf("proxy recovery or secret-lazy reload failed: %v", err)
		}
	})

	t.Run("cold invalid object", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		invalid := []byte(`{"network.proxy":{"mode":"http","port":70000}}`)
		writeProxyBytes(t, path, invalid)
		service, err := New(Options{Path: path})
		requireProxyError(t, err, KindConfig, "port")
		var diagnostic *Error
		if errors.As(err, &diagnostic) {
			diagnostic.Field = "mutated-error"
		}
		initial := service.Current()
		_, err = initial.state.password(t.Context())
		requireProxyError(t, err, KindConfig, "port")
		draft := edit(initial)
		draft.Config.Port = 8080

		newSource := []byte(`{"network.proxy":{"mode":"http","port":70001}}`)
		writeProxyBytes(t, path, newSource)
		_, err = service.Save(t.Context(), draft)
		requireProxyError(t, err, KindConflict, "")
		if !bytes.Equal(readProxyBytes(t, path), newSource) {
			t.Fatal("stale cold repair rewrote the invalid source")
		}
		writeProxyBytes(t, path, invalid)
		repaired := saveProxy(t, service, draft)
		if repaired.state.invalid != nil || repaired.Revision != initial.Revision+1 || repaired.Config.Port != 8080 {
			t.Fatal("cold invalid config could not be repaired")
		}
	})

	t.Run("cold malformed JSONC", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		malformed := []byte(`{"network.proxy":`)
		writeProxyBytes(t, path, malformed)
		service, err := New(Options{Path: path})
		requireProxyError(t, err, KindConfig, "")
		initial := service.Current()
		_, err = service.Save(t.Context(), edit(initial))
		requireProxyError(t, err, KindSave, "")
		if !bytes.Equal(malformed, readProxyBytes(t, path)) {
			t.Fatal("save replaced malformed JSONC")
		}
		writeProxyBytes(t, path, []byte(`{}`))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := service.Reload(ctx); !errors.Is(err, context.Canceled) || service.Current().Revision != initial.Revision {
			t.Fatalf("canceled reload published state: %v", err)
		}
		if err := service.Reload(t.Context()); err != nil || service.Current().state.invalid != nil ||
			service.Current().Revision != initial.Revision+1 {
			t.Fatalf("reload did not recover after repairing JSONC: %v", err)
		}
	})
}

type memorySecrets struct {
	mu                    sync.Mutex
	values                map[string][]byte
	gets, sets, deletes   int
	beforeSet             func() error
	afterSet              func()
	getError, deleteError error
}

func newMemorySecrets() *memorySecrets {
	return &memorySecrets{values: make(map[string][]byte)}
}

func (m *memorySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gets++
	if m.getError != nil {
		return nil, m.getError
	}
	value, ok := m.values[key]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return slices.Clone(value), nil
}

func (m *memorySecrets) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sets++
	if m.beforeSet != nil {
		if err := m.beforeSet(); err != nil {
			return err
		}
	}
	m.values[key] = slices.Clone(value)
	if m.afterSet != nil {
		m.afterSet()
	}
	return nil
}

func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletes++
	if m.deleteError != nil {
		return m.deleteError
	}
	delete(m.values, key)
	return nil
}

func (m *memorySecrets) has(key string) bool {
	_, ok := m.values[key]
	return ok
}

func savedProxy(t *testing.T) (string, *memorySecrets, *Service, Snapshot) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	secrets := newMemorySecrets()
	service := newProxy(t, path, secrets)
	draft := edit(service.Current())
	draft.Config.Mode = settings.ProxyModeHTTP
	draft.Config.Host = "proxy.example"
	draft.Config.Auth = true
	draft.Config.Username = "example-user"
	draft.Password = []byte(testPassword)
	return path, secrets, service, saveProxy(t, service, draft)
}

func newProxy(t *testing.T, path string, secrets SecretStore) *Service {
	t.Helper()
	service, err := New(Options{Path: path, Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func edit(s Snapshot) Draft { return Draft{Config: s.Config, BaseRevision: s.Revision} }

func saveProxy(t *testing.T, service *Service, draft Draft) Snapshot {
	t.Helper()
	s, err := service.Save(t.Context(), draft)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func waitSave(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("save blocked while subscriber was running")
	}
}

func readProxyBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeProxyBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireProxyError(t *testing.T, err error, kind, field string) {
	t.Helper()
	var typed *Error
	if !errors.As(err, &typed) || typed.Kind != kind || typed.Field != field {
		t.Fatalf("want proxy error %q for field %q, got %v", kind, field, err)
	}
}
