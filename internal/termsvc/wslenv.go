package termsvc

import (
	"slices"
	"strings"
)

// ForwardToWSL adds keys to WSLENV without changing env or keys. Existing
// entries retain their flags and names are compared case-insensitively.
func ForwardToWSL(env []string, keys []string) []string {
	const wslenv = "WSLENV"
	position := -1
	var value string
	for i, entry := range slices.Backward(env) {
		if key, v := splitSessionEnv(entry, true); key == wslenv {
			position, value = i, v
			break
		}
	}

	seen := map[string]bool{"": true, "PATH": true, "HOME": true, "PWD": true, wslenv: true}
	for entry := range strings.SplitSeq(value, ":") {
		key, _, _ := strings.Cut(entry, "/")
		seen[sessionEnvKey(key, true)] = true
	}
	var added []string
	for _, name := range keys {
		key := sessionEnvKey(name, true)
		if seen[key] || strings.ContainsAny(name, ":/=\x00") {
			continue
		}
		seen[key] = true
		added = append(added, name)
	}
	if len(added) == 0 {
		return env
	}

	forwarded := strings.Join(added, ":")
	if value != "" {
		forwarded = value + ":" + forwarded
	}
	result := slices.Clone(env)
	if position < 0 {
		return append(result, wslenv+"="+forwarded)
	}
	name, _, _ := strings.Cut(env[position], "=")
	result[position] = name + "=" + forwarded
	return result
}
