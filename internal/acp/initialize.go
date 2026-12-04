package acp

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

const protocolVersion = 1

// ClientInfo identifies a client implementation during initialization.
type ClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// AgentInfo describes the agent and the capabilities it negotiated at startup.
type AgentInfo struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentInfo         *ClientInfo       `json:"agentInfo"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
}

// AgentCapabilities describes the features an agent supports.
type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	McpCapabilities     McpCapabilities     `json:"mcpCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
}

// PromptCapabilities lists supported optional prompt content types.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// McpCapabilities lists supported optional MCP transports.
type McpCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

// SessionCapabilities lists optional session features. A non-nil field
// indicates that the agent advertised support for that feature.
type SessionCapabilities struct {
	List                  *struct{}                 `json:"list"`
	Delete                *struct{}                 `json:"delete"`
	AdditionalDirectories *struct{}                 `json:"additionalDirectories"`
	SystemPrompt          *SystemPromptCapabilities `json:"systemPrompt"`
	Resume                *struct{}                 `json:"resume"`
	Close                 *struct{}                 `json:"close"`
}

// SystemPromptCapabilities describes supported system prompt modes. A non-nil
// value indicates support for append mode even when Mode is nil.
type SystemPromptCapabilities struct {
	Mode *struct {
		Override *struct{} `json:"override"`
	} `json:"mode"`
}

// AuthMethod describes an offered sign-in flow. A terminal flow supplies
// arguments and environment overrides for the caller's configured launch.
type AuthMethod struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
}

func (c *Conn) initialize(ctx context.Context, info ClientInfo) error {
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"clientCapabilities": map[string]any{
			"fs":       map[string]bool{"readTextFile": !c.textOnly, "writeTextFile": !c.textOnly},
			"terminal": false,
			"auth":     map[string]bool{"terminal": !c.textOnly},
		},
		"clientInfo": info,
	}
	var agent AgentInfo
	if err := c.call(ctx, "initialize", params, &agent); err != nil {
		return err
	}
	if agent.ProtocolVersion != protocolVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrUnsupportedVersion, agent.ProtocolVersion, protocolVersion)
	}
	for i := range agent.AuthMethods {
		if agent.AuthMethods[i].Type == "" {
			agent.AuthMethods[i].Type = "agent"
		}
	}
	c.agent = agent
	return nil
}

// Agent returns an independent snapshot of the initialize response.
func (c *Conn) Agent() AgentInfo {
	agent := c.agent
	if agent.AgentInfo != nil {
		info := *agent.AgentInfo
		agent.AgentInfo = &info
	}
	sessionCaps := &agent.AgentCapabilities.SessionCapabilities
	if sessionCaps.SystemPrompt != nil {
		prompt := *sessionCaps.SystemPrompt
		if prompt.Mode != nil {
			mode := *prompt.Mode
			prompt.Mode = &mode
		}
		sessionCaps.SystemPrompt = &prompt
	}
	agent.AuthMethods = slices.Clone(agent.AuthMethods)
	for i := range agent.AuthMethods {
		method := &agent.AuthMethods[i]
		method.Args = slices.Clone(method.Args)
		method.Env = maps.Clone(method.Env)
	}
	return agent
}

// Authenticate invokes an agent-managed sign-in method. The caller handles
// interactive terminal methods separately using the advertised arguments.
func (c *Conn) Authenticate(ctx context.Context, methodID string) error {
	for _, method := range c.agent.AuthMethods {
		if method.ID == methodID && method.Type != "agent" {
			return fmt.Errorf("%w: authentication method %q uses type %q", ErrNotSupported, methodID, method.Type)
		}
	}
	return c.call(ctx, "authenticate", map[string]string{"methodId": methodID}, nil)
}
