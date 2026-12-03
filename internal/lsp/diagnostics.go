package lsp

import (
	"encoding/json"
	"fmt"
)

const diagnosticHistory = 16

func (doc *document) remember() {
	// ponytail: retain the last 16 prior versions per open document. A
	// version older than this window is dropped rather than mispositioned.
	if len(doc.history) == diagnosticHistory {
		copy(doc.history, doc.history[1:])
		doc.history = doc.history[:diagnosticHistory-1]
	}
	doc.history = append(doc.history, doc.versionedText)
}

func (doc *document) snapshot(version *int) (versionedText, bool) {
	if version == nil || *version == doc.version {
		return doc.versionedText, true
	}
	for _, entry := range doc.history {
		if entry.version == *version {
			return entry, true
		}
	}
	return versionedText{}, false
}

// OnDiagnostics replaces the callback for future diagnostics. The version is
// the server's version when supplied, otherwise the local snapshot version.
// Versioned diagnostics outside the last 16 prior versions in the current
// server session are dropped because their ranges cannot be resolved safely.
// Callbacks execute serially and may call back into the manager.
func (m *Manager) OnDiagnostics(fn func(string, int, []Diagnostic)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.diagFn = fn
}

type publishedDiagnostics struct {
	URI         string           `json:"uri"`
	Version     *int             `json:"version"`
	Diagnostics []wireDiagnostic `json:"diagnostics"`
}

type wireDiagnostic struct {
	Range    protocolRange   `json:"range"`
	Severity Severity        `json:"severity"`
	Message  string          `json:"message"`
	Source   string          `json:"source"`
	Code     json.RawMessage `json:"code"`
}

func (m *Manager) notification(s *server, session *serverSession, method string, params json.RawMessage) {
	switch method {
	case "textDocument/publishDiagnostics":
		m.publishDiagnostics(s, session, params)
	case "$/progress":
		m.workDoneProgress(s, session, params)
	case "window/showMessage", "window/showMessageRequest", "window/logMessage":
		m.messageNotification(s, session, method, params)
	case "language/status":
		m.languageStatus(s, session, params)
	}
}

func (m *Manager) publishDiagnostics(s *server, session *serverSession, params json.RawMessage) {
	var notice publishedDiagnostics
	if err := json.Unmarshal(params, &notice); err != nil {
		m.report(fmt.Errorf("lsp: decode diagnostics: %w", err))
		return
	}
	path, err := uriPathForWSL(session.wslDistro, notice.URI)
	if err != nil {
		m.report(err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.documentLocked(path)
	fn := m.diagFn
	if fn == nil || s.session != session || doc == nil || doc.server != s {
		return
	}
	snapshot, ok := doc.snapshot(notice.Version)
	if !ok {
		return
	}
	docPath, enc := doc.path, session.enc
	m.enqueueEvent(func() {
		result := make([]Diagnostic, len(notice.Diagnostics))
		for i, d := range notice.Diagnostics {
			result[i] = Diagnostic{
				Range: d.Range.offsets(snapshot.text, enc), Severity: d.Severity,
				Message: d.Message, Source: d.Source, Code: diagnosticCode(d.Code),
			}
		}
		fn(docPath, snapshot.version, result)
	})
}

func diagnosticCode(raw json.RawMessage) string {
	var code string
	if json.Unmarshal(raw, &code) == nil {
		return code
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}
