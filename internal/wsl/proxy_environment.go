package wsl

import (
	"slices"
	"strings"
)

const proxyBridgePrefix = "HUNCROW_WSL_"

var proxyBridges = [...]struct{ key, guestCommand string }{
	{"HTTP_PROXY", `set_proxy "${HUNCROW_WSL_HTTP_PROXY-}" http_proxy HTTP_PROXY`},
	{"HTTPS_PROXY", `set_proxy "${HUNCROW_WSL_HTTPS_PROXY-}" https_proxy HTTPS_PROXY`},
	{"ALL_PROXY", `set_proxy "${HUNCROW_WSL_ALL_PROXY-}" all_proxy ALL_PROXY`},
	{"NO_PROXY", `set_bypass "${HUNCROW_WSL_NO_PROXY-}" "${no_proxy:-${NO_PROXY-}}"`},
}

// ProxyEnvironment describes one WSL launch. Base is the host environment,
// Effective is the result of applying the proxy snapshot, and Mode is the
// mode of that snapshot. The input slices are read-only during Command.
type ProxyEnvironment struct {
	Base, Effective []string
	Mode            string
}

// Command returns a copy of the host environment prepared for WSL and a guest
// command suitable for CommandArgs. Proxy values travel only through env.
func (e ProxyEnvironment) Command(guest []string) (env, argv []string) {
	env, wslenv, hadWSLEnv := proxyHostEnvironment(e.Base)
	forward := proxyForwarding(wslenv)
	script := ""
	if e.Mode != "system" {
		script = clearGuestProxy
	}
	if e.Mode != "direct" {
		script += guestProxyFunctions
		for _, mapping := range proxyBridges {
			if value := envValue(e.Effective, mapping.key); value != "" {
				bridge := proxyBridgePrefix + mapping.key
				env = append(env, bridge+"="+value)
				forward = append(forward, bridge+"/u")
				// Add the fixed command only for a value forwarded by this launch.
				script += mapping.guestCommand + "\n"
			}
		}
	}
	if hadWSLEnv || len(forward) > 0 {
		env = append(env, "WSLENV="+strings.Join(forward, ":"))
	}
	return env, slices.Concat([]string{"sh", "-c", script + finishGuestProxy, "_"}, guest)
}

func proxyHostEnvironment(base []string) (env []string, wslenv string, hadWSLEnv bool) {
	env = make([]string, 0, len(base)+len(proxyBridges)+1)
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		switch {
		case ok && strings.EqualFold(key, "WSLENV"):
			wslenv, hadWSLEnv = value, true
		case !ok || !isProxyKey(key):
			env = append(env, entry)
		}
	}
	return env, wslenv, hadWSLEnv
}

func proxyForwarding(wslenv string) []string {
	var forward []string
	for entry := range strings.SplitSeq(wslenv, ":") {
		key, _, _ := strings.Cut(entry, "/")
		if entry != "" && !isProxyKey(key) {
			forward = append(forward, entry)
		}
	}
	return forward
}

func isProxyKey(key string) bool {
	key = strings.TrimPrefix(strings.ToUpper(key), proxyBridgePrefix)
	for _, mapping := range proxyBridges {
		if key == mapping.key {
			return true
		}
	}
	return false
}

const clearGuestProxy = `unset http_proxy HTTP_PROXY https_proxy HTTPS_PROXY all_proxy ALL_PROXY no_proxy NO_PROXY
`

const guestProxyFunctions = `set_proxy() {
    if [ -n "$1" ]; then
        export "$2=$1" "$3=$1"
    fi
}
set_bypass() {
    [ -n "$1" ] || return 0
    set -- "${2:+$2,}$1"
    case ",$1," in
        *,\*,*) set -- '*' ;;
    esac
    export "no_proxy=$1" "NO_PROXY=$1"
}
`

const finishGuestProxy = `unset HUNCROW_WSL_HTTP_PROXY HUNCROW_WSL_HTTPS_PROXY HUNCROW_WSL_ALL_PROXY HUNCROW_WSL_NO_PROXY
exec "$@"`
