package netproxy

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/Licoy/huncrow/internal/settings"
	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/idna"
)

// Route describes the connection path selected for a request.
type Route string

const (
	RouteDirect Route = "direct"
	RouteBypass Route = "bypass"
	RouteSystem Route = "system"
	RouteManual Route = "manual"
)

type requestPolicy struct {
	state  *snapshotState
	bypass func(*url.URL) bool
	manual func(context.Context) (*url.URL, error)
	system func(context.Context) (systemEnvironment, error)
}

func (s *snapshotState) requestPolicy(ctx context.Context, password []byte) (requestPolicy, error) {
	policy := requestPolicy{state: s, bypass: bypassMatcher(mergeNoProxy("", s.config.NoProxy))}
	switch s.config.Mode {
	case settings.ProxyModeDirect:
	case settings.ProxyModeSystem:
		policy.system = operationLookup(s.systemEnvironment)
	case settings.ProxyModeHTTP, settings.ProxyModeSOCKS5:
		if password != nil {
			// Convert the temporary password while the caller still owns it.
			endpoint, err := s.proxyURL(ctx, password)
			if err != nil {
				return requestPolicy{}, err
			}
			policy.manual = func(context.Context) (*url.URL, error) { return endpoint, nil }
		} else {
			policy.manual = operationLookup(func(ctx context.Context) (*url.URL, error) {
				return s.proxyURL(ctx, nil)
			})
		}
	default:
		return requestPolicy{}, newError(KindConfig, "mode", nil)
	}
	return policy, nil
}

func (p requestPolicy) choose(req *http.Request) (*url.URL, Route, error) {
	if err := req.Context().Err(); err != nil {
		return nil, "", err
	}
	if p.state.config.Mode == settings.ProxyModeDirect {
		return nil, RouteDirect, nil
	}
	if loopbackHost(req.URL.Hostname()) || p.bypass(withoutRootDot(req.URL)) {
		return nil, RouteBypass, nil
	}
	if p.manual != nil {
		endpoint, err := p.manual(req.Context())
		if err != nil {
			return nil, RouteManual, err
		}
		// The cached URL is private to the operation. A caller's CONNECT hook
		// can receive this URL, so give the transport an independent copy.
		copy := *endpoint
		return &copy, RouteManual, nil
	}
	return p.chooseSystem(req)
}

func (s *snapshotState) proxyURL(ctx context.Context, password []byte) (*url.URL, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scheme := "http"
	if s.config.Mode == settings.ProxyModeSOCKS5 {
		scheme = "socks5h"
	}
	endpoint := &url.URL{Scheme: scheme, Host: net.JoinHostPort(s.config.Host, strconv.Itoa(s.config.Port))}
	if !s.config.Auth {
		return endpoint, nil
	}
	if password != nil {
		endpoint.User = url.UserPassword(s.config.Username, string(password))
		return endpoint, nil
	}
	return boundedCall(ctx, credentialCalls, func(ctx context.Context) (*url.URL, error) {
		secret, err := s.password(ctx)
		if err != nil {
			return nil, err
		}
		defer clear(secret)
		endpoint.User = url.UserPassword(s.config.Username, string(secret))
		return endpoint, nil
	})
}

func loopbackHost(host string) bool {
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.WithZone("").Unmap().IsLoopback()
}

func withoutRootDot(target *url.URL) *url.URL {
	host, rooted := strings.CutSuffix(target.Hostname(), ".")
	if !rooted {
		return target
	}
	// An IP-shaped DNS name with a root dot is still a DNS name. Leave the
	// dot in place so httpproxy does not match it as an IP or CIDR member.
	if _, err := netip.ParseAddr(host); err == nil {
		return target
	}
	copy := *target
	copy.Host = host
	if port := target.Port(); port != "" {
		copy.Host = net.JoinHostPort(host, port)
	}
	return &copy
}

func bypassMatcher(rules string) func(*url.URL) bool {
	// httpproxy exposes bypass matching through proxy selection. This fixed
	// URL is a sentinel and is never sent to a transport.
	match := (&httpproxy.Config{HTTPProxy: "http://proxy.invalid", HTTPSProxy: "http://proxy.invalid", NoProxy: rules}).ProxyFunc()
	return func(target *url.URL) bool {
		proxy, _ := match(target)
		return proxy == nil
	}
}

type systemEnvironment struct {
	proxyEnvironment
	bypass func(*url.URL) bool
}

func (s *snapshotState) systemEnvironment(ctx context.Context) (systemEnvironment, error) {
	var env proxyEnvironment
	if resolve := s.options.Environment; resolve != nil {
		base, err := boundedCall(ctx, environmentCalls, resolve)
		if canceled := ctx.Err(); canceled != nil {
			return systemEnvironment{}, canceled
		}
		if err == nil {
			env = readProxyEnvironment(base)
		} else {
			log.Print("proxy: login environment unavailable; using process environment")
		}
	}
	if env.empty() {
		env = readProxyEnvironment(os.Environ())
	}
	return systemEnvironment{env, bypassMatcher(env.noProxy)}, nil
}

func (p requestPolicy) chooseSystem(req *http.Request) (*url.URL, Route, error) {
	ctx := req.Context()
	env, err := p.system(ctx)
	if err != nil {
		return nil, "", err
	}
	if !env.empty() {
		return env.choose(req.URL)
	}
	resolve := p.state.options.SystemProxy
	if resolve == nil {
		return nil, RouteDirect, nil
	}
	request := req.Clone(ctx)
	endpoint, err := boundedCall(ctx, systemProxyCalls, func(context.Context) (*url.URL, error) {
		resolved, err := resolve(request)
		if resolved == nil || err != nil {
			return nil, err
		}
		endpoint := *resolved
		if endpoint.Scheme == "" {
			endpoint.Scheme = "http"
		}
		return &endpoint, nil
	})
	if err != nil {
		return nil, RouteSystem, newError(KindConfig, "systemProxy", err)
	}
	if endpoint == nil {
		return nil, RouteDirect, nil
	}
	if !validProxyEndpoint(endpoint) {
		return nil, RouteSystem, newError(KindConfig, "systemProxy", nil)
	}
	return endpoint, RouteSystem, nil
}

func (env systemEnvironment) choose(target *url.URL) (*url.URL, Route, error) {
	if env.bypass(target) {
		return nil, RouteBypass, nil
	}
	value, field := env.http, "http_proxy"
	if target.Scheme == "https" {
		value, field = env.https, "https_proxy"
	}
	if value == "" {
		value, field = env.all, "all_proxy"
	}
	if value == "" {
		return nil, RouteDirect, nil
	}
	return parseProxyEndpoint(value, field)
}

func parseProxyEndpoint(value, field string) (*url.URL, Route, error) {
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	endpoint, err := url.Parse(value)
	if err != nil || !validProxyEndpoint(endpoint) || strings.ContainsRune(value, '#') {
		return nil, RouteSystem, newError(KindConfig, field, nil)
	}
	if endpoint.User != nil && (endpoint.Scheme == "socks5" || endpoint.Scheme == "socks5h") {
		password, _ := endpoint.User.Password()
		// Username and password each use a single byte for their length.
		if len(endpoint.User.Username()) > maxSOCKSPassword || len(password) > maxSOCKSPassword {
			return nil, RouteSystem, newError(KindConfig, field, nil)
		}
	}
	return endpoint, RouteSystem, nil
}

func validProxyEndpoint(endpoint *url.URL) bool {
	switch endpoint.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return false
	}
	if endpoint.Opaque != "" || endpoint.Path != "" && endpoint.EscapedPath() != "/" || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		endpoint.Fragment != "" || strings.HasSuffix(endpoint.Host, ":") {
		return false
	}
	if !validProxyEndpointHost(endpoint) {
		return false
	}
	if rawPort := endpoint.Port(); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		return err == nil && port >= 1 && port <= 65535
	}
	return true
}

var proxyHostIDNA = idna.New(idna.MapForLookup(), idna.VerifyDNSLength(true))

func validProxyEndpointHost(endpoint *url.URL) bool {
	host := endpoint.Hostname()
	if host == "" || strings.ContainsFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	bracketed := strings.HasPrefix(endpoint.Host, "[")
	if bracketed || strings.ContainsRune(host, ':') {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is6() && bracketed
	}
	_, err := proxyHostIDNA.ToASCII(host)
	return err == nil
}
