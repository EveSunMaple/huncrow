package snippets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

type property struct {
	name       string
	value      json.RawMessage
	start      int
	keyEnd     int
	valueStart int
	end        int
	comma      int // -1 when absent
}

type document struct {
	source     []byte
	properties []property
	close      int
}

const jsonSpace = " \t\r\n"

// Masking keeps the offsets of the original JSONC so edits can splice bytes
// directly into its source without changing other properties or comments.
func parseDocument(source []byte) (document, error) {
	clean := bytes.Clone(source)
	if bytes.HasPrefix(clean, []byte("\xef\xbb\xbf")) {
		copy(clean, "   ")
	}
	if err := maskComments(clean); err != nil {
		return document{}, err
	}
	trailing, trailingClose := maskTrailingCommas(clean)
	dec := json.NewDecoder(bytes.NewReader(clean))
	open, err := dec.Token()
	if err != nil {
		return document{}, err
	}
	if open != json.Delim('{') {
		return document{}, errors.New("expected a snippets object")
	}
	file, err := readProperties(clean, dec)
	if err != nil {
		return document{}, err
	}
	if file.close == trailingClose {
		file.properties[len(file.properties)-1].comma = trailing
	}
	file.source = source
	return file, nil
}

func readProperties(clean []byte, dec *json.Decoder) (document, error) {
	var file document
	start := skipJSONSpace(clean, int(dec.InputOffset()))
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return document{}, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return document{}, err
		}
		end := int(dec.InputOffset())
		next := skipJSONSpace(clean, end)
		prop := property{key.(string), value, start, quotedEnd(clean, start), end - len(value), end, -1}
		if next < len(clean) && clean[next] == ',' {
			prop.comma = next
			next = skipJSONSpace(clean, next+1)
		}
		file.properties = append(file.properties, prop)
		start = next
	}
	if _, err := dec.Token(); err != nil {
		return document{}, err
	}
	file.close = int(dec.InputOffset()) - 1
	if _, err := dec.Token(); err != io.EOF {
		return document{}, errors.New("unexpected content after the snippets object")
	}
	return file, nil
}

func maskComments(data []byte) error {
	for at := 0; at < len(data); {
		start := at
		switch {
		case data[at] == '"':
			at = quotedEnd(data, at)
			continue
		case bytes.HasPrefix(data[at:], []byte("//")):
			end := bytes.IndexAny(data[at:], "\r\n")
			if end < 0 {
				end = len(data) - at
			}
			at += end
		case bytes.HasPrefix(data[at:], []byte("/*")):
			end := bytes.Index(data[at+2:], []byte("*/"))
			if end < 0 {
				return fmt.Errorf("unterminated block comment at byte %d", at+1)
			}
			at += end + 4
		default:
			at++
			continue
		}
		for i := start; i < at; i++ {
			if data[i] != '\r' && data[i] != '\n' {
				data[i] = ' '
			}
		}
	}
	return nil
}

func maskTrailingCommas(data []byte) (comma, closing int) {
	comma, closing = -1, -1
	var previous byte
	for at := 0; at < len(data); at++ {
		char := data[at]
		switch char {
		case ' ', '\t', '\r', '\n':
			continue
		case '"':
			at = quotedEnd(data, at) - 1
		case ',':
			next := skipJSONSpace(data, at+1)
			if previous != 0 && !bytes.ContainsRune([]byte("{[,:"), rune(previous)) &&
				next < len(data) && (data[next] == '}' || data[next] == ']') {
				data[at] = ' '
				comma, closing = at, next
			}
		}
		previous = char
	}
	return comma, closing
}

func quotedEnd(data []byte, start int) int {
	for at := start + 1; at < len(data); at++ {
		switch data[at] {
		case '\\':
			at++
		case '"':
			return at + 1
		}
	}
	return len(data)
}

func skipJSONSpace(data []byte, at int) int {
	return len(data) - len(bytes.TrimLeft(data[at:], jsonSpace))
}
