package netproxy

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/Licoy/huncrow/internal/settings"
)

// Client clones the base client's policy and gives the operation its own
// transport and idle connections. Pass nil to use the standard HTTP defaults.
// Proxy discovery and credential errors surface when a request needs them.
// With a system resolver, Client uses a RoundTripper with separate route pools.
// Reuse the client within this operation and call CloseIdleConnections when done.
func (s Snapshot) Client(ctx context.Context, base *http.Client) (*http.Client, error) {
	client, err := s.client(ctx, base, nil, nil)
	if err != nil {
		return nil, err
	}
	if s.state.config.Mode == settings.ProxyModeSystem && s.state.options.SystemProxy != nil {
		client.Transport = &systemTransport{
			template:   client.Transport.(*http.Transport),
			transports: make(map[string]*http.Transport),
		}
	}
	return client, nil
}

func (s Snapshot) client(ctx context.Context, base *http.Client, password []byte, observe func(Route, string)) (*http.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.state == nil {
		return nil, newError(KindConfig, "", nil)
	}
	if err := s.state.validationError(); err != nil {
		return nil, err
	}
	var client http.Client
	if base != nil {
		client = *base
	}
	baseTransport := client.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	transport, ok := baseTransport.(*http.Transport)
	if !ok || transport == nil {
		err := newError(KindConfig, "transport", nil)
		err.detail = "expected an HTTP transport"
		return nil, err
	}
	policy, err := s.state.requestPolicy(ctx, password)
	if err != nil {
		return nil, err
	}
	clone := transport.Clone()
	clone.Proxy = policy.proxyFunc(observe)
	// Static proxy credentials belong to the baseline proxy, which was replaced.
	for name := range clone.ProxyConnectHeader {
		if strings.EqualFold(name, "Proxy-Authorization") {
			delete(clone.ProxyConnectHeader, name)
		}
	}
	setConnectResponseHook(clone)
	client.Transport = clone
	return &client, nil
}

func (p requestPolicy) proxyFunc(observe func(Route, string)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		endpoint, route, err := p.choose(req)
		if observe != nil {
			var scheme string
			if endpoint != nil {
				scheme = endpoint.Scheme
			}
			observe(route, scheme)
		}
		if canceled := req.Context().Err(); canceled != nil {
			return nil, canceled
		}
		return endpoint, err
	}
}

func setConnectResponseHook(transport *http.Transport) {
	original := transport.OnProxyConnectResponse
	transport.OnProxyConnectResponse = func(ctx context.Context, proxy *url.URL, req *http.Request, res *http.Response) error {
		var hookErr error
		if original != nil {
			response := *res
			hookErr = original(ctx, proxy, req, &response)
		}
		// net/http otherwise includes the proxy-supplied reason phrase in the error.
		status := res.StatusCode
		if status == http.StatusProxyAuthRequired {
			return &Error{Kind: KindAuth, StatusCode: status}
		}
		if status == http.StatusOK && hookErr == nil {
			return nil
		}
		failure := newError(KindNetwork, "", hookErr)
		failure.StatusCode = status
		return failure
	}
}
