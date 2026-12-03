package settings

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	ProxyModeSystem = "system"
	ProxyModeDirect = "direct"
	ProxyModeHTTP   = "http"
	ProxyModeSOCKS5 = "socks5"
)

// ProxyConfig contains only public proxy settings. A mutable config and its
// NoProxy slice belong to one goroutine at a time. Shared configs are read-only.
type ProxyConfig struct {
	Mode          string   `json:"mode"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	Auth          bool     `json:"auth"`
	Username      string   `json:"username"`
	NoProxy       []string `json:"noProxy"`
	TestURL       string   `json:"testURL"`
	Terminal      bool     `json:"terminal"`
	CredentialRef string   `json:"credentialRef,omitempty"`
}

func defaultProxy() ProxyConfig {
	return ProxyConfig{
		Mode:    ProxyModeSystem,
		Host:    "127.0.0.1",
		Port:    7894,
		NoProxy: []string{"localhost", "127.0.0.1", "::1"},
		TestURL: "https://github.com",
	}
}

// ProxyFieldError identifies an invalid field without including its input.
// Treat its Field as read-only when sharing the error across goroutines.
type ProxyFieldError struct {
	Field   string
	message string
}

func (e *ProxyFieldError) Error() string {
	if e.Field == "" {
		return e.message
	}
	return e.Field + ": " + e.message
}

// NormalizeProxy validates and normalizes the public fields. An empty
// CredentialRef is valid for an authenticated draft awaiting its password.
func NormalizeProxy(c ProxyConfig) (ProxyConfig, error) {
	bypass, bypassErr := normalizeProxyBypass(c.NoProxy)
	c.NoProxy = bypass
	if err := normalizeProxyIdentity(&c); err != nil {
		return c, err
	}
	if bypassErr != nil {
		return c, bypassErr
	}
	if strings.ContainsFunc(c.TestURL, unicode.IsControl) {
		return c, &ProxyFieldError{"testURL", "expected an HTTP(S) URL without credentials, query or fragment"}
	}
	c.TestURL = strings.TrimSpace(c.TestURL)
	if !validProxyTestURL(c.TestURL) {
		return c, &ProxyFieldError{"testURL", "expected an HTTP(S) URL without credentials, query or fragment"}
	}
	return c, nil
}

func normalizeProxyIdentity(c *ProxyConfig) error {
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	manual := c.Mode == ProxyModeHTTP || c.Mode == ProxyModeSOCKS5
	if !manual && c.Mode != ProxyModeSystem && c.Mode != ProxyModeDirect {
		return &ProxyFieldError{"mode", "expected system, direct, http or socks5"}
	}
	if manual || c.Host != "" {
		host, valid := normalizeProxyHost(c.Host)
		if !valid {
			return &ProxyFieldError{"host", "expected a hostname or IP address"}
		}
		c.Host = host
	}
	if manual && (c.Port < 1 || c.Port > 65535) {
		return &ProxyFieldError{"port", "expected a port between 1 and 65535"}
	}
	if !validProxyReference(c.CredentialRef) {
		c.CredentialRef = ""
		return &ProxyFieldError{"credentialRef", "expected a 32-character lowercase hexadecimal reference"}
	}
	return normalizeProxyAuth(c, manual)
}

func normalizeProxyAuth(c *ProxyConfig, manual bool) error {
	if !manual || !c.Auth {
		c.Auth, c.Username, c.CredentialRef = false, "", ""
		return nil
	}
	if c.Username == "" || strings.ContainsRune(c.Username, 0) ||
		c.Mode == ProxyModeHTTP && strings.ContainsRune(c.Username, ':') ||
		c.Mode == ProxyModeSOCKS5 && len(c.Username) > 255 {
		return &ProxyFieldError{"username", "expected a valid proxy username"}
	}
	return nil
}

func validProxyReference(ref string) bool {
	if ref == "" {
		return true
	}
	if len(ref) != 32 || ref != strings.ToLower(ref) {
		return false
	}
	_, err := hex.DecodeString(ref)
	return err == nil
}

func normalizeProxyHost(value string) (string, bool) {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return "", false
	}
	value = strings.TrimSpace(value)
	bracketed := strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]")
	if bracketed {
		value = value[1 : len(value)-1]
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		return addr.String(), addr.Zone() == "" && (!bracketed || addr.Is6())
	}
	return strings.ToLower(value), !bracketed && validProxyDNSName(value)
}

func validProxyDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.ContainsFunc(label, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
			}) {
			return false
		}
	}
	return true
}

func normalizeProxyBypass(items []string) ([]string, error) {
	normalized := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	var invalid bool
	for _, item := range items {
		for rule := range strings.SplitSeq(item, ",") {
			rule = strings.TrimSpace(rule)
			if rule == "" {
				continue
			}
			rule, valid := normalizeProxyBypassRule(rule)
			if !valid {
				invalid = true
				continue
			}
			if !seen[rule] {
				normalized = append(normalized, rule)
				seen[rule] = true
			}
		}
	}
	if invalid || seen["*"] && len(normalized) != 1 {
		return normalized, &ProxyFieldError{"noProxy", "expected hostnames, IPs, CIDRs or an exclusive *"}
	}
	return normalized, nil
}

func normalizeProxyBypassRule(rule string) (string, bool) {
	if rule == "*" {
		return rule, true
	}
	if prefix, err := netip.ParsePrefix(rule); err == nil {
		return prefix.Masked().String(), true
	}
	if addr, err := netip.ParseAddr(rule); err == nil {
		return addr.String(), addr.Zone() == ""
	}
	host, wildcard := strings.CutPrefix(rule, "*.")
	if !wildcard {
		host = strings.TrimPrefix(rule, ".")
	}
	return strings.ToLower(strings.TrimSuffix(host, ".")), validProxyDNSName(host)
}

func validProxyTestURL(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil ||
		strings.ContainsAny(value, "?#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	if _, valid := normalizeProxyHost(host); !valid || strings.ContainsFunc(host, unicode.IsSpace) {
		return false
	}
	if strings.HasPrefix(u.Host, "[") != strings.Contains(host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		return err == nil && number >= 1 && number <= 65535
	}
	return true
}

func decodeProxy(raw []byte) ProxySource {
	source := ProxySource{Config: defaultProxy()}
	c := &source.Config
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		source.Err = &ProxyFieldError{"", "expected a proxy object"}
		return source
	}
	for _, field := range []struct {
		key    string
		target any
	}{
		{"mode", &c.Mode}, {"host", &c.Host}, {"port", &c.Port},
		{"auth", &c.Auth}, {"username", &c.Username}, {"noProxy", &c.NoProxy},
		{"testURL", &c.TestURL}, {"terminal", &c.Terminal}, {"credentialRef", &c.CredentialRef},
	} {
		value, ok := entries[field.key]
		if !ok || !containsNull(value) && json.Unmarshal(value, field.target) == nil {
			continue
		}
		if source.Err == nil {
			source.Err = &ProxyFieldError{field.key, "invalid value type"}
		}
		switch field.key {
		case "mode", "host", "port", "auth", "username", "credentialRef":
			// A malformed field can leave the default value in Config.
			source.invalidCredentialType = true
		}
	}
	config, validationErr := NormalizeProxy(source.Config)
	source.Config = config
	if source.Err == nil {
		source.Err = validationErr
	}
	return source
}
