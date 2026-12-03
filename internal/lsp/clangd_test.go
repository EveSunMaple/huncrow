package lsp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClangdRealServer(t *testing.T) {
	if _, err := exec.LookPath("clangd"); err != nil {
		t.Skipf("clangd is unavailable on PATH: %v", err)
	}
	const source = `#include <stdio.h>

int df() {

}
int main(int argc, char *argv[]) {
    int length;
    d
}
`
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "main.c")
	if err := os.WriteFile(filepath.Join(root, "CMakeLists.txt"), []byte("cmake_minimum_required(VERSION 3.10)\nproject(fixture C)\nadd_executable(fixture main.c)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, nil, Builtin())
	cleanupManager(t, m)
	diagnostics := make(chan struct{}, 1)
	m.OnDiagnostics(func(gotPath string, version int, _ []Diagnostic) {
		if gotPath == path && version == 1 {
			select {
			case diagnostics <- struct{}{}:
			default:
			}
		}
	})
	m.Open(path, "", 1, source)
	call := strings.LastIndex(source, "d\n")
	t.Run("completion", func(t *testing.T) {
		// Only waits for the server to warm up: a cold clangd on Windows
		// locates the MSVC toolchain before its first parse, which can take
		// longer than 5 s on CI. Completion keeps the editor's own deadline.
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		select {
		case <-diagnostics:
		case <-ctx.Done():
			t.Fatalf("clangd did not publish diagnostics: %v (status %+v)", ctx.Err(), m.Status())
		}
		// The first completion of a cold clangd can also outlast the editor's
		// deadline on Windows CI; warm it up so the timed request below
		// measures a ready server.
		if _, err := m.Completion(ctx, path, call+1); err != nil {
			t.Fatalf("warm-up completion: %v (status %+v)", err, m.Status())
		}
		item := clangdCompletion(t, m, path, call+1, "df")
		if item.Kind != 3 || strings.ReplaceAll(item.InsertText, "$0", "") != "df()" {
			t.Errorf("df completion = %+v, want function call df()", item)
		}
	})
	t.Run("definition", func(t *testing.T) {
		updated := strings.Replace(source, "    d\n", "    df();\n", 1)
		m.Change(path, 2, nil, updated)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		locations, err := m.Definition(ctx, path, call+1)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("df definition = %+v", locations)
		start := strings.Index(source, "df()")
		want := Range{start, start + len("df")}
		if len(locations) != 1 || locations[0].Path != path || locations[0].Range != want {
			t.Errorf("definition = %+v, want %s %+v", locations, path, want)
		}
	})
	t.Run("parameter_snippet", func(t *testing.T) {
		updated := strings.Replace(source, "int main", "int add(int a, int b) { return a + b; }\nint main", 1)
		updated = strings.Replace(updated, "    d\n", "    ad\n", 1)
		m.Change(path, 3, nil, updated)
		item := clangdCompletion(t, m, path, strings.LastIndex(updated, "ad\n")+2, "add")
		if item.Kind != 3 || !item.Snippet || !strings.Contains(item.InsertText, "${1:") || !strings.Contains(item.InsertText, "${2:") {
			t.Errorf("add completion = %+v, want function snippet with two parameter placeholders", item)
		}
	})
}

func clangdCompletion(t *testing.T, m *Manager, path string, offset int, name string) CompletionItem {
	t.Helper()
	// This is also the editor's completion request deadline.
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	start := time.Now()
	items, err := m.Completion(ctx, path, offset)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("completion: %v (status %+v)", err, m.Status())
	}
	// Inspect a separate warmed request to distinguish protocol insertText
	// from textEdit.newText after Manager has reported the effective edit.
	raw, _, _, err := m.query(ctx, path, offset, "textDocument/completion")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Items []struct {
			Label      string          `json:"label"`
			FilterText string          `json:"filterText"`
			InsertText json.RawMessage `json:"insertText"`
			Format     int             `json:"insertTextFormat"`
			TextEdit   json.RawMessage `json:"textEdit"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		if item.Label == name || item.FilterText == name {
			t.Logf("clangd wire probe: label=%q filterText=%q insertText=%s insertTextFormat=%d textEdit=%s", item.Label, item.FilterText, item.InsertText, item.Format, item.TextEdit)
			break
		}
	}
	for _, item := range items {
		if item.Label == name || item.FilterText == name {
			t.Logf("Manager (%v): label=%q filterText=%q insertText=%q snippet=%t replace=%+v", elapsed, item.Label, item.FilterText, item.InsertText, item.Snippet, item.Replace)
			return item
		}
	}
	t.Fatalf("completion %q missing from %d items", name, len(items))
	return CompletionItem{}
}
