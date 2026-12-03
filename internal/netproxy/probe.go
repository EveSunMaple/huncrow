package netproxy

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

const probeTimeout = 10 * time.Second

// ProbeResult describes the route and first HTTP status observed by Test.
type ProbeResult struct {
	Route      Route
	StatusCode int
	Elapsed    time.Duration
}

// Test checks an unsaved draft with one HEAD request within ten seconds.
// It reads a stored password only when the selected route requires it.
func (s *Service) Test(ctx context.Context, draft Draft) (ProbeResult, error) {
	return s.test(ctx, draft, nil)
}

func (s *Service) test(ctx context.Context, draft Draft, base *http.Transport) (result ProbeResult, err error) {
	start := time.Now()
	defer func() { result.Elapsed = time.Since(start) }()
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, probeFailure(err, "", false)
	}

	current := s.latest()
	config, err := current.prepareDraft(draft)
	if err != nil {
		return result, err
	}
	state := &snapshotState{config: config, options: &s.options}
	if config.CredentialRef != "" {
		state.credentialKey = current.credentialKey
	}
	return testProxyRequest(ctx, Snapshot{state: state}, draft.Password, base)
}

func testProxyRequest(ctx context.Context, snapshot Snapshot, password []byte, base *http.Transport) (ProbeResult, error) {
	var result ProbeResult
	var tlsFailed atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			tlsFailed.Store(err != nil)
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, snapshot.state.config.TestURL, nil)
	if err != nil {
		return result, newError(KindConfig, "testURL", err)
	}
	var baseClient *http.Client
	if base != nil {
		baseClient = &http.Client{Transport: base}
	}
	var scheme string
	client, err := snapshot.client(ctx, baseClient, password, func(route Route, proxyScheme string) {
		result.Route, scheme = route, proxyScheme
	})
	if err != nil {
		return result, probeFailure(err, scheme, tlsFailed.Load())
	}
	defer client.CloseIdleConnections()
	transport := client.Transport.(*http.Transport)
	transport.DisableKeepAlives = true
	if dial := transport.DialContext; dial != nil {
		transport.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
			// The standard transport detaches dial cancellation for connection
			// reuse. This transport is only used by this probe.
			return dial(ctx, network, address)
		}
	}

	// A single round trip also preserves a redirect with a malformed Location.
	response, err := transport.RoundTrip(req)
	if response != nil {
		defer response.Body.Close()
		result.StatusCode = response.StatusCode
	}
	if canceled := ctx.Err(); canceled != nil {
		return result, probeFailure(canceled, scheme, false)
	}
	if err != nil {
		failure := probeFailure(err, scheme, tlsFailed.Load())
		result.StatusCode = failure.StatusCode
		return result, failure
	}
	return result, classifyProbeStatus(req.URL.Scheme, scheme, result.StatusCode)
}
