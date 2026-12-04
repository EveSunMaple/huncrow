package settings

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

func isColorSetting(key string) bool {
	return key == colorThemeKey || key == colorCustomizationsKey
}

func (file document) hasColorSettings(values map[string]json.RawMessage) bool {
	return values[colorThemeKey] != nil || values[colorCustomizationsKey] != nil || slices.ContainsFunc(file.properties, func(property property) bool {
		return isColorSetting(property.key)
	})
}

func (file document) editCommentedSetting(property property, value json.RawMessage) ([]textEdit, bool) {
	if value == nil {
		return file.removePropertyKeepingComments(property), true
	}
	if property.value[0] == '{' {
		var equivalent func([]byte, []byte) bool
		switch property.key {
		case colorCustomizationsKey, gitHostingKindKey, formatDefaultKey:
			equivalent = equivalentString
		case formatFormattersKey:
			equivalent = equivalentFormatter
		case lspServersKey:
			equivalent = equivalentLSPServer
		case aiAgentsKey:
			equivalent = equivalentAIAgent
		}
		if equivalent != nil {
			nested, warning := parseDocument(file.source[property.valueStart:property.end])
			var entries map[string]json.RawMessage
			if warning != nil || json.Unmarshal(value, &entries) != nil {
				return nil, false
			}
			edited, ok := nested.editMapEntries(entries, equivalent, false)
			return []textEdit{{property.valueStart, property.end, edited}}, ok
		}
	}
	return []textEdit{file.keepComments(textEdit{property.valueStart, property.end, value})}, true
}

func equivalentString(raw, value []byte) bool {
	var previous *string
	var current string
	return json.Unmarshal(raw, &previous) == nil && previous != nil &&
		json.Unmarshal(value, &current) == nil && *previous == current
}

func (file document) editMapEntries(entries map[string]json.RawMessage, equivalent func([]byte, []byte) bool, preserveUnmentioned bool) ([]byte, bool) {
	return file.editMapEntriesWith(entries, preserveUnmentioned, func(property property, entry json.RawMessage) ([]textEdit, bool) {
		if equivalent(property.value, entry) {
			return nil, true
		}
		return []textEdit{file.keepComments(textEdit{property.valueStart, property.end, entry})}, true
	})
}

func (file document) editMapEntriesWith(entries map[string]json.RawMessage, preserveUnmentioned bool, editEntry func(property, json.RawMessage) ([]textEdit, bool)) ([]byte, bool) {
	var edits []textEdit
	var lastRemaining *property
	seen := make(map[string]bool, len(entries))
	for i := range file.properties {
		property := &file.properties[i]
		entry, mentioned := entries[property.key]
		if !mentioned && preserveUnmentioned {
			lastRemaining = property
			continue
		}
		if entry == nil {
			edits = append(edits, file.removePropertyKeepingComments(*property)...)
			continue
		}
		lastRemaining = property
		seen[property.key] = true
		entryEdits, ok := editEntry(*property, entry)
		if !ok {
			return nil, false
		}
		edits = append(edits, entryEdits...)
	}
	var additions []string
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		if !seen[key] && entries[key] != nil {
			encodedKey, _ := json.Marshal(key)
			additions = append(additions, string(encodedKey)+": "+string(entries[key]))
		}
	}
	if lastRemaining != nil {
		edits = append(edits, editComma(*lastRemaining, len(additions) > 0 || file.hasTrailingComma())...)
	}
	if len(additions) > 0 {
		edits = append(edits, file.insertMapEntries(additions))
	}
	return applyEdits(file.source, edits)
}

func (file document) insertMapEntries(additions []string) textEdit {
	source := file.source
	trailing := file.hasTrailingComma()
	if !bytes.ContainsAny(source, lineBreaks) {
		pos := len(bytes.TrimRight(source[:file.close], " \t"))
		content := strings.Join(additions, ", ")
		if pos > 1 {
			content = " " + content
		}
		if trailing {
			content += ","
		}
		return textEdit{pos, pos, []byte(content)}
	}
	indent := "  "
	if closingIndent, ok := lineIndent(source, file.close); ok {
		indent = closingIndent + indent
	}
	for _, property := range file.properties {
		if propertyIndent, ok := lineIndent(source, property.start); ok {
			indent = propertyIndent
			break
		}
	}
	for i, addition := range additions {
		additions[i] = indent + addition
	}
	return insertProperties(source, file.close, additions, trailing)
}

func lineIndent(source []byte, offset int) (string, bool) {
	prefix := source[lineStart(source, offset):offset]
	return string(prefix), skipSpace(prefix, 0) == len(prefix)
}

func (file document) removePropertyKeepingComments(property property) []textEdit {
	if edits, ok := removeProperty(file, property); ok && !file.hasComment(edits[0]) {
		return edits
	}
	return file.removePropertyTokens(property)
}

func (file document) removePropertyTokens(property property) []textEdit {
	edit := file.keepComments(textEdit{start: property.start, end: property.end})
	return append([]textEdit{edit}, editComma(property, false)...)
}

func (file document) hasComment(edit textEdit) bool {
	for _, comment := range file.comments {
		if edit.start < comment.end && edit.end > comment.start {
			return true
		}
	}
	return false
}

// keepComments detaches comments from a replaced value and keeps adjacent whitespace.
func (file document) keepComments(edit textEdit) textEdit {
	source := file.source
	var comments []byte
	previousEnd := edit.start
	for _, comment := range file.comments {
		if comment.start < edit.start || comment.end > edit.end {
			continue
		}
		gap := source[previousEnd:comment.start]
		if previousEnd != edit.start {
			space := skipSpace(gap, 0)
			comments = append(comments, gap[:space]...)
			gap = gap[space:]
		}
		comments = append(comments, gap[len(bytes.TrimRight(gap, " \t\r\n")):]...)
		comments = append(comments, source[comment.start:comment.end]...)
		previousEnd = comment.end
	}
	if previousEnd != edit.start {
		gap := source[previousEnd:edit.end]
		comments = append(comments, gap[:skipSpace(gap, 0)]...)
		edit.text = append(bytes.Clone(edit.text), comments...)
	}
	return edit
}
