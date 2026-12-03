package lsp

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPublishDiagnosticsMatchesWindowsDriveLetterCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-letter case differences are Windows-specific")
	}
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	testFile(t, path)
	m, _ := fakeManager(t, root, fakeConfig{})
	m.Open(path, "go", 1, "package main")
	managerReady(t, m)

	m.mu.Lock()
	s, session := m.servers[0], m.servers[0].session
	m.mu.Unlock()
	got := make(chan string, 1)
	m.OnDiagnostics(func(gotPath string, version int, items []Diagnostic) {
		if version == 1 && len(items) == 1 && items[0].Message == "boom" {
			got <- gotPath
		}
	})

	// Volar-based servers lower-case the drive letter in file URIs.
	uri := fileURI(path)
	const prefix = "file:///"
	lowerURI := prefix + strings.ToLower(uri[len(prefix):len(prefix)+1]) + uri[len(prefix)+1:]
	params, err := json.Marshal(map[string]any{
		"uri": lowerURI, "version": 1,
		"diagnostics": []map[string]any{{
			"range":    protocolRange{Start: Position{}, End: Position{Character: 4}},
			"severity": 1, "message": "boom", "source": "ts", "code": 2322,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.notification(s, session, "textDocument/publishDiagnostics", params)
	select {
	case gotPath := <-got:
		if gotPath != path {
			t.Errorf("diagnostic path = %q, want the opened path %q", gotPath, path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostics for a differently-cased drive letter were dropped")
	}
}
