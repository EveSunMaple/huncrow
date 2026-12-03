package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Formatter configures one entry of format.formatters.
// Callers must synchronize shared access to its mutable fields.
type Formatter struct {
	Command   []string          `json:"command"`
	Languages []string          `json:"languages,omitempty"`
	FileTypes []string          `json:"fileTypes,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Input     string            `json:"input,omitempty"` // Empty uses stdin.
	Disabled  bool              `json:"disabled,omitempty"`
}

// Clone returns a copy sharing no slices or maps.
func (f Formatter) Clone() Formatter {
	f.Command = slices.Clone(f.Command)
	f.Languages = slices.Clone(f.Languages)
	f.FileTypes = slices.Clone(f.FileTypes)
	f.Env = maps.Clone(f.Env)
	return f
}

// UnmarshalJSON decodes an object with exact field names and no null values.
func (f *Formatter) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected a formatter object")
	}
	var entry Formatter
	fields := map[string]any{
		"command": &entry.Command, "languages": &entry.Languages,
		"fileTypes": &entry.FileTypes, "env": &entry.Env,
		"input": &entry.Input, "disabled": &entry.Disabled,
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		target, known := fields[key]
		if !known {
			return fmt.Errorf("unknown field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if containsNull(value) {
			return fmt.Errorf("%s: null is not supported", key)
		}
		if err := json.Unmarshal(value, target); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*f = entry
	return nil
}

// Validate returns the JSON field name and error for the first invalid value.
func (f Formatter) Validate() (field string, err error) {
	if len(f.Command) == 0 || slices.Contains(f.Command, "") {
		return "command", errors.New("expected a command with non-empty arguments")
	}
	if err := validateFileTypes(f.FileTypes); err != nil {
		return "fileTypes", err
	}
	switch f.Input {
	case "", "stdin", "file":
	default:
		return "input", errors.New(`expected "", "stdin", or "file"`)
	}
	if err := validateTerminalEnv(f.Env, nil); err != nil {
		return "env", err
	}
	return "", nil
}

var formatterName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidFormatterName checks the identifier of an external formatter.
func ValidFormatterName(name string) error {
	if !formatterName.MatchString(name) {
		return errors.New("expected 1–64 letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	switch strings.ToLower(name) {
	case "lsp", "off", "auto":
		return errors.New("reserved formatter name")
	}
	return nil
}

func validateFormatters(value map[string]Formatter, _ []byte) error {
	for _, name := range slices.Sorted(maps.Keys(value)) {
		if err := ValidFormatterName(name); err != nil {
			return fmt.Errorf("%q: %w", name, err)
		}
		if field, err := value[name].Validate(); err != nil {
			return fmt.Errorf("%q.%s: %w", name, field, err)
		}
	}
	return nil
}

func validateFormatDefault(value map[string]string, _ []byte) error {
	for _, key := range slices.Sorted(maps.Keys(value)) {
		if strings.TrimSpace(key) == "" {
			return errors.New("expected a non-blank default formatter key")
		}
		name := value[key]
		if name == "lsp" || name == "off" {
			continue
		}
		if err := ValidFormatterName(name); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
	}
	return nil
}

func isFormatSetting(key string) bool {
	return key == editorFormatOnSaveKey || key == formatFormattersKey || key == formatDefaultKey
}

func equivalentFormatter(raw, value []byte) bool {
	var previous Formatter
	if err := json.Unmarshal(raw, &previous); err != nil {
		return false
	}
	encoded, err := json.Marshal(previous)
	return err == nil && bytes.Equal(value, encoded)
}
