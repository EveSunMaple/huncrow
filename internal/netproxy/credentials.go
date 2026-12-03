package netproxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/settings"
)

const (
	credentialRefBytes = 16
	maxHTTPPassword    = 2560 // MyGo Secrets.MaxSecretSize.
	maxSOCKSPassword   = 255  // SOCKS5 username/password length is one byte.
)

// ErrSecretNotFound is returned by SecretStore when a credential is absent.
var ErrSecretNotFound = errors.New("proxy secret not found")

func (s *snapshotState) prepareDraft(draft Draft) (settings.ProxyConfig, error) {
	if draft.BaseRevision != s.revision {
		return settings.ProxyConfig{}, newError(KindConflict, "", fsutil.ErrDestinationChanged)
	}
	config := draft.Config
	config.CredentialRef = ""
	config, err := settings.NormalizeProxy(config)
	if err != nil {
		return config, configError(err)
	}
	if !config.Auth {
		return config, nil
	}
	if draft.Password != nil {
		return config, validatePassword(config.Mode, draft.Password)
	}
	if s.credentialKey != "" && sameCredentialIdentity(s.config, config) {
		config.CredentialRef = s.config.CredentialRef
		return config, nil
	}
	return config, newError(KindConfig, "password", nil)
}

func sameCredentialIdentity(a, b settings.ProxyConfig) bool {
	return a.Auth && b.Auth && a.Mode == b.Mode && a.Host == b.Host &&
		a.Port == b.Port && a.Username == b.Username
}

func validatePassword(mode string, password []byte) error {
	limit := maxHTTPPassword
	if mode == settings.ProxyModeSOCKS5 {
		limit = maxSOCKSPassword
	}
	if len(password) == 0 || len(password) > limit || bytes.IndexByte(password, 0) >= 0 {
		return newError(KindConfig, "password", nil)
	}
	return nil
}

// Only validated public fields contribute to a proxy account. The reference
// in JSON never contains an account name or the credential itself.
func credentialKey(path string, config settings.ProxyConfig) string {
	if !config.Auth || config.CredentialRef == "" {
		return ""
	}
	identity := fmt.Sprintf("%q %q %q %d %q", filepath.Dir(path),
		config.Mode, config.Host, config.Port, config.Username)
	digest := sha256.Sum256([]byte(identity))
	return fmt.Sprintf("network.proxy.%x.%s", digest, config.CredentialRef)
}

func sourceCredentialKey(path string, source settings.ProxySource) string {
	config := source.Config
	config.CredentialRef = source.CredentialRef()
	return credentialKey(path, config)
}

func (s *Service) storeNewPassword(ctx context.Context, config *settings.ProxyConfig, password []byte) (string, error) {
	if !config.Auth || password == nil {
		return "", nil
	}
	if s.options.Secrets == nil {
		return "", newError(KindCredentialUnavailable, "", errors.ErrUnsupported)
	}

	var reference [credentialRefBytes]byte
	// crypto/rand.Read fills the entire buffer or terminates the process.
	rand.Read(reference[:])
	config.CredentialRef = hex.EncodeToString(reference[:])
	key := credentialKey(s.options.Path, *config)
	value := slices.Clone(password)
	defer clear(value)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := s.options.Secrets.Set(key, value); err != nil {
		return "", newError(KindCredentialUnavailable, "", err)
	}
	return key, nil
}

// password reads only the credential belonging to the frozen configuration.
// Callers use it when the chosen route actually needs authentication.
func (s *snapshotState) password(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.validationError(); err != nil {
		return nil, err
	}
	key := s.credentialKey
	if key == "" {
		return nil, newError(KindCredentialMissing, "", ErrSecretNotFound)
	}
	if s.options.Secrets == nil {
		return nil, newError(KindCredentialUnavailable, "", errors.ErrUnsupported)
	}
	value, err := s.options.Secrets.Get(key)
	if canceled := ctx.Err(); canceled != nil {
		clear(value)
		return nil, canceled
	}
	if errors.Is(err, ErrSecretNotFound) {
		clear(value)
		return nil, newError(KindCredentialMissing, "", err)
	}
	if err != nil {
		clear(value)
		return nil, newError(KindCredentialUnavailable, "", err)
	}
	if err := validatePassword(s.config.Mode, value); err != nil {
		clear(value)
		return nil, newError(KindCredentialUnavailable, "", nil)
	}
	return value, nil
}

func (s *Service) rememberOrphan(key string) {
	if key == "" {
		return
	}
	if s.orphans == nil {
		s.orphans = make(map[string]struct{})
	}
	s.orphans[key] = struct{}{}
}

func (s *Service) deleteSecret(key string) error {
	if s.options.Secrets == nil {
		return errors.ErrUnsupported
	}
	err := s.options.Secrets.Delete(key)
	if errors.Is(err, ErrSecretNotFound) {
		return nil
	}
	return err
}

func (s *Service) rollback(key string, primary error) error {
	if key == "" {
		return primary
	}
	source, err := settings.LoadProxy(s.options.Path)
	if err == nil && key == sourceCredentialKey(s.options.Path, source) {
		return primary
	}
	if err := s.deleteSecret(key); err != nil {
		s.rememberOrphan(key)
		return &rollbackFailure{primary: primary, rollback: newError(KindRollback, "", err)}
	}
	return primary
}

func (s *Service) cleanup() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if len(s.orphans) == 0 {
		return nil
	}
	currentKey := s.latest().credentialKey
	var warning error
	for key := range s.orphans {
		source, err := settings.LoadProxy(s.options.Path)
		if err != nil {
			return newError(KindCleanup, "", err)
		}
		diskKey := sourceCredentialKey(s.options.Path, source)
		if key != currentKey && key != diskKey {
			if err := s.deleteSecret(key); err != nil {
				warning = newError(KindCleanup, "", err)
				continue
			}
		}
		delete(s.orphans, key)
	}
	return warning
}
