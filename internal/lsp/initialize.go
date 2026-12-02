package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type initializeResult struct {
	Capabilities struct {
		PositionEncoding       PosEncoding     `json:"positionEncoding"`
		TextDocumentSync       json.RawMessage `json:"textDocumentSync"`
		DocumentSymbolProvider json.RawMessage `json:"documentSymbolProvider"`
	} `json:"capabilities"`
	ServerInfo serverInfo `json:"serverInfo"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// displayVersion shortens a reported version for display. gopls, for one,
// reports its whole build info as JSON; its "Version" field is the version.
func (info serverInfo) displayVersion() string {
	version := strings.TrimSpace(info.Version)
	if strings.HasPrefix(version, "{") {
		var build struct{ Version string }
		if json.Unmarshal([]byte(version), &build) == nil {
			return build.Version
		}
	}
	return version
}

func initializeParams(root string, options json.RawMessage) map[string]any {
	return initializeParamsFor("", root, options)
}

func initializeParamsFor(wslDistro, root string, options json.RawMessage) map[string]any {
	rootURI := fileURIForWSL(wslDistro, root)
	symbolKinds := make([]SymbolKind, maxSymbolKind)
	for i := range symbolKinds {
		symbolKinds[i] = SymbolKind(i + 1)
	}
	var processID any = os.Getpid()
	if wslDistro != "" {
		// Windows PIDs do not exist inside the WSL PID namespace.
		processID = nil
	}
	params := map[string]any{
		"processId": processID,
		"rootUri":   rootURI,
		"workspaceFolders": []map[string]string{
			{"uri": rootURI, "name": filepath.Base(root)},
		},
		"capabilities": map[string]any{
			"general":   map[string]any{"positionEncodings": []PosEncoding{PositionUTF8, PositionUTF16}},
			"workspace": map[string]any{"configuration": true},
			"window":    map[string]any{"workDoneProgress": true},
			"textDocument": map[string]any{
				"synchronization":    map[string]any{"didSave": true},
				"publishDiagnostics": map[string]any{"versionSupport": true},
				"completion": map[string]any{"completionItem": map[string]any{
					"snippetSupport": true, "insertReplaceSupport": true,
					"documentationFormat": []string{"markdown", "plaintext"},
				}},
				"hover":      map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition": map[string]any{"linkSupport": true},
				"documentSymbol": map[string]any{
					"hierarchicalDocumentSymbolSupport": true,
					"symbolKind":                        map[string]any{"valueSet": symbolKinds},
				},
			},
		},
	}
	if len(options) != 0 {
		params["initializationOptions"] = options
	}
	return params
}

func (m *Manager) initialize(ctx context.Context, s *server, session *serverSession, root string) error {
	var result initializeResult
	if err := session.rpc.call(ctx, "initialize", initializeParamsFor(session.wslDistro, root, s.spec.InitOptions), &result); err != nil {
		return err
	}
	return m.activate(ctx, s, session, result)
}

func (m *Manager) activate(ctx context.Context, s *server, session *serverSession, result initializeResult) error {
	session.enc = result.Capabilities.PositionEncoding
	switch session.enc {
	case "":
		session.enc = PositionUTF16
	case PositionUTF8, PositionUTF16, PositionUTF32:
	default:
		return fmt.Errorf("lsp: unsupported position encoding %q", session.enc)
	}
	var err error
	session.sync, err = decodeTextSync(result.Capabilities.TextDocumentSync)
	if err != nil {
		return err
	}
	provider := bytes.TrimSpace(result.Capabilities.DocumentSymbolProvider)
	session.documentSymbols = len(provider) > 0 && (provider[0] == '{' || bytes.Equal(provider, []byte("true")))

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := session.rpc.notify("initialized", struct{}{}); err != nil {
		return err
	}
	s.run.initialized = true
	if m.closing {
		return nil
	}
	if s.settings != nil {
		if err := session.notifyConfiguration(mergeConfiguration(m.configuration, s.settings)); err != nil {
			return err
		}
	}
	for _, event := range s.pending {
		if err := session.send(event); err != nil {
			return err
		}
	}
	s.session, s.pending = session, nil
	m.setStatus(s, Ready, result.ServerInfo.displayVersion(), nil)
	return nil
}

type textSync struct {
	OpenClose bool            `json:"openClose"`
	Change    int             `json:"change"`
	Save      json.RawMessage `json:"save"`
	didSave   bool
	saveText  bool
}

func decodeTextSync(raw json.RawMessage) (textSync, error) {
	var options textSync
	switch raw = bytes.TrimSpace(raw); {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
		return options, nil
	case raw[0] == '{':
		if err := json.Unmarshal(raw, &options); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync: %w", err)
		}
	default:
		if err := json.Unmarshal(raw, &options.Change); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync: %w", err)
		}
		options.OpenClose = options.Change != 0
	}
	switch save := strings.TrimSpace(string(options.Save)); save {
	case "", "null", "false":
	case "true":
		options.didSave = true
	default:
		var value struct {
			IncludeText bool `json:"includeText"`
		}
		if err := json.Unmarshal(options.Save, &value); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync.save: %w", err)
		}
		options.didSave, options.saveText = true, value.IncludeText
	}
	return options, nil
}
