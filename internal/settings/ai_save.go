package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// SaveAIAgent saves a custom agent or a preset's overrides in ai.agents.
func SaveAIAgent(path, id string, agent AIAgent) error {
	if field, err := agent.Validate(id); err != nil {
		return fmt.Errorf("%s.%q.%s: %w", aiAgentsKey, id, field, err)
	}
	entry, err := json.Marshal(agent)
	if err != nil {
		return err
	}
	return updateAIEntry(path, aiAgentsKey, id, entry)
}

// RemoveAIAgent removes a custom agent or a preset's overrides from ai.agents.
func RemoveAIAgent(path, id string) error {
	if err := validateAIAgentID(id); err != nil {
		return fmt.Errorf("%s.%q: %w", aiAgentsKey, id, err)
	}
	return updateAIEntry(path, aiAgentsKey, id, nil)
}

// SaveAIDefaultAgent saves the preferred AI agent ID. An empty ID selects automatically.
func SaveAIDefaultAgent(path, id string) error {
	if err := validateAIDefaultAgent(id, nil); err != nil {
		return fmt.Errorf("%s: %w", aiDefaultAgentKey, err)
	}
	return updateAISetting(path, aiDefaultAgentKey, func(previous json.RawMessage) (json.RawMessage, error) {
		if previous == nil && id == "" {
			return nil, nil
		}
		return json.Marshal(id)
	})
}

func updateAIEntry(path, key, id string, entry json.RawMessage) error {
	return updateAISetting(path, key, func(previous json.RawMessage) (json.RawMessage, error) {
		entries := make(map[string]json.RawMessage)
		if previous != nil {
			if err := json.Unmarshal(previous, &entries); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			if entries == nil {
				if key == aiAgentsKey {
					return nil, fmt.Errorf("%s: expected an agent object", key)
				}
				return nil, fmt.Errorf("%s: expected an object", key)
			}
		}
		if entry == nil {
			if _, exists := entries[id]; !exists {
				return nil, nil
			}
			delete(entries, id)
		} else {
			entries[id] = entry
		}
		return json.Marshal(entries)
	})
}

func updateAISetting(path, key string, change func(json.RawMessage) (json.RawMessage, error)) error {
	settingsWriteMu.Lock()
	defer settingsWriteMu.Unlock()
	file, missing, err := readSettingsDocument(path)
	if err != nil {
		return err
	}
	edits, err := file.editAISetting(key, change)
	if err != nil || len(edits) == 0 {
		return err
	}
	edited, ok := applyEdits(file.source, edits)
	if !ok {
		return fmt.Errorf("overlapping edits for %s", key)
	}
	if _, warning := parseDocument(edited); warning != nil {
		return fmt.Errorf("edit %s at line %d: %s", key, warning.Line, warning.Msg)
	}
	_, err = writeSettingsDocument(context.Background(), path, file, missing, edited)
	return err
}

func (file document) editAISetting(key string, change func(json.RawMessage) (json.RawMessage, error)) ([]textEdit, error) {
	for _, property := range slices.Backward(file.properties) {
		if property.key != key {
			continue
		}
		value, err := change(property.value)
		if err != nil || value == nil {
			return nil, err
		}
		edits, ok := file.editProperty(property, fieldsByKey[key], value)
		if !ok {
			return nil, fmt.Errorf("could not edit %s", key)
		}
		return edits, nil
	}
	value, err := change(nil)
	if err != nil || value == nil {
		return nil, err
	}
	return file.addProperty(key, value), nil
}
