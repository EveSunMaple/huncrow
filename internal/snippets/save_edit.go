package snippets

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func (d document) find(name string) (index int, duplicate bool) {
	index = -1
	for i, property := range d.properties {
		if property.name != name {
			continue
		}
		if index >= 0 {
			return index, true
		}
		index = i
	}
	return index, false
}

type textEdit struct {
	start, end int
	text       []byte
}

func (d document) splice(edits ...textEdit) []byte {
	result := make([]byte, 0, len(d.source))
	start := 0
	for _, edit := range edits {
		result = append(result, d.source[start:edit.start]...)
		result = append(result, edit.text...)
		start = edit.end
	}
	return append(result, d.source[start:]...)
}

func (d document) remove(index int) []byte {
	entry := d.properties[index]
	remove := textEdit{start: entry.start, end: entry.end}
	if entry.comma >= 0 {
		// Only spaces may lie between the value and its comma: a comment there stays.
		if len(bytes.Trim(d.source[entry.end:entry.comma], jsonSpace)) == 0 {
			if line := d.wholeLines(textEdit{start: entry.start, end: entry.comma + 1}); line.end != entry.comma+1 {
				return d.splice(line)
			}
		}
		return d.splice(remove, textEdit{start: entry.comma, end: entry.comma + 1})
	}
	if index > 0 {
		comma := d.properties[index-1].comma
		return d.splice(textEdit{start: comma, end: comma + 1}, d.wholeLines(remove))
	}
	return d.splice(d.wholeLines(remove))
}

// wholeLines widens edit to the lines it spans, with their line break, when
// only spaces share those lines, so a removal leaves no blank line behind.
// Otherwise it returns edit unchanged.
func (d document) wholeLines(edit textEdit) textEdit {
	start := lineStart(d.source, edit.start)
	if len(bytes.Trim(d.source[start:edit.start], " \t")) != 0 {
		return edit
	}
	end := edit.end
	for end < len(d.source) && (d.source[end] == ' ' || d.source[end] == '\t') {
		end++
	}
	switch {
	case bytes.HasPrefix(d.source[end:], []byte("\r\n")):
		end += 2
	case end < len(d.source) && (d.source[end] == '\n' || d.source[end] == '\r'):
		end++
	default:
		return edit
	}
	return textEdit{start: start, end: end}
}

func (d document) update(index int, next Snippet) ([]byte, error) {
	entry := d.properties[index]
	if existing, _ := d.find(next.Name); existing >= 0 && existing != index {
		return nil, ErrNameExists
	}
	indent := d.source[lineStart(d.source, entry.start):entry.start]
	if skipJSONSpace(indent, 0) != len(indent) {
		indent = []byte("  ")
	}
	value, err := encodeSnippet(next, string(indent))
	if err != nil {
		return nil, err
	}
	edit := textEdit{entry.valueStart, entry.end, bytes.ReplaceAll(value, []byte("\n"), d.newline())}
	if entry.name == next.Name {
		return d.splice(edit), nil
	}
	name, err := json.Marshal(next.Name)
	if err != nil {
		return nil, err
	}
	return d.splice(textEdit{entry.start, entry.keyEnd, name}, edit), nil
}

func (d document) append(next Snippet) ([]byte, error) {
	if index, _ := d.find(next.Name); index >= 0 {
		return nil, ErrNameExists
	}
	value, err := encodeSnippet(next, "  ")
	if err != nil {
		return nil, err
	}
	name, err := json.Marshal(next.Name)
	if err != nil {
		return nil, err
	}
	pos := lineStart(d.source, d.close)
	newline := d.newline()
	var text []byte
	if skipJSONSpace(d.source[pos:d.close], 0) != d.close-pos {
		pos = d.close
		text = append(text, newline...)
	}
	text = append(text, "  "...)
	text = append(text, name...)
	text = append(text, ": "...)
	text = append(text, bytes.ReplaceAll(value, []byte("\n"), newline)...)
	if last := len(d.properties) - 1; last >= 0 {
		entry := d.properties[last]
		if entry.comma < 0 {
			return d.splice(textEdit{entry.end, entry.end, []byte{','}}, textEdit{pos, pos, append(text, newline...)}), nil
		}
		text = append(text, ',')
	}
	return d.splice(textEdit{pos, pos, append(text, newline...)}), nil
}

func (d document) newline() []byte {
	i := bytes.IndexAny(d.source, "\r\n")
	if i < 0 {
		return []byte("\n")
	}
	if bytes.HasPrefix(d.source[i:], []byte("\r\n")) {
		return d.source[i : i+2]
	}
	return d.source[i : i+1]
}

func lineStart(source []byte, offset int) int {
	return bytes.LastIndexAny(source[:offset], "\r\n") + 1
}

func (f snippetFile) previous(s Snippet) (int, error) {
	index, duplicate := f.doc.find(s.Name)
	if index < 0 || duplicate {
		return -1, ErrConflict
	}
	current, err := decodeSnippet(s.Name, f.doc.properties[index].value, s.Level, f.path)
	if err != nil {
		return -1, fmt.Errorf("%w: compare snippet %q: %w", ErrConflict, s.Name, err)
	}
	if !sameSnippetFields(current, s) {
		return -1, ErrConflict
	}
	return index, nil
}
