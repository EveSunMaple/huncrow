package colortheme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type vscodeDocument struct {
	Name                string
	Author              string
	Type                string
	UITheme             string
	Include             string
	Colors              vscodeColorValues
	Settings            []textMateRule
	TokenColors         json.RawMessage
	SemanticTokenColors semanticRules
}

type vscodeColorValues map[string]string

func (values *vscodeColorValues) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields != nil {
		*values = make(vscodeColorValues, len(fields))
		for key, value := range fields {
			if text, ok := jsonString(value); ok {
				(*values)[key] = text
			}
		}
	}
	return nil
}

func jsonString(data json.RawMessage) (string, bool) {
	var value string
	if len(data) == 0 || data[0] != '"' || json.Unmarshal(data, &value) != nil {
		return "", false
	}
	return value, true
}

type vscodeThemeData struct {
	colors   map[string]Color
	textMate []textMateRule
	semantic semanticRules
	kind     Kind
}

type vscodeReferenceReader func(location, reference string) (data []byte, resolvedLocation string, err error)

func parseVSCode(data []byte, location, fallbackName, uiTheme string, read vscodeReferenceReader) (Theme, error) {
	parsed := vscodeThemeData{colors: make(map[string]Color)}
	doc, err := parsed.load(data, location, nil, read)
	if err != nil {
		return Theme{}, err
	}
	kind := parsed.kind
	if doc.kind() == "" && vscodeKind(uiTheme) != "" {
		kind = vscodeKind(uiTheme)
	}
	if kind == "" {
		kind = inferVSCodeKind(parsed.colors)
	}
	theme := Theme{Kind: kind, Name: strings.TrimSpace(doc.Name), Author: strings.TrimSpace(doc.Author), Source: "vscode"}
	if theme.Name == "" {
		theme.Name = fallbackName
	}
	scheme := parsed.scheme(kind == KindDark)
	if scheme.Dark {
		theme.Dark = &scheme
	} else {
		theme.Light = &scheme
	}
	return theme, nil
}

const maxVSCodeIncludeDepth = 32

// The reader owns path resolution, source containment and canonical identity.
func (theme *vscodeThemeData) load(data []byte, location string, parents []string, read vscodeReferenceReader) (vscodeDocument, error) {
	if slices.Contains(parents, location) {
		return vscodeDocument{}, fmt.Errorf("theme include cycle%s", themeLocationSuffix(location, " at "))
	}
	if len(parents) >= maxVSCodeIncludeDepth {
		return vscodeDocument{}, fmt.Errorf("theme include depth exceeds %d%s", maxVSCodeIncludeDepth, themeLocationSuffix(location, " at "))
	}
	doc, err := decodeVSCodeDocument(data)
	if err != nil {
		return vscodeDocument{}, fmt.Errorf("parse theme%s: %w", themeLocationSuffix(location, " "), err)
	}
	if doc.Include != "" {
		source, resolved, err := readVSCodeReference(read, location, doc.Include)
		if err != nil {
			return vscodeDocument{}, err
		}
		if _, err := theme.load(source, resolved, append(parents, location), read); err != nil {
			return vscodeDocument{}, err
		}
	}
	rules, err := readVSCodeTokenColors(doc.TokenColors, location, read)
	if err != nil {
		return vscodeDocument{}, err
	}
	theme.addTextMateRules(doc.Settings)
	theme.addTextMateRules(rules)
	theme.semantic = append(theme.semantic, doc.SemanticTokenColors...)
	theme.addWorkbenchColors(doc.Colors)
	if kind := doc.kind(); kind != "" {
		theme.kind = kind
	}
	return doc, nil
}

func decodeVSCodeDocument(data []byte) (vscodeDocument, error) {
	if isTextMateTheme(data) {
		return decodeTextMateTheme(data)
	}
	var doc vscodeDocument
	if err := unmarshalJSONC(data, &doc); err != nil {
		return vscodeDocument{}, err
	}
	if doc.Include == "" && doc.Colors == nil && doc.Settings == nil && len(doc.TokenColors) == 0 && doc.SemanticTokenColors == nil && doc.kind() == "" {
		return vscodeDocument{}, errors.New("missing VS Code theme fields")
	}
	return doc, nil
}

func (doc vscodeDocument) kind() Kind {
	if kind := vscodeKind(doc.Type); kind != "" {
		return kind
	}
	return vscodeKind(doc.UITheme)
}

func vscodeKind(name string) Kind {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "light", "vs", "hc-light", "vs-light", "vs-hc-light":
		return KindLight
	case "dark", "vs-dark", "hc-black", "hc-dark", "hc", "vs-hc", "vs-hc-black":
		return KindDark
	default:
		return ""
	}
}

func readVSCodeReference(read vscodeReferenceReader, location, reference string) ([]byte, string, error) {
	if read == nil {
		return nil, "", fmt.Errorf("cannot resolve theme reference %q from %q", reference, location)
	}
	data, resolved, err := read(location, reference)
	if err != nil {
		if isRemoteThemeLocation(location) {
			return nil, "", err
		}
		return nil, "", fmt.Errorf("read theme reference %q from %q: %w", reference, location, err)
	}
	return data, resolved, nil
}

func readVSCodeTokenColors(raw json.RawMessage, location string, read vscodeReferenceReader) ([]textMateRule, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if reference, ok := jsonString(raw); ok {
		data, resolved, err := readVSCodeReference(read, location, reference)
		if err != nil {
			return nil, err
		}
		file, err := decodeTextMateTheme(data)
		if err != nil {
			return nil, fmt.Errorf("parse tokenColors%s: %w", themeLocationSuffix(resolved, " "), err)
		}
		return file.Settings, nil
	}
	var rules []textMateRule
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, fmt.Errorf("parse tokenColors%s: %w", themeLocationSuffix(location, " in "), err)
	}
	return rules, nil
}

func (theme *vscodeThemeData) addWorkbenchColors(colors vscodeColorValues) {
	for key, value := range colors {
		if value == "default" {
			delete(theme.colors, key)
		} else if color, ok := ParseHex(value); ok {
			theme.colors[key] = color
		}
	}
}

func (theme *vscodeThemeData) addTextMateRules(rules []textMateRule) {
	theme.textMate = append(theme.textMate, rules...)
	for _, rule := range rules {
		if len(rule.Scope) > 0 {
			continue
		}
		for legacy, key := range map[string]string{
			"background": "editor.background", "foreground": "editor.foreground",
			"selection": "editor.selectionBackground", "inactiveSelection": "list.inactiveSelectionBackground",
			"lineHighlight": "editor.lineHighlightBackground", "caret": "editorCursor.foreground",
			"invisibles": "editorWhitespace.foreground",
		} {
			if color, ok := ParseHex(rule.Settings[legacy]); ok {
				theme.colors[key] = color
			}
		}
	}
}
