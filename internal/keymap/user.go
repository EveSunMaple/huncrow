package keymap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

type bindingField string

func (f *bindingField) UnmarshalJSON(data []byte) error {
	var value *string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value == nil {
		return errors.New("keybinding field must be a string")
	}
	*f = bindingField(*value)
	return nil
}

type userBinding struct {
	Key     bindingField `json:"key"`
	Command bindingField `json:"command"`
	When    bindingField `json:"when"`
}

// LoadUser reads JSONC keybindings from path. A missing file returns nil, nil.
func LoadUser(path string) ([]Binding, error) {
	_, bindings, err := readUserBindings(path)
	return bindings, err
}

func readUserBindings(path string) ([]byte, []Binding, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	bindings, err := decodeUserBindings(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse keybindings %q: %w", path, err)
	}
	return data, bindings, nil
}

func decodeUserBindings(data []byte) ([]Binding, error) {
	clean, err := withoutComments(data)
	if err != nil {
		return nil, err
	}
	stripTrailingCommas(clean)
	var entries []*userBinding
	if err := json.Unmarshal(clean, &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		return nil, errors.New("keybindings must be an array")
	}
	bindings := make([]Binding, 0, len(entries))
	for i, entry := range entries {
		if entry == nil {
			return nil, fmt.Errorf("keybinding at index %d must be an object", i)
		}
		bindings = append(bindings, Binding{
			Action: string(entry.Command),
			Keys:   string(entry.Key),
			When:   string(entry.When),
		})
	}
	return bindings, nil
}

func withoutComments(data []byte) ([]byte, error) {
	clean := bytes.Clone(data)
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '"':
			i = jsonStringEnd(data, i)
		case '/':
			length, err := jsonCommentLength(data[i:])
			if err != nil {
				return nil, err
			}
			if length == 0 {
				continue
			}
			for j := i; j < i+length; j++ {
				if clean[j] != '\n' && clean[j] != '\r' {
					clean[j] = ' '
				}
			}
			i += length - 1
		}
	}
	return clean, nil
}

func jsonCommentLength(data []byte) (int, error) {
	if bytes.HasPrefix(data, []byte("//")) {
		if end := bytes.IndexAny(data, "\r\n"); end >= 0 {
			return end, nil
		}
		return len(data), nil
	}
	if bytes.HasPrefix(data, []byte("/*")) {
		if end := bytes.Index(data[2:], []byte("*/")); end >= 0 {
			return end + 4, nil
		}
		return 0, errors.New("unterminated block comment")
	}
	return 0, nil
}

func stripTrailingCommas(data []byte) {
	const space = " \t\r\n"
	var previous byte
	for i := 0; i < len(data); i++ {
		token := data[i]
		if bytes.IndexByte([]byte(space), token) >= 0 {
			continue
		}
		switch token {
		case '"':
			i = jsonStringEnd(data, i)
		case ',':
			if previous != 0 && bytes.IndexByte([]byte("{[,:"), previous) < 0 {
				remaining := bytes.TrimLeft(data[i+1:], space)
				if len(remaining) > 0 && (remaining[0] == '}' || remaining[0] == ']') {
					data[i] = ' '
				}
			}
		}
		previous = token
	}
}

func jsonStringEnd(data []byte, start int) int {
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return len(data) - 1
}
