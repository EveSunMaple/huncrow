package netproxy

import (
	"cmp"
	"context"
	"runtime"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/settings"
)

// ChildScope identifies how a child process uses the proxy settings.
type ChildScope uint8

const (
	Tool ChildScope = iota
	Terminal
)

var proxyEnvKeys = [...][2]string{
	{"http_proxy", "HTTP_PROXY"},
	{"https_proxy", "HTTPS_PROXY"},
	{"all_proxy", "ALL_PROXY"},
	{"no_proxy", "NO_PROXY"},
}

type proxyEnvironment struct {
	http, https, all, noProxy string
}

func (env proxyEnvironment) empty() bool {
	return env == (proxyEnvironment{})
}

func (env proxyEnvironment) withAll() proxyEnvironment {
	env.http = cmp.Or(env.http, env.all)
	env.https = cmp.Or(env.https, env.all)
	return env
}

func proxyEnvKey(key string, windows bool) (index, spelling int) {
	folded := key
	if windows {
		folded = strings.ToLower(key)
	}
	for i, names := range proxyEnvKeys {
		switch {
		case key == names[0]:
			return i, 0
		case key == names[1]:
			return i, 1
		case folded == names[0]:
			return i, 2
		}
	}
	return -1, 0
}

func readProxyEnvironment(base []string) proxyEnvironment {
	return readProxyEnvironmentForOS(base, runtime.GOOS == "windows")
}

func readProxyEnvironmentForOS(base []string, windows bool) proxyEnvironment {
	var entries [len(proxyEnvKeys)][3]string
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if index, spelling := proxyEnvKey(key, windows); ok && index >= 0 {
			entries[index][spelling] = value
		}
	}
	var values [len(proxyEnvKeys)]string
	for i, spellings := range entries {
		values[i] = cmp.Or(spellings[0], spellings[1], spellings[2])
	}
	return proxyEnvironment{http: values[0], https: values[1], all: values[2], noProxy: values[3]}
}

func mergeNoProxy(inherited string, rules []string) string {
	parts := append(strings.Split(inherited, ","), rules...)
	parts = append(parts, "localhost", "127.0.0.1", "::1", "127.0.0.0/8")
	seen := make(map[string]bool, len(parts))
	var merged []string
	for _, rule := range parts {
		rule = strings.TrimSpace(rule)
		if rule == "*" {
			return "*"
		}
		key := strings.ToLower(rule)
		if rule != "" && !seen[key] {
			seen[key] = true
			merged = append(merged, rule)
		}
	}
	return strings.Join(merged, ",")
}

// ChildEnv derives a new environment from a complete, caller-provided base.
// An opted-in child and its descendants can read any proxy credentials it contains.
func (s Snapshot) ChildEnv(ctx context.Context, base []string, scope ChildScope) ([]string, error) {
	return s.childEnv(ctx, base, scope, runtime.GOOS == "windows")
}

func (s Snapshot) childEnv(ctx context.Context, base []string, scope ChildScope, windows bool) ([]string, error) {
	state := s.state
	switch {
	case scope != Tool && scope != Terminal:
		return nil, newError(KindConfig, "scope", nil)
	case state == nil:
		return nil, newError(KindConfig, "", nil)
	case scope == Terminal && !state.config.Terminal:
		return slices.Clone(base), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := state.validationError(); err != nil {
		return nil, err
	}
	values, err := state.childProxyEnvironment(ctx, base, windows)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return values.apply(base, windows), nil
}

func (s *snapshotState) childProxyEnvironment(ctx context.Context, base []string, windows bool) (proxyEnvironment, error) {
	switch s.config.Mode {
	case settings.ProxyModeDirect:
		return proxyEnvironment{}, nil
	case settings.ProxyModeSystem:
		env := readProxyEnvironmentForOS(base, windows).withAll()
		env.noProxy = mergeNoProxy(env.noProxy, s.config.NoProxy)
		return env, nil
	case settings.ProxyModeHTTP, settings.ProxyModeSOCKS5:
		proxy, err := s.proxyURL(ctx, nil)
		if err != nil {
			return proxyEnvironment{}, err
		}
		endpoint := proxy.String()
		return proxyEnvironment{endpoint, endpoint, endpoint, mergeNoProxy("", s.config.NoProxy)}, nil
	}
	return proxyEnvironment{}, newError(KindConfig, "mode", nil)
}

func (env proxyEnvironment) apply(base []string, windows bool) []string {
	result := make([]string, 0, len(base))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if index, _ := proxyEnvKey(key, windows); !ok || index < 0 {
			result = append(result, entry)
		}
	}
	for i, value := range [...]string{env.http, env.https, env.all, env.noProxy} {
		if value == "" {
			continue
		}
		names := proxyEnvKeys[i]
		result = append(result, names[0]+"="+value)
		if !windows {
			result = append(result, names[1]+"="+value)
		}
	}
	return result
}
