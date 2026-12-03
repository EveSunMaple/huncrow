package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// ProxySource records the loaded config, including any validation error for
// an editable proxy value. Shared sources and their Config and Err are read-only.
type ProxySource struct {
	Config                ProxyConfig
	Err                   error
	fingerprint           [sha256.Size]byte
	invalidCredentialType bool
}

// CredentialRef returns the existing reference for a validated credential
// identity, even when an unrelated proxy field has a validation error.
func (p ProxySource) CredentialRef() string {
	if p.invalidCredentialType || normalizeProxyIdentity(&p.Config) != nil {
		return ""
	}
	return p.Config.CredentialRef
}

// Equal reports whether the operational config is unchanged. An invalid
// value is compared against the original JSONC bytes before allowing repair.
func (p ProxySource) Equal(other ProxySource) bool {
	if p.Err != nil || other.Err != nil {
		return p.Err != nil && other.Err != nil && p.fingerprint == other.fingerprint
	}
	return reflect.DeepEqual(p.Config, other.Config)
}

// LoadProxy loads the proxy along with its source version. Errors reading or
// parsing the settings document prevent saving until the document is repaired.
func LoadProxy(path string) (ProxySource, error) {
	file, _, err := readSettingsDocument(path)
	if err != nil {
		return ProxySource{Config: defaultProxy()}, err
	}
	return file.proxySource(file.proxyProperty()), nil
}

func (file document) proxyProperty() *property {
	for i := len(file.properties) - 1; i >= 0; i-- {
		if file.properties[i].key == proxyKey {
			return &file.properties[i]
		}
	}
	return nil
}

func (file document) proxySource(p *property) ProxySource {
	if p == nil {
		return ProxySource{Config: defaultProxy()}
	}
	source := decodeProxy(p.value)
	if source.Err != nil {
		source.fingerprint = sha256.Sum256(file.source[p.valueStart:p.end])
	}
	return source
}

// ErrProxyCommitted indicates that the proxy was published before a filesystem
// follow-up operation failed.
var ErrProxyCommitted = errors.New("proxy settings were committed")

// SaveProxy updates only the proxy if the previous valid config still matches.
func SaveProxy(path string, previous, next ProxyConfig) error {
	previous, err := NormalizeProxy(previous)
	if err != nil {
		return err
	}
	return SaveProxySource(context.Background(), path, ProxySource{Config: previous}, next)
}

// SaveProxySource updates only the proxy if its loaded source still matches.
func SaveProxySource(ctx context.Context, path string, previous ProxySource, next ProxyConfig) error {
	next, err := NormalizeProxy(next)
	if err != nil {
		return err
	}
	settingsWriteMu.Lock()
	defer settingsWriteMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	file, missing, err := readSettingsDocument(path)
	if err != nil {
		return err
	}
	p := file.proxyProperty()
	if !previous.Equal(file.proxySource(p)) {
		return fsutil.ErrDestinationChanged
	}
	edits, err := file.editProxy(p, next)
	if err != nil || len(edits) == 0 {
		return err
	}
	edited, ok := applyEdits(file.source, edits)
	if !ok {
		return errors.New("overlapping proxy settings edits")
	}
	if _, warning := parseDocument(edited); warning != nil {
		return fmt.Errorf("edit %s at line %d: %s", proxyKey, warning.Line, warning.Msg)
	}
	committed, err := writeSettingsDocument(ctx, path, file, missing, edited)
	if committed && err != nil {
		return errors.Join(ErrProxyCommitted, err)
	}
	return err
}

func (file document) editProxy(p *property, next ProxyConfig) ([]textEdit, error) {
	changed, err := proxyNonDefaults(next)
	if err != nil {
		return nil, err
	}
	if p != nil && p.value[0] == '{' {
		nested, warning := parseDocument(file.source[p.valueStart:p.end])
		if warning != nil {
			return nil, errors.New(warning.Msg)
		}
		edited, ok := nested.editMapEntries(changed, equivalentJSON, true)
		if !ok {
			return nil, errors.New("overlapping proxy object edits")
		}
		return []textEdit{{p.valueStart, p.end, edited}}, nil
	}
	for key, value := range changed {
		if value == nil {
			delete(changed, key)
		}
	}
	if p == nil && len(changed) == 0 {
		return nil, nil
	}
	value, err := json.Marshal(changed)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return file.addProperty(proxyKey, value), nil
	}
	return []textEdit{file.keepComments(textEdit{p.valueStart, p.end, value})}, nil
}

func proxyNonDefaults(cfg ProxyConfig) (map[string]json.RawMessage, error) {
	values, err := proxyValues(cfg)
	if err != nil {
		return nil, err
	}
	defaults, err := proxyValues(defaultProxy())
	if err != nil {
		return nil, err
	}
	for key, value := range defaults {
		if equivalentJSON(values[key], value) {
			values[key] = nil
		}
	}
	// Even when omitted, this key may need to be removed from the source.
	if _, ok := values["credentialRef"]; !ok {
		values["credentialRef"] = nil
	}
	return values, nil
}

func proxyValues(cfg ProxyConfig) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}
