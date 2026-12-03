package lsp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	maxServerTextRunes  = 200
	serverMessageWindow = 10 * time.Second
)

// OnMessage replaces the callback for future server messages. Callbacks execute
// serially on the manager's dispatcher and may call back into the manager.
func (m *Manager) OnMessage(fn func(ServerMessage)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messageFn = fn
}

func (m *Manager) messageNotification(s *server, session *serverSession, method string, params json.RawMessage) {
	var notice struct {
		Type    MessageType `json:"type"`
		Message *string     `json:"message"`
	}
	if err := json.Unmarshal(params, &notice); err != nil {
		m.report(fmt.Errorf("lsp: %s: decode %s: %w", s.spec.Name, method, err))
		return
	}
	if notice.Type < MessageError || notice.Message == nil {
		m.report(fmt.Errorf("lsp: %s: invalid %s parameters", s.spec.Name, method))
		return
	}
	m.serverMessage(s, session, notice.Type, *notice.Message, method != "window/logMessage")
}

func (m *Manager) serverMessage(s *server, session *serverSession, kind MessageType, message string, show bool) {
	visible := truncateServerText(session.redact(message))
	_, _ = fmt.Fprintf(logWriter{m}, "lsp: %s: %q\n", s.spec.Name, visible)
	if !show || (kind != MessageError && kind != MessageWarning) {
		return
	}
	// Hash the full text so very long messages do not stay in memory.
	sum := sha256.Sum256([]byte(message))
	key := string(sum[:])

	m.mu.Lock()
	defer m.mu.Unlock()
	fn := m.messageFn
	if fn == nil || m.closing || s.activeSession != session {
		return
	}
	now := time.Now()
	if previous, ok := s.recentMessages[key]; ok && now.Sub(previous) < serverMessageWindow {
		return
	}
	// ponytail: sweep on delivery. If bursts of distinct messages make this
	// expensive, prune on a cadence or keep expirations in timestamp order.
	for key, previous := range s.recentMessages {
		if now.Sub(previous) >= serverMessageWindow {
			delete(s.recentMessages, key)
		}
	}
	if s.recentMessages == nil {
		s.recentMessages = make(map[string]time.Time)
	}
	s.recentMessages[key] = now
	event := ServerMessage{Server: s.spec.Name, Type: kind, Message: visible}
	m.enqueueEvent(func() { fn(event) })
}

func truncateServerText(text string) string {
	count := 0
	for end := range text {
		if count == maxServerTextRunes {
			return strings.Clone(text[:end])
		}
		count++
	}
	return text
}
