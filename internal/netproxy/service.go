// Package netproxy manages a user data directory's effective proxy settings.
package netproxy

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/settings"
)

// SecretStore is the system credential store. Implementations must be
// concurrent-safe and report missing entries using ErrSecretNotFound. Get
// returns caller-owned bytes. Set must copy any bytes it retains after return.
type SecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// Options supplies the settings file and platform services. Keep it on one
// goroutine while editing. New copies it, and callbacks must be concurrent-safe.
type Options struct {
	Path        string
	Secrets     SecretStore
	SystemProxy func(*http.Request) (*url.URL, error)
	Environment func(context.Context) ([]string, error)
}

// Draft is a caller-owned edit based on a Snapshot. Use it on one goroutine
// at a time. When handing it to a worker, give that worker its own Password
// and Config.NoProxy slices, and keep them unchanged until the call returns.
// A nil Password keeps the credential for an unchanged authenticated identity.
type Draft struct {
	Config       settings.ProxyConfig
	BaseRevision uint64
	Password     []byte
}

// Snapshot contains an independent, caller-owned display copy. Edit the public
// fields on one goroutine at a time, including the Config.NoProxy slice. Service
// operations use the private state, which is immutable across goroutines.
type Snapshot struct {
	Config   settings.ProxyConfig
	Revision uint64
	state    *snapshotState
}

type snapshotState struct {
	config        settings.ProxyConfig
	revision      uint64
	invalid       *Error
	options       *Options
	credentialKey string
}

func (s *snapshotState) snapshot() Snapshot {
	config := s.config
	config.NoProxy = slices.Clone(config.NoProxy)
	return Snapshot{Config: config, Revision: s.revision, state: s}
}

func (s *snapshotState) validationError() error {
	if s.invalid == nil {
		return nil
	}
	diagnostic := *s.invalid
	return &diagnostic
}

// Service is safe for concurrent use. All windows for a user data directory
// share one Service.
type Service struct {
	options Options // immutable after New

	writeMu sync.Mutex
	source  *settings.ProxySource
	orphans map[string]struct{} // known entries awaiting cleanup

	mu          sync.Mutex
	state       *snapshotState
	subscribers []*subscription
	changed     []notification
	delivering  bool
}

// New prepares the data directory and loads public settings without contacting
// the credential store. A settings file error returns both a service and a
// diagnostic. Its initial snapshot rejects network operations, and Reload can
// recover after repair. A directory creation error is reported separately.
func New(opts Options) (*Service, error) {
	path, err := absoluteSettingsPath(opts.Path)
	if err != nil {
		return nil, newError(KindConfig, "", err)
	}
	opts.Path = path
	s := &Service{options: opts}
	dirErr := os.MkdirAll(filepath.Dir(path), 0o700)
	source, err := settings.LoadProxy(path)
	var invalid *Error
	if err == nil {
		s.source = &source
		invalid = configError(source.Err)
	} else {
		invalid = settingsFileError(KindConfig, err)
	}
	s.state = s.sourceState(source, 1, invalid)
	diagnostic := s.state.validationError()
	if dirErr != nil {
		problem := newError(KindConfig, "", dirErr)
		problem.detail = "settings directory is unavailable"
		if diagnostic != nil {
			return s, errors.Join(diagnostic, problem)
		}
		return s, problem
	}
	return s, diagnostic
}

func (s *Service) sourceState(source settings.ProxySource, revision uint64, invalid *Error) *snapshotState {
	return &snapshotState{
		config: source.Config, revision: revision, invalid: invalid, options: &s.options,
		credentialKey: sourceCredentialKey(s.options.Path, source),
	}
}

func absoluteSettingsPath(path string) (string, error) {
	if path == "" {
		return "", fs.ErrInvalid
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, err := resolveDataDir(filepath.Dir(absolute))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(absolute)), nil
}

// Resolve the nearest existing ancestor so first-run and subsequently
// created paths under a symlink have the same credential namespace.
func resolveDataDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return "", err
	}
	resolved, err = resolveDataDir(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(dir)), nil
}

// Current returns the last published revision. A cold invalid configuration
// can be repaired using its display copy when the settings JSONC is readable.
func (s *Service) Current() Snapshot {
	return s.latest().snapshot()
}

func (s *Service) latest() *snapshotState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Reload reads the proxy object without accessing credentials. It reports
// invalid edits while retaining any valid snapshot. With no valid snapshot,
// it publishes changed, parseable source values so callers can repair them.
// Credentials superseded by an outside edit remain in the credential store.
func (s *Service) Reload(ctx context.Context) error {
	err := s.reload(ctx)
	s.deliver()
	return err
}

func (s *Service) reload(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := settings.LoadProxy(s.options.Path)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err != nil {
		return settingsFileError(KindConfig, err)
	}
	invalid := configError(source.Err)
	if invalid != nil && s.latest().invalid == nil {
		return invalid
	}
	if s.source == nil || !s.source.Equal(source) {
		return s.publish(source, invalid).validationError()
	}
	if invalid != nil {
		return invalid
	}
	return nil
}

// Save commits a draft and then cleans up known superseded credentials.
// KindCleanup and KindCommitWarning describe an accepted save. For commit
// failures the returned snapshot is the prior effective configuration. Use
// RollbackError to check whether a failed save also failed to roll back.
func (s *Service) Save(ctx context.Context, draft Draft) (Snapshot, error) {
	state, saved, err := s.commit(ctx, draft)
	if !saved {
		return state.snapshot(), err
	}
	s.deliver()
	if cleanup := s.cleanup(); cleanup != nil {
		if err == nil {
			err = cleanup
		} else {
			err = errors.Join(cleanup, err)
		}
	}
	return state.snapshot(), err
}

func (s *Service) commit(ctx context.Context, draft Draft) (*snapshotState, bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	current := s.latest()
	if err := ctx.Err(); err != nil {
		return current, false, err
	}
	next, err := current.prepareDraft(draft)
	if err != nil {
		return current, false, err
	}
	if err := s.checkSaveSource(); err != nil {
		return current, false, err
	}
	draft.Config = next
	return s.commitDraft(ctx, current, draft)
}

func (s *Service) checkSaveSource() error {
	source, err := settings.LoadProxy(s.options.Path)
	if err != nil {
		return settingsFileError(KindSave, err)
	}
	if s.source == nil || !s.source.Equal(source) {
		return newError(KindConflict, "", fsutil.ErrDestinationChanged)
	}
	return nil
}

func (s *Service) commitDraft(ctx context.Context, current *snapshotState, draft Draft) (*snapshotState, bool, error) {
	if err := ctx.Err(); err != nil {
		return current, false, err
	}
	config := draft.Config
	freshKey, err := s.storeNewPassword(ctx, &config, draft.Password)
	if err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return current, false, canceled
		}
		return current, false, err
	}
	next := settings.ProxySource{Config: config}
	if err := ctx.Err(); err != nil {
		return current, false, s.rollback(freshKey, err)
	}
	if s.source.Equal(next) {
		return current, true, nil
	}

	err = settings.SaveProxySource(ctx, s.options.Path, *s.source, config)
	if err != nil && !errors.Is(err, settings.ErrProxyCommitted) {
		return current, false, s.rollback(freshKey, saveError(err))
	}
	state := s.publish(next, nil)
	if current.credentialKey != state.credentialKey {
		s.rememberOrphan(current.credentialKey)
	}
	if err != nil {
		err = newError(KindCommitWarning, "", err)
	}
	return state, true, err
}
