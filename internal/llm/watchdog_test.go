package llm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func testWatchdogResponseCompletion(t *testing.T) {
	const idle = 20 * time.Millisecond
	for _, tc := range []struct {
		name, body  string
		status      int
		lengthLimit int
	}{
		{"SSE completion before EOF", sse(`{"choices":[{"delta":{"content":"draft"},"finish_reason":"stop"}]}`), http.StatusOK, 0},
		{"HTTP error", `{"error":{"message":"denied"}}`, http.StatusUnauthorized, 0},
		{"oversized Content-Length", chatJSON, http.StatusOK, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
					body := responseCloseFunc{Reader: strings.NewReader(tc.body), close: func() error {
						time.Sleep(2 * idle) // synctest advances virtual time.
						if cause := context.Cause(req.Context()); cause != nil {
							t.Errorf("request canceled during Body.Close: %v", cause)
						}
						return nil
					}}
					return &http.Response{StatusCode: tc.status, Body: body, ContentLength: int64(len(tc.body))}, nil
				})
				client := Client{BaseURL: "http://127.0.0.1", Model: "model", IdleTimeout: idle,
					MaxResponseBytes: tc.lengthLimit, HTTP: &http.Client{Transport: transport}}
				got, err := client.GenerateText(t.Context(), TextRequest{User: "diff"})
				switch {
				case tc.status == http.StatusUnauthorized:
					var apiErr *APIError
					if !errors.As(err, &apiErr) || apiErr.Status != tc.status {
						t.Fatalf("error = %v, want APIError with status %d", err, tc.status)
					}
				case tc.lengthLimit > 0:
					if err != ErrResponseTooLarge {
						t.Fatalf("error = %v, want ErrResponseTooLarge", err)
					}
				default:
					if err != nil || got != "draft" {
						t.Fatalf("GenerateText() = %q, %v", got, err)
					}
				}
			})
		})
	}
	t.Run("EOF before parsing", testWatchdogStopsAtEOF)
}

func testWatchdogStopsAtEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const idle = 20 * time.Millisecond
		client := Client{BaseURL: "http://127.0.0.1", IdleTimeout: idle, HTTP: &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(chatJSON))}, nil
			}),
		}}
		parseErr := errors.New("test parser error after EOF")
		err := client.request(t.Context(), http.MethodGet, "test", nil, nil, func(body *bufio.Reader) error {
			if _, err := io.ReadAll(body); err != nil {
				return err
			}
			time.Sleep(2 * idle) // Simulate processing the already-read body.
			return parseErr
		})
		if err != parseErr {
			t.Fatalf("request error = %v, want the parser error", err)
		}
	})
}

func testWatchdogResultPriority(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	requestCtx, cancel := context.WithCancelCause(ctx)
	cancel(ErrTimeout)
	client := Client{}
	if err := client.requestError(ctx, requestCtx, nil); err != nil {
		t.Fatalf("completed result returned %v after idle timeout", err)
	}
	if err := client.requestError(ctx, requestCtx, context.Canceled); err != ErrTimeout {
		t.Fatalf("failed result returned %v, want ErrTimeout", err)
	}
	stop()
	if err := client.requestError(ctx, requestCtx, nil); err != context.Canceled {
		t.Fatalf("request with canceled caller returned %v, want context.Canceled", err)
	}
}

func testWatchdogProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const idle = 20 * time.Millisecond
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body, stream := io.Pipe()
			context.AfterFunc(req.Context(), func() {
				body.CloseWithError(context.Cause(req.Context()))
			})
			go func() {
				defer stream.Close()
				for range 3 {
					if _, err := io.WriteString(stream, ": ping\n\n"); err != nil {
						return
					}
					time.Sleep(idle / 2)
				}
				io.WriteString(stream, sse(`{"choices":[{"delta":{"content":"draft"},"finish_reason":"stop"}]}`))
			}()
			return &http.Response{StatusCode: http.StatusOK, Body: body, ContentLength: -1}, nil
		})
		client := Client{BaseURL: "http://127.0.0.1", Model: "model", IdleTimeout: idle, HTTP: &http.Client{Transport: transport}}
		started := time.Now()
		assertDraft(t, &client, TextRequest{User: "diff"})
		if elapsed := time.Since(started); elapsed <= idle {
			t.Fatalf("response used %v of virtual time, want more than the idle interval %v", elapsed, idle)
		}
	})
}

type responseCloseFunc struct {
	io.Reader
	close func() error
}

func (b responseCloseFunc) Close() error { return b.close() }
