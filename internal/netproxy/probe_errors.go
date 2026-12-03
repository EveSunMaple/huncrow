package netproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
)

// Error kinds reported by a connection test.
const (
	KindCanceled   = "canceled"
	KindTimeout    = "timeout"
	KindAuth       = "auth"
	KindHTTPStatus = "http_status"
	KindDNS        = "dns"
	KindTCP        = "tcp"
	KindTLS        = "tls"
	KindNetwork    = "network"
)

func classifyProbeStatus(targetScheme, proxyScheme string, status int) error {
	switch {
	case status >= 200 && status < 400:
		return nil
	case status == http.StatusProxyAuthRequired && targetScheme == "http" &&
		(proxyScheme == "http" || proxyScheme == "https"):
		return &Error{Kind: KindAuth, StatusCode: status}
	default:
		return &Error{Kind: KindHTTPStatus, StatusCode: status}
	}
}

func probeFailure(err error, scheme string, tlsFailed bool) *Error {
	if errors.Is(err, context.Canceled) {
		return newError(KindCanceled, "", err)
	}
	networkError, _ := errors.AsType[net.Error](err)
	if errors.Is(err, context.DeadlineExceeded) || networkError != nil && networkError.Timeout() {
		return newError(KindTimeout, "", err)
	}
	if diagnostic, ok := errors.AsType[*Error](err); ok {
		return diagnostic
	}
	if tlsFailed {
		return newError(KindTLS, "", err)
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return newError(KindDNS, "", err)
	}
	if operation, ok := errors.AsType[*net.OpError](err); ok {
		switch {
		case (scheme == "socks5" || scheme == "socks5h") && isSOCKSAuthRejected(operation):
			return newError(KindAuth, "", err)
		case operation.Op == "dial" || operation.Op == "proxyconnect":
			return newError(KindTCP, "", err)
		}
	}
	return newError(KindNetwork, "", err)
}

func isSOCKSAuthRejected(err *net.OpError) bool {
	if err.Op != "socks connect" {
		return false
	}
	// net/http wraps these two fixed SOCKS5 replies in *net.OpError.
	// Go 1.27 has no exported sentinel for either authentication failure.
	switch err.Err.Error() {
	case "username/password authentication failed", "no acceptable authentication methods":
		return true
	default:
		return false
	}
}
