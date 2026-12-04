package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

// ValidateBaseURL checks that raw is an HTTP(S) endpoint without userinfo.
func ValidateBaseURL(raw string) error {
	_, err := parseBaseURL(raw)
	return err
}

func parseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, ErrBaseURL
	}
	return u, nil
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, payload []byte, read func(*bufio.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, err := parseBaseURL(c.BaseURL)
	if err != nil {
		return err
	}
	if c.MaxResponseBytes < 0 || c.IdleTimeout < 0 {
		return ErrProtocol
	}
	endpoint := base.JoinPath(path)
	endpoint.Fragment, endpoint.RawFragment = "", ""
	if len(query) > 0 {
		params := endpoint.Query()
		for key, values := range query {
			params[key] = values
		}
		endpoint.RawQuery = params.Encode()
	}
	requestCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(requestCtx, method, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return c.requestError(ctx, requestCtx, err)
	}
	c.setHeaders(req.Header, method)
	client, err := c.httpClient(ctx, base)
	if err != nil {
		return c.requestError(ctx, requestCtx, err)
	}
	if c.Proxy != nil {
		defer client.CloseIdleConnections()
	}
	err = c.exchange(client, req, cancel, read)
	return c.requestError(ctx, requestCtx, err)
}

func (c *Client) exchange(client *http.Client, req *http.Request, cancel context.CancelCauseFunc, read func(*bufio.Reader) error) error {
	var watch *idleWatch
	if c.IdleTimeout > 0 {
		watch = startIdleWatch(c.IdleTimeout, cancel)
	}
	resp, err := client.Do(req)
	if err != nil {
		watch.stop()
		return err
	}
	defer resp.Body.Close()
	defer watch.stop() // Stop before Close, including when a stream ends before EOF.
	limit := c.MaxResponseBytes
	if limit == 0 {
		limit = DefaultMaxResponseBytes
	}
	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	if success && resp.ContentLength > int64(limit) {
		return ErrResponseTooLarge
	}
	body := &responseReader{body: http.MaxBytesReader(nil, resp.Body, int64(limit)), watch: watch}
	if !success {
		return readHTTPError(resp.StatusCode, body)
	}
	err = read(bufio.NewReader(body))
	if body.overLimit {
		return ErrResponseTooLarge
	}
	return err
}

func (c *Client) httpClient(ctx context.Context, base *url.URL) (*http.Client, error) {
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if len(via) > 10 || u.User != nil || u.Scheme != base.Scheme ||
			!strings.EqualFold(u.Hostname(), base.Hostname()) || effectivePort(u) != effectivePort(base) {
			return errors.New("llm: redirect rejected")
		}
		return nil
	}}
	if c.HTTP != nil {
		client.Transport = c.HTTP.Transport
	}
	if c.Proxy != nil {
		return c.Proxy.Current().Client(ctx, client)
	}
	return client, nil
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return strings.TrimLeft(port, "0")
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (c *Client) setHeaders(h http.Header, method string) {
	h.Set("Accept", "application/json")
	if method == http.MethodPost {
		h.Set("Content-Type", "application/json")
		h.Set("Accept", "text/event-stream, application/json")
	}
	if c.format() == FormatAnthropic {
		h.Set("Anthropic-Version", "2023-06-01")
	}
	for name, value := range c.Headers {
		if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "X-Api-Key") ||
			!validHeaderName(name) || strings.ContainsAny(value, "\r\n\x00") {
			continue
		}
		h.Set(name, value)
	}
	if c.APIKey == "" {
		return
	}
	if c.format() == FormatAnthropic {
		h.Set("X-Api-Key", c.APIKey)
	} else {
		h.Set("Authorization", "Bearer "+c.APIKey)
	}
}

func validHeaderName(name string) bool {
	const extra = "!#$%&'*+-.^_`|~"
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(extra, r)) {
			return false
		}
	}
	return name != ""
}

func (c *Client) requestError(ctx, requestCtx context.Context, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if err == nil {
		return nil
	}
	if context.Cause(requestCtx) == ErrTimeout {
		return ErrTimeout
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		sanitized := *apiErr
		sanitized.Message = scrub(apiErr.Message, c.APIKey)
		return &sanitized
	}
	var proxyErr *netproxy.Error
	if c.Proxy != nil && errors.As(err, &proxyErr) {
		// netproxy supplies sanitized diagnostics and typed route failures.
		return proxyErr
	}
	switch err {
	case ErrBaseURL, ErrModelRequired, ErrEmptyText, ErrTextTooLarge, ErrResponseTooLarge,
		ErrProtocol, ErrIncompleteResponse, ErrTokenLimit, ErrRefused, ErrTimeout,
		ErrSecretNotFound, ErrKeyStoreUnavailable:
		return err // Static package errors have no data from the request or response.
	}
	original := err.Error()
	if message := scrub(original, c.APIKey); message != original {
		return errors.New(message)
	}
	return err
}

func scrub(message, key string) string {
	if key == "" {
		return message
	}
	encoded, _ := json.Marshal(key)
	forms := []string{key, url.QueryEscape(key), url.PathEscape(key), string(encoded[1 : len(encoded)-1])}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, len(forms)*2)
	for _, form := range forms {
		pairs = append(pairs, form, "[redacted]")
	}
	return strings.NewReplacer(pairs...).Replace(message)
}

func readHTTPError(status int, reader io.Reader) error {
	body, err := io.ReadAll(reader)
	result := &APIError{Status: status, Truncated: err != nil}
	// A truncated body may split a credential in the middle.
	if err == nil {
		var failure struct {
			Error   json.RawMessage `json:"error"`
			Message string          `json:"message"`
		}
		if json.Unmarshal(body, &failure) == nil {
			result.Message = errorMessage(failure.Error, failure.Message)
		}
		if result.Message == "" {
			result.Message = string(body)
		}
	}
	return result
}

type responseReader struct {
	body      io.Reader
	watch     *idleWatch
	overLimit bool
}

func (r *responseReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err != nil {
		r.watch.stop() // Stop at EOF before JSON decoding or other processing.
	} else if n > 0 && r.watch != nil {
		r.watch.progress()
	}
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) {
		r.overLimit = true
		return n, ErrResponseTooLarge
	}
	return n, err
}

type idleWatch struct {
	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	interval time.Duration
	stopped  bool
}

func startIdleWatch(interval time.Duration, cancel context.CancelCauseFunc) *idleWatch {
	w := &idleWatch{interval: interval, deadline: time.Now().Add(interval)}
	w.mu.Lock()
	w.timer = time.AfterFunc(interval, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.stopped {
			return
		}
		if remaining := time.Until(w.deadline); remaining > 0 {
			w.timer.Reset(remaining)
		} else {
			cancel(ErrTimeout)
		}
	})
	w.mu.Unlock()
	return w
}

func (w *idleWatch) progress() {
	w.mu.Lock()
	w.deadline = time.Now().Add(w.interval)
	w.mu.Unlock()
}

func (w *idleWatch) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopped = true
	w.timer.Stop()
	w.mu.Unlock()
}
