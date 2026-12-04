package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/netproxy"
)

func TestListModelsAndProbe(t *testing.T) {
	t.Run("listing shapes and filtering", testModelShapes)
	t.Run("Anthropic pagination", testModelPagination)
	t.Run("sorting and size limit", testModelLimit)
	t.Run("probe", testProbe)
}

func testModelShapes(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"OpenAI data", `{"data":[{"id":"z-chat"},{"id":"a-chat"},{"id":"a-chat"},{"id":"text-DAVINCI-003"}]}`},
		{"models", `{"models":[{"name":"z-chat"},"a-chat","bge-reranker","gpt-image-1"]}`},
		{"bare array", `["z-chat","a-chat","a-chat","text-embedding-3-large","whisper-1","tts-1","veo-3","omni-moderation-latest"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer model-list-key" {
					t.Errorf("unexpected model request: %s %s %v", r.Method, r.URL, r.Header)
				}
				fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(server.Close)
			client := Client{BaseURL: server.URL + "/v1", APIKey: "model-list-key"}
			assertModels(t, &client, []string{"a-chat", "z-chat"})
		})
	}
	for _, body := range []string{`{malformed`, `{}`, `null`} {
		if _, err := errorClient(t, 200, body).ListModels(t.Context()); !errors.Is(err, ErrProtocol) {
			t.Errorf("ListModels for %q error = %v", body, err)
		}
	}
}

func testModelPagination(t *testing.T) {
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.URL.Query().Get("limit") != "1000" ||
			r.Header.Get("X-Api-Key") != "test-anthropic-key" || r.Header.Get("Anthropic-Version") != "2023-06-01" {
			t.Errorf("unexpected Anthropic model request: %s %s %v", r.Method, r.URL, r.Header)
		}
		page := pages.Add(1)
		cursor := r.URL.Query().Get("after_id")
		if page == 1 && cursor != "" || page > 1 && cursor != fmt.Sprintf("previous/page+%02d", page-1) {
			t.Errorf("page %d has unexpected cursor %q", page, cursor)
		}
		fmt.Fprintf(w, `{"data":[{"id":"claude-%02d"},{"id":"claude-01"}],"has_more":true,"last_id":"previous/page+%02d"}`, page, page)
	}))
	t.Cleanup(server.Close)
	client := Client{Format: FormatAnthropic, BaseURL: server.URL + "/v1?after_id=stale", APIKey: "test-anthropic-key"}
	want := []string{"claude-01", "claude-02", "claude-03", "claude-04", "claude-05", "claude-06", "claude-07", "claude-08", "claude-09", "claude-10"}
	assertModels(t, &client, want)
	if pages.Load() != 10 {
		t.Fatalf("fetched %d pages, want 10", pages.Load())
	}
	client.BaseURL = errorClient(t, 200, `{"data":[],"has_more":true,"last_id":"repeat"}`).BaseURL
	if _, err := client.ListModels(t.Context()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("repeated cursor error = %v, want ErrProtocol", err)
	}
	client.BaseURL = errorClient(t, 200, `{"data":["claude"],"has_more":false}`).BaseURL
	assertModels(t, &client, []string{"claude"})
}

func testModelLimit(t *testing.T) {
	var input, want []string
	for i := MaxModels + 10; i >= 1; i-- {
		input = append(input, fmt.Sprintf("test-chat-%04d", i))
	}
	input = append(input, input...)
	for i := 1; i <= MaxModels; i++ {
		want = append(want, fmt.Sprintf("test-chat-%04d", i))
	}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	assertModels(t, errorClient(t, 200, string(body)), want)
}

func assertModels(t *testing.T, client *Client, want []string) {
	t.Helper()
	models, err := client.ListModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(models, want) {
		if len(want) > 20 {
			t.Fatalf("unexpected model list: got %d models, want %d sorted unique models", len(models), len(want))
		}
		t.Fatalf("ListModels() = %v, want %v", models, want)
	}
}

func testProbe(t *testing.T) {
	server := serveProtocol(t, "/messages", sse(
		`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, `{"type":"message_stop"}`,
	), func(_ http.Header, payload map[string]any) {
		assertPayload(t, payload, map[string]any{
			"model": "probe-model", "stream": true, "max_tokens": float64(16),
			"messages": []any{map[string]any{"role": "user", "content": "ping"}},
		})
	})
	client := Client{Format: FormatAnthropic, BaseURL: server.URL, Model: "probe-model", MaxTokens: 128}
	for _, key := range []string{"token", "llm"} {
		client.APIKey = key
		_, err := client.GenerateText(t.Context(), TextRequest{User: "ping", MaxTokens: 16})
		if err != ErrTokenLimit || !errors.Is(err, ErrIncompleteResponse) {
			t.Errorf("GenerateText with %q: got %v, want ErrTokenLimit wrapping ErrIncompleteResponse", key, err)
		}
		if err := client.Test(t.Context()); err != nil {
			t.Errorf("Anthropic probe with %q: %v", key, err)
		}
	}
	server = serveProtocol(t, "/chat/completions", chatJSON, func(_ http.Header, payload map[string]any) {
		assertPayload(t, payload, map[string]any{
			"model": "probe-model", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "ping"}},
		})
	})
	client = Client{BaseURL: server.URL, Model: "probe-model"}
	if err := client.Test(t.Context()); err != nil {
		t.Fatalf("Chat probe: %v", err)
	}
	for _, status := range []int{401, 403, 404, 500} {
		var apiErr *APIError
		if err := errorClient(t, status, "probe denied").Test(t.Context()); !errors.As(err, &apiErr) || apiErr.Status != status {
			t.Errorf("probe error = %v, want HTTP %d", err, status)
		}
	}
	if err := errorClient(t, 200, "{invalid").Test(t.Context()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("probe error = %v, want ErrProtocol", err)
	}
	client.Model = ""
	if err := client.Test(t.Context()); !errors.Is(err, ErrModelRequired) {
		t.Fatalf("probe error = %v, want ErrModelRequired", err)
	}
}

func TestProxyIntegration(t *testing.T) {
	var proxyCalls, directCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		if !r.URL.IsAbs() || r.URL.Host != "ai.example.test" || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected proxy target: %s", r.URL)
		}
		fmt.Fprint(w, chatJSON)
	}))
	t.Cleanup(proxy.Close)
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCalls.Add(1)
		if r.URL.IsAbs() || r.Host != "ai.example.test" || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected direct target: %s %s", r.Host, r.URL)
		}
		fmt.Fprint(w, chatJSON)
	}))
	t.Cleanup(direct.Close)
	path := filepath.Join(t.TempDir(), "settings.json")
	writeProxyConfig(t, path, proxy.Listener.Addr(), false)
	service, err := netproxy.New(netproxy.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		switch address {
		case "ai.example.test:80":
			address = direct.Listener.Addr().String()
		case proxy.Listener.Addr().String():
		default:
			return nil, fmt.Errorf("unexpected dial target: %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
	client := Client{BaseURL: "http://ai.example.test/v1", Model: "model", Proxy: service, HTTP: &http.Client{Transport: transport}}
	assertDraft(t, &client, TextRequest{User: "test"})
	writeProxyConfig(t, path, proxy.Listener.Addr(), true)
	if err := service.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertDraft(t, &client, TextRequest{User: "test"})
	if proxyCalls.Load() != 1 || directCalls.Load() != 1 {
		t.Fatalf("proxy requests = %d, direct requests = %d", proxyCalls.Load(), directCalls.Load())
	}
	writeProxyConfig(t, path, proxy.Listener.Addr(), false)
	if err := service.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	client.BaseURL = "https://ai.example.test/v1"
	err = client.Test(t.Context())
	if proxyErr, ok := err.(*netproxy.Error); !ok || proxyErr.Kind != netproxy.KindAuth || proxyErr.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("probe error = %T %v, want original proxy authentication error", err, err)
	}
}

func writeProxyConfig(t *testing.T, path string, endpoint net.Addr, bypass bool) {
	t.Helper()
	addr := endpoint.(*net.TCPAddr)
	rules := `[]`
	if bypass {
		rules = `["ai.example.test"]`
	}
	data := fmt.Sprintf(`{"network.proxy":{"mode":"http","host":%q,"port":%d,"noProxy":%s}}`, addr.IP.String(), addr.Port, rules)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
