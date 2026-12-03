package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// LSPServer configures one entry of lsp.servers. In JSON it is either an
// array (the command only, the legacy form) or an object.
// Callers must synchronize shared access to its mutable fields.
type LSPServer struct {
	Command               []string          `json:"command,omitempty"`
	Languages             []string          `json:"languages,omitempty"`
	FileTypes             []string          `json:"fileTypes,omitempty"`
	RootMarkers           []string          `json:"rootMarkers,omitempty"`
	InitializationOptions json.RawMessage   `json:"initializationOptions,omitempty"`
	Settings              json.RawMessage   `json:"settings,omitempty"`
	Env                   map[string]string `json:"env,omitempty"`
	Disabled              bool              `json:"disabled,omitempty"`
}

// Clone returns a copy sharing no slices, maps or raw messages.
func (s LSPServer) Clone() LSPServer {
	s.Command = slices.Clone(s.Command)
	s.Languages = slices.Clone(s.Languages)
	s.FileTypes = slices.Clone(s.FileTypes)
	s.RootMarkers = slices.Clone(s.RootMarkers)
	s.InitializationOptions = bytes.Clone(s.InitializationOptions)
	s.Settings = bytes.Clone(s.Settings)
	s.Env = maps.Clone(s.Env)
	return s
}

type lspServerObject LSPServer

func (s LSPServer) MarshalJSON() ([]byte, error) {
	if s.Command != nil && len(s.Languages) == 0 && len(s.FileTypes) == 0 && len(s.RootMarkers) == 0 &&
		len(s.InitializationOptions) == 0 && len(s.Settings) == 0 && len(s.Env) == 0 && !s.Disabled {
		return json.Marshal(s.Command)
	}
	return json.Marshal(lspServerObject(s))
}

func (s *LSPServer) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	var entry LSPServer
	var err error
	switch {
	case len(raw) != 0 && raw[0] == '[':
		if containsNull(raw) {
			return errors.New("command: null is not supported")
		}
		err = json.Unmarshal(raw, &entry.Command)
	case len(raw) != 0 && raw[0] == '{':
		err = entry.decodeObject(raw)
	case bytes.Equal(raw, []byte("null")):
		return errors.New("null is not supported")
	default:
		return errors.New("expected a language server object or command array")
	}
	if err == nil {
		*s = entry
	}
	return err
}

func (s *LSPServer) decodeObject(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return err
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		var target any
		switch key {
		case "command":
			target = &s.Command
		case "languages":
			target = &s.Languages
		case "fileTypes":
			target = &s.FileTypes
		case "rootMarkers":
			target = &s.RootMarkers
		case "initializationOptions":
			target = &s.InitializationOptions
		case "settings":
			target = &s.Settings
		case "env":
			target = &s.Env
		case "disabled":
			target = &s.Disabled
		default:
			return fmt.Errorf("unknown field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		rawJSON := key == "initializationOptions" || key == "settings"
		if bytes.Equal(value, []byte("null")) || !rawJSON && containsNull(value) {
			return fmt.Errorf("%s: null is not supported", key)
		}
		if err := json.Unmarshal(value, target); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	_, err := decoder.Token()
	return err
}

// Validate checks the entry's field values and returns the JSON field name
// and error for the first invalid value, or an empty name and nil on success.
func (s LSPServer) Validate() (field string, err error) {
	if slices.Contains(s.Command, "") {
		return "command", errors.New("expected non-empty command arguments")
	}
	if err := validateFileTypes(s.FileTypes); err != nil {
		return "fileTypes", err
	}
	if err := validateTerminalEnv(s.Env, nil); err != nil {
		return "env", err
	}
	if len(s.Settings) > 0 {
		raw := bytes.TrimSpace(s.Settings)
		if !json.Valid(raw) || raw[0] != '{' {
			return "settings", errors.New("expected a JSON object")
		}
	}
	if len(s.InitializationOptions) > 0 {
		raw := bytes.TrimSpace(s.InitializationOptions)
		if !json.Valid(raw) || bytes.Equal(raw, []byte("null")) {
			return "initializationOptions", errors.New("expected a non-null JSON value")
		}
	}
	return "", nil
}

func validateFileTypes(fileTypes []string) error {
	for _, fileType := range fileTypes {
		if strings.TrimSpace(fileType) == "" || strings.ContainsAny(fileType, "/\\\x00") ||
			strings.HasPrefix(fileType, ".") && (strings.TrimSpace(fileType[1:]) == "" || strings.ContainsRune(fileType[1:], '.')) {
			return fmt.Errorf("expected a filename or single extension, got %q", fileType)
		}
	}
	return nil
}

func validateLSPServers(value map[string]LSPServer, _ []byte) error {
	if value == nil {
		return errors.New("null is not supported")
	}
	for _, name := range slices.Sorted(maps.Keys(value)) {
		if strings.TrimSpace(name) == "" {
			return errors.New("expected a non-blank language server name")
		}
		if field, err := value[name].Validate(); err != nil {
			return fmt.Errorf("%q.%s: %w", name, field, err)
		}
	}
	return nil
}

func equivalentLSPServer(raw, value []byte) bool {
	var previous LSPServer
	if err := json.Unmarshal(raw, &previous); err != nil {
		return false
	}
	encoded, err := json.Marshal(previous)
	return err == nil && (bytes.Equal(value, encoded) || equivalentJSON(value, encoded))
}

// UseNumber compares raw JSON without losing precision in server settings.
func equivalentJSON(raw, value []byte) bool {
	var previous, current any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&previous); err != nil {
		return false
	}
	decoder = json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	return decoder.Decode(&current) == nil && reflect.DeepEqual(previous, current)
}
