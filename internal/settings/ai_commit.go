package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// Supported custom AI provider protocols. An empty format uses Chat Completions.
const (
	AIProviderFormatChat      = "chat"
	AIProviderFormatResponses = "responses"
	AIProviderFormatAnthropic = "anthropic"
)

// Supported commit message generation backends.
const (
	AICommitBackendACP      = "acp"
	AICommitBackendProvider = "provider"
)

// Supported provider reasoning levels. An empty level uses the model default.
const (
	AIEffortNone   = "none"
	AIEffortLow    = "low"
	AIEffortMedium = "medium"
	AIEffortHigh   = "high"
	AIEffortXHigh  = "xhigh"
)

// AIModelsMax limits the number of cached model IDs per provider.
const AIModelsMax = 1000

// GitCommitMessagePromptMaxBytes limits the size of a custom prompt in UTF-8 bytes.
const GitCommitMessagePromptMaxBytes = 2048

// AIProvider holds provider metadata and an opaque keychain reference.
// Callers must synchronize shared access to Models and Headers.
type AIProvider struct {
	Name            string            `json:"name,omitempty"`
	Format          string            `json:"format,omitempty"`
	BaseURL         string            `json:"baseUrl"`
	Model           string            `json:"model,omitempty"`
	Models          []string          `json:"models,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	LegacyMaxTokens bool              `json:"legacyMaxTokens,omitempty"`
	CredentialRef   string            `json:"credentialRef,omitempty"`
}

// Clone returns an independent copy, including the model list and headers.
func (p AIProvider) Clone() AIProvider {
	p.Models = slices.Clone(p.Models)
	p.Headers = maps.Clone(p.Headers)
	return p
}

// Validate returns the field name and error for the first invalid value.
func (p AIProvider) Validate(id string) (field string, err error) {
	if err := validateAIProviderID(id); err != nil {
		return "id", err
	}
	switch p.Format {
	case "", AIProviderFormatChat, AIProviderFormatResponses, AIProviderFormatAnthropic:
	default:
		return "format", errors.New("expected chat, responses or anthropic")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsFunc(p.BaseURL, unicode.IsControl) {
		return "baseUrl", errors.New("expected an HTTP or HTTPS URL with a host and without userinfo or control characters")
	}
	if err := validateAIProviderHeaders(p.Headers); err != nil {
		return "headers", err
	}
	if strings.ContainsRune(p.Model, '\x00') {
		return "model", errors.New("expected a model ID without NUL")
	}
	if len(p.Models) > AIModelsMax {
		return "models", fmt.Errorf("expected at most %d models", AIModelsMax)
	}
	for _, model := range p.Models {
		if model == "" || strings.ContainsRune(model, '\x00') {
			return "models", errors.New("expected non-empty model IDs without NUL")
		}
	}
	if len(p.CredentialRef) > 64 || strings.Trim(p.CredentialRef, "0123456789abcdefABCDEF") != "" {
		return "credentialRef", errors.New("expected a hexadecimal reference of at most 64 characters")
	}
	return "", nil
}

func validateAIProviderID(id string) error {
	if !aiAgentID.MatchString(id) {
		return errors.New("expected a non-empty provider ID containing only [a-z0-9._-]")
	}
	return nil
}

func validateAIProviderHeaders(headers map[string]string) error {
	const tokenChars = "!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for name, value := range headers {
		if name == "" || strings.Trim(name, tokenChars) != "" {
			return errors.New("expected a non-empty HTTP token as the header name")
		}
		if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "X-Api-Key") {
			return errors.New("authentication headers are forbidden")
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("header values must not contain CR, LF or NUL")
		}
	}
	return nil
}

func (p AIProvider) normalized() AIProvider {
	if p.Format != "" && p.Format != AIProviderFormatChat {
		p.LegacyMaxTokens = false
	}
	return p
}

// AICommitMessage selects an ACP agent or a provider for commit message generation.
type AICommitMessage struct {
	Backend      string `json:"backend,omitempty"`
	Agent        string `json:"agent,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	ThoughtLevel string `json:"thoughtLevel,omitempty"`
}

// EffectiveBackend returns ACP when no backend is set.
func (c AICommitMessage) EffectiveBackend() string {
	if c.Backend == "" {
		return AICommitBackendACP
	}
	return c.Backend
}

// Validate checks the configured IDs and values without resolving the target.
func (c AICommitMessage) Validate() (field string, err error) {
	switch c.EffectiveBackend() {
	case AICommitBackendACP, AICommitBackendProvider:
	default:
		return "backend", errors.New("expected acp or provider")
	}
	if c.Agent != "" && !aiAgentID.MatchString(c.Agent) {
		return "agent", errors.New("expected an agent ID containing only [a-z0-9._-]")
	}
	if c.Provider != "" && !aiAgentID.MatchString(c.Provider) {
		return "provider", errors.New("expected a provider ID containing only [a-z0-9._-]")
	}
	if strings.ContainsFunc(c.Model, unicode.IsControl) {
		return "model", errors.New("expected a model ID without control characters")
	}
	if strings.ContainsFunc(c.ThoughtLevel, unicode.IsControl) {
		return "thoughtLevel", errors.New("expected a thought level without control characters")
	}
	if c.Backend == AICommitBackendProvider {
		switch c.ThoughtLevel {
		case "", AIEffortNone, AIEffortLow, AIEffortMedium, AIEffortHigh, AIEffortXHigh:
		default:
			return "thoughtLevel", errors.New("expected none, low, medium, high or xhigh")
		}
	}
	return "", nil
}

var aiProviderFields = []string{
	"name", "format", "baseUrl", "model", "models", "headers", "legacyMaxTokens", "credentialRef", "apiKey",
}

var aiCommitMessageFields = []string{"backend", "agent", "provider", "model", "thoughtLevel"}

func isAIObjectField(key string, fields []string) bool {
	return slices.ContainsFunc(fields, func(field string) bool { return strings.EqualFold(key, field) })
}

func decodeAIObject(raw []byte, target any, fields []string) error {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	if entries == nil {
		return errors.New("expected an object")
	}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		if !isAIObjectField(key, fields) {
			continue
		}
		if strings.EqualFold(key, "apiKey") {
			return errors.New("apiKey: plaintext API keys are forbidden")
		}
		if containsNull(entries[key]) {
			return fmt.Errorf("%s: null is not supported", key)
		}
	}
	return json.Unmarshal(raw, target)
}

func aiProvidersField() settingField {
	entry := field(aiProvidersKey, func(s *Settings) *map[string]AIProvider { return &s.AIProviders }, nil)
	entry.decode = func(s *Settings, raw []byte) error {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return err
		}
		if entries == nil {
			return errors.New("expected an object")
		}
		providers := make(map[string]AIProvider, len(entries))
		for _, id := range slices.Sorted(maps.Keys(entries)) {
			var provider AIProvider
			if err := decodeAIObject(entries[id], &provider, aiProviderFields); err != nil {
				return fmt.Errorf("%q: %w", id, err)
			}
			if field, err := provider.Validate(id); err != nil {
				return fmt.Errorf("%q.%s: %w", id, field, err)
			}
			providers[id] = provider.normalized()
		}
		s.AIProviders = providers
		return nil
	}
	entry.encode = func(s *Settings) ([]byte, error) {
		providers := make(map[string]AIProvider, len(s.AIProviders))
		for id, provider := range s.AIProviders {
			providers[id] = provider.normalized()
		}
		return json.Marshal(providers)
	}
	return entry
}

func aiCommitMessageField() settingField {
	entry := field(aiCommitMessageKey, func(s *Settings) *AICommitMessage { return &s.AICommitMessage }, nil)
	entry.decode = func(s *Settings, raw []byte) error {
		var cfg AICommitMessage
		if err := decodeAIObject(raw, &cfg, aiCommitMessageFields); err != nil {
			return err
		}
		if field, err := cfg.Validate(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		s.AICommitMessage = cfg
		return nil
	}
	entry.encode = func(s *Settings) ([]byte, error) {
		cfg := s.AICommitMessage
		cfg.Backend = cfg.EffectiveBackend()
		return json.Marshal(cfg)
	}
	return entry
}

func validateGitCommitMessagePrompt(prompt string, _ []byte) error {
	if strings.ContainsRune(prompt, '\x00') {
		return errors.New("expected a prompt without NUL")
	}
	if len(prompt) > GitCommitMessagePromptMaxBytes {
		return fmt.Errorf("expected at most %d UTF-8 bytes", GitCommitMessagePromptMaxBytes)
	}
	return nil
}
