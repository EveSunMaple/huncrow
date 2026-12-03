package netproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/settings"
)

func testProxyNewDataDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "user", "settings.json")
	newProxy(t, path, nil)
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil || !dir.IsDir() {
		t.Fatalf("new data directory unavailable: %v", err)
	}
	if runtime.GOOS != "windows" && dir.Mode().Perm()&0o077 != 0 {
		t.Fatalf("data directory is accessible to other users: %v", dir.Mode())
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("startup wrote a settings file: %v", err)
	}
}

func testProxyReloadColdInvalidEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeProxyBytes(t, path, []byte(`{"network.proxy":{"mode":"http","port":70000}}`))
	service, err := New(Options{Path: path})
	requireProxyError(t, err, KindConfig, "port")
	initial := service.Current()
	var received []uint64
	var observerErr error
	stop := service.OnChange(func(snapshot Snapshot) {
		received = append(received, snapshot.Revision)
		if snapshot.Revision == initial.Revision+1 {
			observerErr = service.Reload(t.Context())
		}
	})
	defer stop()

	source := []byte(`{"network.proxy":{"mode":"http","host":"new.example","port":70001}}`)
	writeProxyBytes(t, path, source)
	err = service.Reload(t.Context())
	requireProxyError(t, err, KindConfig, "port")
	requireProxyError(t, observerErr, KindConfig, "port")
	var advisory *Error
	errors.As(err, &advisory)
	advisory.Field = "mutated-error"
	current := service.Current()
	requireProxyError(t, current.state.validationError(), KindConfig, "port")
	if current.Config.Host != "new.example" || current.Config.Port != 70001 ||
		!slices.Equal(received, []uint64{initial.Revision, initial.Revision + 1}) {
		t.Fatalf("invalid source was not published exactly once: %#v, %v", current.Config, received)
	}

	stale := edit(initial)
	stale.Config.Port = 8080
	_, err = service.Save(t.Context(), stale)
	requireProxyError(t, err, KindConflict, "")
	writeProxyBytes(t, path, []byte(`{"network.proxy":`))
	requireProxyError(t, service.Reload(t.Context()), KindConfig, "")
	if service.Current().Revision != current.Revision {
		t.Fatal("malformed settings published a revision")
	}
	draft := edit(current)
	draft.Config.Port = 8080
	_, err = service.Save(t.Context(), draft)
	requireProxyError(t, err, KindSave, "")
	writeProxyBytes(t, path, source)
	repaired := saveProxy(t, service, draft)
	if repaired.state.invalid != nil || repaired.Revision != current.Revision+1 || repaired.Config.Port != 8080 {
		t.Fatal("newly published invalid config could not be repaired")
	}
}

func testProxyRepairCredential(t *testing.T) {
	t.Run("keep password", func(t *testing.T) { repairProxyCredential(t, nil) })
	t.Run("replace password", func(t *testing.T) { repairProxyCredential(t, []byte("new-fake-test-password")) })
}

func repairProxyCredential(t *testing.T, replacement []byte) {
	path, secrets, service, saved := savedProxy(t)
	key := credentialKey(service.options.Path, saved.Config)
	bad := saved.Config
	bad.TestURL = "invalid"
	writeRawProxy(t, path, bad)
	service, err := New(Options{Path: path, Secrets: secrets})
	requireProxyError(t, err, KindConfig, "testURL")
	draft := edit(service.Current())
	draft.Config.TestURL = "https://example.test"
	draft.Password = replacement
	repaired := saveProxy(t, service, draft)
	if len(secrets.values) != 1 || secrets.gets != 0 {
		t.Fatal("repair accessed or leaked a credential")
	}
	if replacement == nil {
		if repaired.Config.CredentialRef != saved.Config.CredentialRef || !secrets.has(key) || secrets.sets != 1 || secrets.deletes != 0 {
			t.Fatal("repair failed to keep the unchanged credential")
		}
	} else if repaired.Config.CredentialRef == saved.Config.CredentialRef || secrets.has(key) || secrets.sets != 2 || secrets.deletes != 1 {
		t.Fatal("repair failed to remove the replaced credential")
	}
}

func testProxyRejectFallbackCredential(t *testing.T) {
	path, secrets, service, saved := savedProxy(t)
	key := credentialKey(service.options.Path, saved.Config)
	writeRawProxy(t, path, struct {
		settings.ProxyConfig
		Port string `json:"port"`
	}{saved.Config, "7894"})
	service, err := New(Options{Path: path, Secrets: secrets})
	requireProxyError(t, err, KindConfig, "port")
	draft := edit(service.Current())
	draft.Config.Port = saved.Config.Port
	_, err = service.Save(t.Context(), draft)
	requireProxyError(t, err, KindConfig, "password")
	draft.Password = []byte("new-fake-test-password")
	saveProxy(t, service, draft)
	if !secrets.has(key) || secrets.deletes != 0 {
		t.Fatal("save used a decoded fallback identity to delete an existing credential")
	}
}

func testProxyConflictRollbackFailure(t *testing.T) {
	path, secrets, service, saved := savedProxy(t)
	changed := []byte(`{"network.proxy":{"mode":"direct"}}`)
	secrets.afterSet = func() { writeProxyBytes(t, path, changed) }
	secrets.deleteError = errors.Join(fs.ErrPermission, errors.New(testPassword))
	draft := edit(saved)
	draft.Password = []byte("new-fake-test-password")
	result, err := service.Save(t.Context(), draft)
	requireProxyError(t, err, KindConflict, "")
	rollback := RollbackError(err)
	if rollback == nil || rollback.Kind != KindRollback || !errors.Is(rollback, fs.ErrPermission) ||
		!errors.Is(err, fsutil.ErrDestinationChanged) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("save conflict and rollback failure were not separately matchable: %v", err)
	}
	if result.Revision != saved.Revision || !bytes.Equal(changed, readProxyBytes(t, path)) ||
		len(secrets.values) != 2 || secrets.deletes != 1 || strings.Contains(err.Error(), testPassword) {
		t.Fatalf("failed save interfered with external edit or exposed credential details: %v", err)
	}

	secrets.deleteError = nil
	if err := service.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	saveProxy(t, service, edit(service.Current()))
	if len(secrets.values) != 1 || secrets.deletes != 2 {
		t.Fatal("next save did not retry failed rollback")
	}
}

func testProxyRollbackActiveCredential(t *testing.T) {
	path, secrets, service, saved := savedProxy(t)
	previousKey := credentialKey(service.options.Path, saved.Config)
	secrets.afterSet = func() {
		for key := range secrets.values {
			if key != previousKey {
				external := saved.Config
				external.CredentialRef = key[len(key)-2*credentialRefBytes:]
				external.TestURL = "invalid"
				writeRawProxy(t, path, external)
			}
		}
	}
	draft := edit(saved)
	draft.Password = []byte("new-fake-test-password")
	_, err := service.Save(t.Context(), draft)
	requireProxyError(t, err, KindConflict, "")
	if RollbackError(err) != nil || secrets.deletes != 0 || len(secrets.values) != 2 {
		t.Fatal("rollback touched a credential referenced by an invalid disk source")
	}
}

func testProxyCleanupActiveCredential(t *testing.T) {
	path, secrets, service, saved := savedProxy(t)
	stop := service.OnChange(func(snapshot Snapshot) {
		if snapshot.Revision > saved.Revision {
			external := saved.Config
			external.TestURL = "invalid"
			writeRawProxy(t, path, external)
		}
	})
	defer stop()
	draft := edit(saved)
	draft.Config.Mode = settings.ProxyModeDirect
	saveProxy(t, service, draft)
	if secrets.deletes != 0 || len(secrets.values) != 1 {
		t.Fatal("cleanup touched a credential referenced by an invalid disk source")
	}
}

func writeRawProxy(t *testing.T, path string, config any) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"network.proxy": config})
	if err != nil {
		t.Fatal(err)
	}
	writeProxyBytes(t, path, data)
}
