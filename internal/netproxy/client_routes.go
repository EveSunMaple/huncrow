package netproxy

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
)

// systemTransport resolves the proxy before net/http can reuse a cached HTTP/2
// connection. Each proxy URL, including its credentials, owns a separate pool.
type systemTransport struct {
	template   *http.Transport
	mu         sync.Mutex
	transports map[string]*http.Transport
}

func (t *systemTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.Header == nil || req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return t.template.RoundTrip(req)
	}
	proxy, err := t.template.Proxy(req)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return t.transportFor(proxy).RoundTrip(req)
}

func (t *systemTransport) transportFor(proxy *url.URL) *http.Transport {
	key := ""
	if proxy != nil {
		key = proxy.String()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	transport := t.transports[key]
	if transport == nil {
		transport = t.template.Clone()
		transport.Proxy = nil
		if proxy != nil {
			transport.Proxy = func(*http.Request) (*url.URL, error) {
				endpoint := *proxy
				return &endpoint, nil
			}
		}
		t.transports[key] = transport
	}
	return transport
}

func (t *systemTransport) CloseIdleConnections() {
	t.mu.Lock()
	transports := slices.Collect(maps.Values(t.transports))
	t.mu.Unlock()
	for _, transport := range transports {
		transport.CloseIdleConnections()
	}
}
