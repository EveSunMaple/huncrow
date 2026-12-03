package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const (
	formatRequest      = "textDocument/formatting"
	formatRangeRequest = "textDocument/rangeFormatting"
	formatCapabilities = `{"documentFormattingProvider":true,"documentRangeFormattingProvider":true,"textDocumentSync":2}`
)

func TestManagerFormattingCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, capabilities, response string
		document, selection          bool
	}{
		{"document only", `{"documentFormattingProvider":true,"documentRangeFormattingProvider":false}`, "null", true, false},
		{"range only", `{"documentFormattingProvider":false,"documentRangeFormattingProvider":true}`, "null", false, true},
		{"options", `{"documentFormattingProvider":{},"documentRangeFormattingProvider":{"workDoneProgress":true}}`, "[]", true, true},
		{"omitted", `{}`, "null", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m, transcript := fakeManager(t, root, fakeConfig{
				Capabilities: json.RawMessage(tc.capabilities), Formatting: json.RawMessage(tc.response),
			})
			const path, source = "file.go", "package p"
			m.Open(path, "go", 1, source)
			managerReady(t, m)
			wantSupport := FormatSupport{Server: true, Ready: true, Document: tc.document, Range: tc.selection}
			if got := m.FormatSupport(filepath.Join(root, path)); got != wantSupport {
				t.Errorf("FormatSupport = %+v, want %+v", got, wantSupport)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			opts := FormattingOptions{TabSize: 4}
			result, err := m.Format(ctx, path, opts)
			checkFormattingCapability(t, result, err, tc.document)
			result, err = m.FormatRange(ctx, path, 0, len(source), opts)
			checkFormattingCapability(t, result, err, tc.selection)
			// A later response confirms the server has consumed preceding requests.
			if _, err := m.Hover(ctx, path, 0); err != nil {
				t.Fatal(err)
			}
			for method, supported := range map[string]bool{formatRequest: tc.document, formatRangeRequest: tc.selection} {
				if got := len(matchingEvents(t, transcript, method)); got > 1 || (got == 1) != supported {
					t.Errorf("%s requests = %d, want one only if supported (%t)", method, got, supported)
				}
			}
		})
	}
}

func checkFormattingCapability(t *testing.T, result FormatResult, err error, supported bool) {
	t.Helper()
	if supported {
		if err != nil || result.Text != "package p" || len(result.Edits) != 0 {
			t.Errorf("formatting empty result = %+v, %v, want snapshot and no edits", result, err)
		}
	} else if !errors.Is(err, ErrUnsupported) {
		t.Errorf("formatting error = %v, want ErrUnsupported", err)
	}
}

func verifyFormattingAdvertisement(t *testing.T, transcript string) {
	t.Helper()
	initialize := matchingEvents(t, transcript, "initialize")
	if len(initialize) != 1 {
		t.Fatalf("initialize requests = %d, want 1", len(initialize))
	}
	params := decodeParams[struct {
		Capabilities struct{ TextDocument map[string]json.RawMessage }
	}](t, initialize[0])
	for _, capability := range []string{"formatting", "rangeFormatting"} {
		assertConfigurationJSON(t, params.Capabilities.TextDocument[capability], `{"dynamicRegistration":false}`)
	}
}

type formattingFixtureEdit struct {
	Range   protocolRange `json:"range"`
	NewText string        `json:"newText"`
}

func formatFixture(t *testing.T, edits ...formattingFixtureEdit) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(edits)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func formatLineEdit(start, end int, text string) formattingFixtureEdit {
	return formattingFixtureEdit{protocolRange{Position{Character: start}, Position{Character: end}}, text}
}

func TestManagerFormattingEditsAndRange(t *testing.T) {
	for _, tc := range []formattingPositions{
		{PositionUTF16, 2, 4, 1},
		{PositionUTF8, 4, 8, 3},
	} {
		t.Run(string(tc.encoding), func(t *testing.T) {
			checkFormattingEditsAndRange(t, tc)
		})
	}
}

type formattingPositions struct {
	encoding                 PosEncoding
	zhEnd, emojiEnd, lineEnd int
}

func checkFormattingEditsAndRange(t *testing.T, pos formattingPositions) {
	t.Helper()
	const path, source = "source # 中.go", "a中😀z\n再见"
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(fmt.Sprintf(`{"positionEncoding":%q,"documentFormattingProvider":true,"documentRangeFormattingProvider":true}`, pos.encoding)),
		Formatting: formatFixture(t,
			formattingFixtureEdit{protocolRange{Position{Line: 1}, Position{Line: 1, Character: pos.lineEnd}}, "再!"},
			formatLineEdit(pos.emojiEnd, pos.emojiEnd, "first"),
			formatLineEdit(pos.zhEnd, pos.emojiEnd, "emoji"),
			formatLineEdit(pos.emojiEnd, pos.emojiEnd, "second"),
			formatLineEdit(pos.emojiEnd, pos.emojiEnd+1, "letter"),
		),
	})
	m.Open(path, "go", 1, source)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	opts := FormattingOptions{TabSize: 4, TrimTrailingWhitespace: true, InsertFinalNewline: true}
	wantEdits := []TextEdit{{4, 8, "emoji"}, {8, 8, "first"}, {8, 8, "second"}, {8, 9, "letter"}, {10, 13, "再!"}}
	result, err := m.Format(ctx, path, opts)
	if err != nil || result.Text != source || !slices.Equal(result.Edits, wantEdits) {
		t.Fatalf("Format = %+v, %v, want original snapshot and edits %+v", result, err, wantEdits)
	}
	result, err = m.FormatRange(ctx, path, 4, 13, opts)
	if err != nil || result.Text != source || !slices.Equal(result.Edits, wantEdits) {
		t.Fatalf("FormatRange = %+v, %v, want original snapshot and edits %+v", result, err, wantEdits)
	}
	verifyFormattingAdvertisement(t, transcript)
	want := fmt.Sprintf(`"textDocument":{"uri":%q},"options":{"tabSize":4,"insertSpaces":false,"trimTrailingWhitespace":true,"insertFinalNewline":true}`, fileURI(filepath.Join(root, path)))
	verifyFormattingParams(t, transcript, map[string]string{
		formatRequest:      "{" + want + "}",
		formatRangeRequest: fmt.Sprintf(`{%s,"range":{"start":{"line":0,"character":%d},"end":{"line":1,"character":%d}}}`, want, pos.zhEnd, pos.lineEnd),
	})
}

func verifyFormattingParams(t *testing.T, transcript string, wantParams map[string]string) {
	t.Helper()
	for method, want := range wantParams {
		calls := matchingEvents(t, transcript, method)
		if len(calls) != 1 {
			t.Fatalf("%s requests = %d, want 1", method, len(calls))
		}
		assertConfigurationJSON(t, calls[0].Params, want)
	}
}

func TestManagerFormattingRejectsInvalidEdits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits []formattingFixtureEdit
	}{
		{"overlapping", []formattingFixtureEdit{formatLineEdit(2, 5, "x"), formatLineEdit(0, 4, "y")}},
		{"insert inside replacement", []formattingFixtureEdit{formatLineEdit(2, 2, "x"), formatLineEdit(0, 4, "y")}},
		{"reversed", []formattingFixtureEdit{formatLineEdit(4, 1, "x")}},
		{"negative", []formattingFixtureEdit{formatLineEdit(-1, 0, "x")}},
		{"negative line", []formattingFixtureEdit{{protocolRange{Position{Line: -1}, Position{}}, "x"}}},
		{"surrogate split", []formattingFixtureEdit{formatLineEdit(0, 3, "x")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := fakeManager(t, t.TempDir(), fakeConfig{
				Capabilities: json.RawMessage(formatCapabilities), Formatting: formatFixture(t, tc.edits...),
			})
			m.Open("file.go", "go", 1, "a中😀z")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if got, err := m.Format(ctx, "file.go", FormattingOptions{TabSize: 4}); err == nil {
				t.Fatalf("Format = %+v, want error for %s edits", got, tc.name)
			}
		})
	}
}

// The LSP specification clamps a character past its line end to the line
// end; servers also mark the document end with a line past the last one.
func TestManagerFormattingClampsPositionsPastEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit formattingFixtureEdit
		want TextEdit
	}{
		{"column past line end", formatLineEdit(0, 6, "x"), TextEdit{0, 9, "x"}},
		{"line past last line", formattingFixtureEdit{protocolRange{Position{}, Position{Line: 2}}, "x"}, TextEdit{0, 9, "x"}},
		{"huge column", formattingFixtureEdit{protocolRange{Position{Character: 1}, Position{Character: 1 << 30}}, "y"}, TextEdit{1, 9, "y"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := fakeManager(t, t.TempDir(), fakeConfig{
				Capabilities: json.RawMessage(formatCapabilities), Formatting: formatFixture(t, tc.edit),
			})
			m.Open("file.go", "go", 1, "a中😀z")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, err := m.Format(ctx, "file.go", FormattingOptions{TabSize: 4})
			if err != nil || !slices.Equal(got.Edits, []TextEdit{tc.want}) {
				t.Fatalf("Format = %+v, %v, want edit %+v", got, err, tc.want)
			}
		})
	}
}

func TestManagerFormatRangeRejectsInvalidOffsets(t *testing.T) {
	m, transcript := fakeManager(t, t.TempDir(), fakeConfig{Capabilities: json.RawMessage(formatCapabilities)})
	const path, source = "file.go", "中😀"
	m.Open(path, "go", 1, source)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, span := range [][2]int{{-1, 0}, {3, 0}, {0, len(source) + 1}, {0, 1}} {
		if got, err := m.FormatRange(ctx, path, span[0], span[1], FormattingOptions{TabSize: 4}); err == nil {
			t.Errorf("FormatRange(%d, %d) = %+v, want error", span[0], span[1], got)
		}
	}
	if _, err := m.Hover(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	if count := len(matchingEvents(t, transcript, formatRangeRequest)); count != 0 {
		t.Errorf("invalid ranges sent %d requests, want 0", count)
	}
}
