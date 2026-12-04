package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSecurityAndErrors(t *testing.T) {
	t.Run("base URL", testBaseURL)
	t.Run("HTTP and stream errors", testAPIErrorRedaction)
	t.Run("network error", testNetworkRedaction)
	t.Run("redirects", testRedirects)
	t.Run("body and output limits", testReadLimits)
	t.Run("protocol failures", testProtocolFailures)
	t.Run("watchdog", testWatchdog)
	t.Run("watchdog response completion", testWatchdogResponseCompletion)
	t.Run("watchdog result priority", testWatchdogResultPriority)
	t.Run("watchdog renewed by response chunks", testWatchdogProgress)
}

func testBaseURL(t *testing.T) {
	for _, raw := range []string{"", "https://", "https://:80", "//host", "ws://host", "https:opaque", "https://user:password@host", "http://a\r\n"} {
		if err := ValidateBaseURL(raw); !errors.Is(err, ErrBaseURL) {
			t.Errorf("ValidateBaseURL(%q) = %v", raw, err)
		}
	}
	for _, raw := range []string{"http://localhost:80/v1", "https://[::1]/api", "HTTPS://HOST/v1"} {
		if err := ValidateBaseURL(raw); err != nil {
			t.Errorf("ValidateBaseURL(%q) = %v", raw, err)
		}
	}
}

func testAPIErrorRedaction(t *testing.T) {
	const key = "llm-test-key/+!"
	message := key + "\n\t" + url.QueryEscape(key) + " " + strings.Repeat("字", 350)
	for _, status := range []int{401, 403, 429, 500, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			raw := fmt.Sprintf(`{"error":{"message":%q}}`, message)
			var statusWant = status
			if status == http.StatusOK {
				raw = sse(raw)
				statusWant = 0
			}
			client := errorClient(t, status, raw)
			client.APIKey = key
			_, err := client.GenerateText(t.Context(), TextRequest{User: "diff"})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != statusWant || apiErr.Truncated {
				t.Fatalf("GenerateText error = %v, want APIError with status %d", err, statusWant)
			}
			for _, value := range []string{err.Error(), apiErr.Detail(), apiErr.Message} {
				if strings.Contains(value, key) || strings.Contains(value, url.QueryEscape(key)) || !strings.Contains(value, "[redacted]") {
					t.Errorf("incorrectly scrubbed: %q", value)
				}
			}
			if detail := apiErr.Detail(); strings.ContainsAny(detail, "\r\n\t") || utf8.RuneCountInString(detail) != 300 {
				t.Errorf("invalid detail: %q", detail)
			}
		})
	}
	client := errorClient(t, 401, "credential="+key+strings.Repeat("x", 64))
	client.APIKey, client.MaxResponseBytes = key, 22
	_, err := client.GenerateText(t.Context(), TextRequest{User: "diff"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.Truncated || apiErr.Status != 401 || apiErr.Detail() != "" {
		t.Fatalf("truncated error = %#v, want HTTP 401 with no exposed body", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testNetworkRedaction(t *testing.T) {
	const key = "fake-network-key /+"
	client := Client{
		BaseURL: "http://127.0.0.1/v1?diagnostic=" + url.QueryEscape(key), Model: "model", APIKey: key,
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("synthetic connection failure for %s: %w", r.Header.Get("Authorization"), ErrProtocol)
		})},
	}
	_, err := client.GenerateText(t.Context(), TextRequest{User: "test"})
	if err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), url.QueryEscape(key)) || !strings.Contains(err.Error(), "synthetic connection failure") {
		t.Fatalf("network error = %v", err)
	}
}

func testRedirects(t *testing.T) {
	const key = "redirect-test-key/+"
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("cross-origin destination received a request")
	}))
	t.Cleanup(target.Close)
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cross/chat/completions":
			http.Redirect(w, r, target.URL+"/next?key="+url.QueryEscape(key), http.StatusTemporaryRedirect)
		case "/down/chat/completions":
			http.Redirect(w, r, "http://"+r.Host+"/next", http.StatusTemporaryRedirect)
		case "/same/chat/completions":
			http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
		case "/loop/chat/completions":
			http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
		case "/next":
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key {
				t.Errorf("same-origin redirect lost the method or authorization: %v", r)
			}
			fmt.Fprint(w, chatJSON)
		default:
			t.Errorf("unexpected redirect path %q", r.URL.Path)
		}
	}))
	t.Cleanup(source.Close)
	client := Client{APIKey: key, Model: "model", HTTP: source.Client()}
	client.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error {
		t.Error("caller redirect policy should not be reused")
		return nil
	}
	for _, path := range []string{"/cross", "/down", "/loop"} {
		client.BaseURL = source.URL + path
		_, err := client.GenerateText(t.Context(), TextRequest{User: "test"})
		if err == nil || !strings.Contains(err.Error(), "redirect rejected") || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), url.QueryEscape(key)) {
			t.Errorf("redirect %s error = %v", path, err)
		}
	}
	client.BaseURL = source.URL + "/same"
	assertDraft(t, &client, TextRequest{User: "test"})
	base, _ := parseBaseURL("https://EXAMPLE.test/v1")
	redirectClient, _ := client.httpClient(t.Context(), base)
	req, _ := http.NewRequest(http.MethodGet, "https://example.test:0443/next", nil)
	if err := redirectClient.CheckRedirect(req, make([]*http.Request, 10)); err != nil {
		t.Errorf("same effective origin at ten redirects: %v", err)
	}
	if err := redirectClient.CheckRedirect(req, make([]*http.Request, 11)); err == nil {
		t.Error("allowed an eleventh redirect")
	}
}

func testReadLimits(t *testing.T) {
	largeText := fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`, strings.Repeat("a", DefaultMaxOutputBytes+1))
	for _, tc := range []struct {
		name, body string
		limit      int
		want       error
	}{
		{"JSON response", chatJSON + strings.Repeat(" ", 100), 128, ErrResponseTooLarge},
		{"SSE response", sse(strings.Repeat("a", 80)), 64, ErrResponseTooLarge},
		{"default response limit", ":" + strings.Repeat("a", DefaultMaxResponseBytes) + "\n\n", 0, ErrResponseTooLarge},
		{"SSE default text limit", sse(largeText), 0, ErrTextTooLarge},
		{"JSON custom text limit in bytes", strings.Replace(chatJSON, "draft", "你好", 1), 0, ErrTextTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := errorClient(t, 200, tc.body)
			client.APIKey = "llm"
			client.MaxResponseBytes = tc.limit
			if tc.name == "JSON custom text limit in bytes" {
				client.MaxOutputBytes = 5
			}
			if text, err := client.GenerateText(t.Context(), TextRequest{User: "diff"}); !errors.Is(err, tc.want) || text != "" {
				t.Fatalf("GenerateText() = %q, %v, want %v", text, err, tc.want)
			}
		})
	}
	client := errorClient(t, 200, chatJSON)
	client.MaxResponseBytes, client.MaxOutputBytes = len(chatJSON), len("draft")
	assertDraft(t, client, TextRequest{User: "diff"})
}

func testProtocolFailures(t *testing.T) {
	for _, tc := range []struct {
		name, format, body string
		want               error
	}{
		{"missing finish", FormatChat, sse(`{"choices":[{"delta":{"content":"partial"}}]}`, "[DONE]"), ErrIncompleteResponse},
		{"truncated final event", FormatChat, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n", ErrIncompleteResponse},
		{"bad SSE JSON", FormatChat, sse(`{oops`), ErrProtocol},
		{"bad JSON", FormatResponses, `{oops`, ErrProtocol},
		{"empty success", FormatChat, strings.Replace(chatJSON, "draft", "  ", 1), ErrEmptyText},
		{"length", FormatChat, sse(`{"choices":[{"finish_reason":"length"}]}`), ErrTokenLimit},
		{"content filter", FormatChat, `{"choices":[{"finish_reason":"content_filter"}]}`, ErrRefused},
		{"responses incomplete", FormatResponses, sse(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`), ErrTokenLimit},
		{"responses incomplete from content filter", FormatResponses, sse(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}}`), ErrRefused},
		{"responses refusal item", FormatResponses, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"declined"}]}]}`, ErrRefused},
		{"responses refusal stream", FormatResponses, sse(`{"type":"response.refusal.delta","delta":"declined"}`), ErrRefused},
		{"anthropic max tokens", FormatAnthropic, `{"stop_reason":"max_tokens"}`, ErrTokenLimit},
		{"anthropic refusal", FormatAnthropic, sse(`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`, `{"type":"message_stop"}`), ErrRefused},
		{"anthropic missing message stop", FormatAnthropic, sse(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`), ErrIncompleteResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := errorClient(t, 200, tc.body)
			client.APIKey = "llm"
			client.Format = tc.format
			if text, err := client.GenerateText(t.Context(), TextRequest{User: "diff"}); !errors.Is(err, tc.want) || text != "" {
				t.Fatalf("GenerateText() = %q, %v, want %v", text, err, tc.want)
			}
		})
	}
	if !errors.Is(ErrTokenLimit, ErrIncompleteResponse) {
		t.Fatal("ErrTokenLimit should wrap ErrIncompleteResponse")
	}
}

func errorClient(t *testing.T, status int, body string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return &Client{BaseURL: server.URL, Model: "model"}
}

func testWatchdog(t *testing.T) {
	for _, stage := range []string{"awaiting headers", "awaiting first body byte", "between events"} {
		t.Run(stage, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				if stage != "awaiting headers" {
					w.WriteHeader(http.StatusOK)
					if stage == "between events" {
						fmt.Fprint(w, sse(`{"choices":[{"delta":{"content":"partial"}}]}`))
					}
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			t.Cleanup(server.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			client := Client{BaseURL: server.URL, Model: "model", IdleTimeout: 25 * time.Millisecond}
			if _, err := client.GenerateText(ctx, TextRequest{User: "diff"}); !errors.Is(err, ErrTimeout) || ctx.Err() != nil {
				t.Fatalf("GenerateText() error = %v, caller context = %v", err, ctx.Err())
			}
		})
	}
	t.Run("caller cancellation", func(t *testing.T) {
		started := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			fmt.Fprint(w, ": ping\n\n")
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		client := Client{BaseURL: server.URL, Model: "model"}
		result := make(chan error, 1)
		go func() {
			_, err := client.GenerateText(ctx, TextRequest{User: "diff"})
			result <- err
		}()
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
			t.Fatal("request did not reach the server")
		}
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("GenerateText() error = %v, want context.Canceled", err)
			}
		case <-time.After(time.Second):
			t.Fatal("request did not stop after caller cancellation")
		}
	})
}
