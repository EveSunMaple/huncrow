package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const chatJSON = `{"choices":[{"message":{"content":"draft","reasoning_content":"hidden"},"finish_reason":"stop"}]}`
const responsesJSON = `{"status":"completed","output":[{"type":"reasoning","encrypted_content":"hidden","summary":[{"type":"summary_text","text":"hidden"}]},{"type":"message","content":[{"type":"output_text","text":"draft"}]}]}`
const anthropicJSON = `{"content":[{"type":"thinking","thinking":"hidden","signature":"hidden"},{"type":"text","text":"draft"}],"stop_reason":"end_turn"}`

func TestChatProtocol(t *testing.T) {
	stream := ": keepalive\r\n\r\n" + sse(
		`{"choices":[{"index":0,"delta":{"reasoning_content":"hidden","reasoning":"hidden"}}]}`,
		`{"choices":[{"index":1,"delta":{"content":"other choice"},"finish_reason":"stop"},{"index":0,"delta":{"content":"dra"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"ft"},"finish_reason":"stop"}]}`,
		`[DONE]`,
	)
	for _, tc := range []struct{ name, body, key, tokenField string }{
		{"SSE", stream, "chat-test-key", "max_completion_tokens"},
		{"JSON without authentication", " \n" + chatJSON, "", "max_tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := serveProtocol(t, "/gateway/v1/chat/completions", tc.body, func(h http.Header, payload map[string]any) {
				var auth string
				if tc.key != "" {
					auth = "Bearer " + tc.key
				}
				if h.Get("Authorization") != auth || h.Get("X-Api-Key") != "" || h.Get("X-Trace") != "kept" || h.Get("X-Bad") != "" {
					t.Errorf("unexpected request headers: %v", h)
				}
				want := map[string]any{
					"stream": true, "model": "override", tc.tokenField: float64(24), "reasoning_effort": "medium",
					"messages": []any{map[string]any{"role": "system", "content": "rules"}, map[string]any{"role": "user", "content": "diff"}},
				}
				assertPayload(t, payload, want)
			})
			client := Client{
				Format: FormatChat, BaseURL: server.URL + "/gateway/v1/", APIKey: tc.key, Model: "default", MaxTokens: 35,
				LegacyMaxTokens: tc.tokenField == "max_tokens",
				Headers: map[string]string{
					"authorization": "blocked", "x-API-key": "blocked", "X-Trace": "kept",
					"X-Bad": "bad\r\nvalue\x00", "X-Invalid\x00": "blocked",
				},
			}
			assertDraft(t, &client, TextRequest{Model: "override", System: "rules", User: "diff", Effort: EffortMedium, MaxTokens: 24})
		})
	}
}

func TestResponsesProtocol(t *testing.T) {
	final := `{"type":"response.completed","response":` + responsesJSON + `}`
	deltas := sse(
		`{"type":"response.reasoning_summary_text.delta","delta":"hidden"}`,
		`{"type":"response.output_text.delta","delta":"dra"}`,
		`{"type":"response.output_text.delta","delta":"ft"}`,
	)
	for _, tc := range []struct{ name, body string }{
		{"SSE deltas only", deltas + sse(`{"type":"response.completed","response":{"status":"completed","output":[]}}`)},
		{"SSE deltas and final", deltas + sse(final)}, {"SSE final only", sse(final)},
		{"SSE CR and multiline data", "event: response.completed\rdata: {\rdata: \"response\":" + responsesJSON + "}\r\r"},
		{"JSON", responsesJSON},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := serveProtocol(t, "/v1/responses", tc.body, func(h http.Header, payload map[string]any) {
				if h.Get("Authorization") != "Bearer responses-test-key" || h.Get("X-Api-Key") != "" {
					t.Errorf("unexpected request headers: %v", h)
				}
				assertPayload(t, payload, map[string]any{
					"stream": true, "model": "reasoner", "store": false, "instructions": "rules", "input": "diff",
					"reasoning": map[string]any{"effort": "none"}, "max_output_tokens": float64(36),
				})
			})
			client := Client{Format: FormatResponses, BaseURL: server.URL + "/v1", APIKey: "responses-test-key", Model: "reasoner", MaxTokens: 36}
			assertDraft(t, &client, TextRequest{System: "rules", User: "diff", Effort: EffortNone})
		})
	}
	t.Run("failed responses", testResponsesFailures)
}

func testResponsesFailures(t *testing.T) {
	const key = "responses-failure-test-key"
	for _, tc := range []struct{ name, body, detail string }{
		{"SSE failure", sse(`{"type":"response.failed","response":{"status":"failed","error":{"message":"denied ` + key + `"}}}`), "denied [redacted]"},
		{"JSON failed status", `{"status":"failed","error":null,"output":[]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := errorClient(t, http.StatusOK, tc.body)
			client.Format, client.APIKey = FormatResponses, key
			text, err := client.GenerateText(t.Context(), TextRequest{User: "diff"})
			var apiErr *APIError
			if text != "" || !errors.As(err, &apiErr) || apiErr.Status != 0 || apiErr.Truncated {
				t.Fatalf("GenerateText() = %q, %v, want a Responses APIError", text, err)
			}
			if apiErr.Message != tc.detail || apiErr.Detail() != tc.detail || strings.Contains(err.Error(), key) {
				t.Fatalf("error detail = %q, want %q with the key redacted", apiErr.Detail(), tc.detail)
			}
		})
	}
}

func TestAnthropicProtocol(t *testing.T) {
	stream := sse(
		`{"type":"message_start","message":{"content":[]}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","text":"hidden"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"hidden"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hidden"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"dra"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ft"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"stop_sequence"}}`,
	) + "event: message_stop\ndata: {}\n\n"
	for _, tc := range []struct{ name, body, version string }{
		{"SSE", stream, "2023-06-01"}, {"JSON", anthropicJSON, "2024-01-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := serveProtocol(t, "/v1/messages", tc.body, func(h http.Header, payload map[string]any) {
				if h.Get("Authorization") != "" || h.Get("X-Api-Key") != "anthropic-test-key" || h.Get("Anthropic-Version") != tc.version {
					t.Errorf("unexpected request headers: %v", h)
				}
				assertPayload(t, payload, map[string]any{
					"stream": true, "model": "claude", "system": "rules", "max_tokens": float64(DefaultAnthropicMaxTok),
					"messages":      []any{map[string]any{"role": "user", "content": "diff"}},
					"thinking":      map[string]any{"type": "adaptive", "display": "summarized"},
					"output_config": map[string]any{"effort": "xhigh"},
				})
			})
			client := Client{Format: FormatAnthropic, BaseURL: server.URL + "/v1", APIKey: "anthropic-test-key", Model: "claude"}
			if tc.version != "2023-06-01" {
				client.Headers = map[string]string{"anthropic-version": tc.version}
			}
			assertDraft(t, &client, TextRequest{System: "rules", User: "diff", Effort: EffortXHigh})
		})
	}
}

func TestEffortMapping(t *testing.T) {
	for _, protocol := range []struct{ format, path, body string }{
		{FormatChat, "/chat/completions", chatJSON}, {FormatResponses, "/responses", responsesJSON}, {FormatAnthropic, "/messages", anthropicJSON},
	} {
		for _, effort := range []string{"", EffortNone, EffortLow, EffortMedium, EffortHigh, EffortXHigh} {
			t.Run(fmt.Sprintf("%s/%q", protocol.format, effort), func(t *testing.T) {
				server := serveProtocol(t, protocol.path, protocol.body, func(h http.Header, payload map[string]any) {
					if h.Get("Authorization") != "" || h.Get("X-Api-Key") != "" {
						t.Errorf("sent an authentication header without a key: %v", h)
					}
					assertEffort(t, protocol.format, effort, payload)
				})
				client := Client{Format: protocol.format, BaseURL: server.URL, Model: "model"}
				assertDraft(t, &client, TextRequest{User: "diff", Effort: effort})
			})
		}
	}
}

func assertEffort(t *testing.T, format, effort string, payload map[string]any) {
	t.Helper()
	anyEffort := make(map[string]any)
	for _, field := range []string{"reasoning_effort", "reasoning", "thinking", "output_config"} {
		if value, exists := payload[field]; exists {
			anyEffort[field] = value
		}
	}
	want := make(map[string]any)
	if effort != "" {
		switch format {
		case FormatChat:
			want["reasoning_effort"] = effort
		case FormatResponses:
			want["reasoning"] = map[string]any{"effort": effort}
		case FormatAnthropic:
			if effort != EffortNone {
				want["thinking"] = map[string]any{"type": "adaptive", "display": "summarized"}
				want["output_config"] = map[string]any{"effort": effort}
			}
		}
	}
	assertPayload(t, anyEffort, want)
}

func serveProtocol(t *testing.T, path, body string, inspect func(http.Header, map[string]any)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		inspect(r.Header, payload)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func sse(data ...string) string {
	return "data: " + strings.Join(data, "\n\ndata: ") + "\n\n"
}

func assertPayload(t *testing.T, got, want map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %#v, want %#v", got, want)
	}
}

func assertDraft(t *testing.T, client *Client, req TextRequest) {
	t.Helper()
	if got, err := client.GenerateText(t.Context(), req); err != nil || got != "draft" {
		t.Fatalf("GenerateText() = %q, %v", got, err)
	}
}
