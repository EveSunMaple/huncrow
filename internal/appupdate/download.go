package appupdate

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const noRetry time.Duration = -1

// Open streams an archive or delta named by a manifest. The caller must close it.
func (s *Source) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !secureURL(u) {
		return nil, ErrHTTPS
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := s.proxy.Client(ctx, s.base)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		body, wait, err := s.get(ctx, client, rawURL)
		if err == nil {
			return body, nil
		}
		if wait == noRetry || attempt == len(s.retries) {
			client.CloseIdleConnections()
			return nil, err
		}
		select {
		case <-ctx.Done():
			client.CloseIdleConnections()
			return nil, ctx.Err()
		case <-time.After(max(wait, s.retries[attempt])):
		}
	}
}

func (s *Source) get(ctx context.Context, client *http.Client, rawURL string) (io.ReadCloser, time.Duration, error) {
	reqCtx, cancel := context.WithCancelCause(ctx)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel(nil)
		return nil, noRetry, ErrHTTPS
	}
	req.Header.Set("User-Agent", "mygo-updater")
	resp, err := client.Do(req)
	if err != nil {
		cancel(nil)
		if ctx.Err() != nil {
			return nil, noRetry, ctx.Err()
		}
		wait, err := requestFailure(err)
		return nil, wait, err
	}
	if resp.StatusCode == http.StatusOK {
		body := &stallBody{
			body: resp.Body, ctx: reqCtx, cancel: cancel,
			timeout: s.stallTimeout, closeIdle: client.CloseIdleConnections,
		}
		body.watch()
		return body, 0, nil
	}
	cancel(nil)
	resp.Body.Close()
	return nil, retryDelay(resp.StatusCode, resp.Header.Get("Retry-After")),
		HTTPStatusError(resp.StatusCode)
}

func requestFailure(err error) (time.Duration, error) {
	if failure, ok := errors.AsType[*url.Error](err); ok {
		err = failure.Err
	}
	switch {
	case errors.Is(err, ErrHTTPS):
		return noRetry, ErrHTTPS
	case errors.Is(err, ErrRedirects):
		return noRetry, ErrRedirects
	case errors.Is(err, context.Canceled):
		return noRetry, context.Canceled
	}
	if failure, ok := errors.AsType[*netproxy.Error](err); ok {
		switch failure.Kind {
		case netproxy.KindCredentialMissing, netproxy.KindCredentialUnavailable, netproxy.KindAuth:
			return noRetry, failure
		default:
			return 0, failure
		}
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return noRetry, &downloadError{ErrTLS, err}
	}
	if operation, ok := errors.AsType[*net.OpError](err); ok && operation.Op == "socks connect" {
		// Go reports SOCKS5 authentication failures as fixed protocol errors.
		switch operation.Err.Error() {
		case "username/password authentication failed", "no acceptable authentication methods":
			return noRetry, &netproxy.Error{Kind: netproxy.KindAuth}
		}
	}
	if network, ok := errors.AsType[net.Error](err); ok && network.Timeout() {
		return 0, &downloadError{ErrTimeout, err}
	}
	return 0, &downloadError{ErrNetwork, err}
}

func retryDelay(status int, header string) time.Duration {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		seconds, err := strconv.Atoi(strings.TrimSpace(header))
		if err != nil || seconds <= 0 {
			return 0
		}
		return time.Duration(min(seconds, 30)) * time.Second
	default:
		return noRetry
	}
}

type stallBody struct {
	body      io.ReadCloser
	ctx       context.Context
	cancel    context.CancelCauseFunc
	closeIdle func()
	timeout   time.Duration

	mu       sync.Mutex
	timer    *time.Timer
	lastRead time.Time
	closed   bool
}

func (b *stallBody) watch() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastRead = time.Now()
	b.timer = time.AfterFunc(b.timeout, b.check)
}

func (b *stallBody) check() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if wait := b.timeout - time.Since(b.lastRead); wait > 0 {
		b.timer.Reset(wait)
		return
	}
	b.cancel(ErrStalled)
}

func (b *stallBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.mu.Lock()
		b.lastRead = time.Now()
		b.mu.Unlock()
	}
	if err == nil {
		return n, err
	}
	if cause := context.Cause(b.ctx); cause == ErrStalled || cause != nil && err != io.EOF {
		return n, cause
	}
	if err == io.EOF {
		return n, err
	}
	return n, &downloadError{ErrNetwork, err}
}

func (b *stallBody) Close() error {
	b.mu.Lock()
	b.closed = true
	b.timer.Stop()
	b.mu.Unlock()
	b.cancel(nil)
	defer b.closeIdle()
	if err := b.body.Close(); err != nil {
		return &downloadError{ErrNetwork, err}
	}
	return nil
}
