package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ListModels fetches, filters and sorts the endpoint's model IDs.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	const maxPages = 10
	query := make(url.Values)
	switch c.format() {
	case FormatChat, FormatResponses:
	case FormatAnthropic:
		query.Set("limit", "1000")
		// Override any cursor carried by the base URL on the first request.
		query["after_id"] = nil
	default:
		return nil, ErrProtocol
	}
	ids := make(map[string]struct{})
	cursors := make(map[string]bool)
	for page := 1; page <= maxPages; page++ {
		var result modelPage
		if err := c.request(ctx, http.MethodGet, "models", query, nil, result.read); err != nil {
			return nil, err
		}
		for _, entries := range [][]modelID{result.Data, result.Models} {
			for _, entry := range entries {
				if id := strings.TrimSpace(string(entry)); IsChatModel(id) {
					ids[id] = struct{}{}
				}
			}
		}
		if c.format() != FormatAnthropic || !result.HasMore || page == maxPages {
			break
		}
		if result.LastID == "" || cursors[result.LastID] {
			return nil, ErrProtocol
		}
		cursors[result.LastID] = true
		query.Set("after_id", result.LastID)
	}
	models := slices.Sorted(maps.Keys(ids))
	return models[:min(MaxModels, len(models))], nil
}

// Test probes generation using the configured model.
func (c *Client) Test(ctx context.Context) error {
	req := TextRequest{User: "ping"}
	if c.format() == FormatAnthropic {
		req.MaxTokens = 16
	}
	_, err := c.GenerateText(ctx, req)
	if errors.Is(err, ErrTokenLimit) {
		return nil
	}
	return err
}

// IsChatModel filters known non-chat model families by ID. Custom endpoints
// can assign their own IDs, so unknown families remain selectable.
func IsChatModel(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || id == "ada" || id == "curie" || strings.ContainsRune(id, 0) {
		return false
	}
	for _, family := range []string{
		"embed", "tts", "whisper", "transcribe", "speech", "audio", "realtime",
		"dall-e", "image", "imagen", "stable-diffusion", "sdxl", "flux",
		"video", "sora", "veo", "moderation", "rerank",
		"davinci", "babbage", "text-ada", "text-curie", "cushman", "gpt-3.5-turbo-instruct",
	} {
		if strings.Contains(id, family) {
			return false
		}
	}
	return true
}

type modelPage struct {
	Data    []modelID `json:"data"`
	Models  []modelID `json:"models"`
	HasMore bool      `json:"has_more"`
	LastID  string    `json:"last_id"`
}

func (p *modelPage) read(body *bufio.Reader) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		err = json.Unmarshal(data, &p.Data)
	} else {
		err = json.Unmarshal(data, p)
	}
	if err != nil || (p.Data == nil && p.Models == nil) {
		return ErrProtocol
	}
	return nil
}

type modelID string

func (id *modelID) UnmarshalJSON(raw []byte) error {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		*id = modelID(name)
		return nil
	}
	var item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return err
	}
	if item.ID == "" {
		item.ID = item.Name
	}
	*id = modelID(item.ID)
	return nil
}
