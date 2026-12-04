package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestLoadAIAgentSettings(t *testing.T) {
	defaults := Defaults()
	if !defaults.AIEnabled || defaults.AIDefaultAgent != "" || defaults.AIAgents == nil || len(defaults.AIAgents) != 0 {
		t.Fatalf("AI defaults = %t, %q, %v", defaults.AIEnabled, defaults.AIDefaultAgent, defaults.AIAgents)
	}
	path := writeSettings(t, `{
  "ai.enabled": false,
  "ai.defaultAgent": "my.agent_1",
  "ai.agents": {
    "claude-code": { "disabled": false },
    "codex": { "env": {"CODEX_HOME": "/tmp/codex",}, "options": {"model": "gpt-6", "mode": "auto",}, },
    "my.agent_1": { "name": "My Agent", "command": ["example", "--acp", "",], "disabled": true },
  },
}`)
	defaults.AIEnabled = false
	defaults.AIDefaultAgent = "my.agent_1"
	defaults.AIAgents[AIAgentClaudeCode] = AIAgent{}
	defaults.AIAgents[AIAgentCodex] = AIAgent{
		Env:     map[string]string{"CODEX_HOME": "/tmp/codex"},
		Options: map[string]string{"model": "gpt-6", "mode": "auto"},
	}
	defaults.AIAgents["my.agent_1"] = AIAgent{Name: "My Agent", Command: []string{"example", "--acp", ""}, Disabled: true}
	assertLoadedSettings(t, path, defaults, nil)
}

func TestAIAgentSettingsInKeys(t *testing.T) {
	seen := make(map[string]bool)
	for _, key := range Keys() {
		seen[key.Key] = true
	}
	for _, key := range []string{aiEnabledKey, aiDefaultAgentKey, aiAgentsKey} {
		if !seen[key] {
			t.Errorf("AI setting %s missing from settings page metadata", key)
		}
	}
}

func TestLoadInvalidAIAgentSettings(t *testing.T) {
	for _, test := range []struct{ key, value, message string }{
		{aiEnabledKey, `"no"`, "cannot unmarshal"},
		{aiDefaultAgentKey, `"Codex"`, "agent ID"},
		{aiAgentsKey, `null`, "null is not supported"},
		{aiAgentsKey, `{"codex":{"env":{"NAME":null}}}`, "null is not supported"},
		{aiAgentsKey, `{"":{}}`, ".id"},
		{aiAgentsKey, `{"../agent":{}}`, ".id"},
		{aiAgentsKey, `{"my-agent":{"disabled":true}}`, "custom agents require a command"},
		{aiAgentsKey, `{"my-agent":{"command":[]}}`, "custom agents require a command"},
		{aiAgentsKey, `{"codex":{"command":[""]}}`, "non-empty executable"},
		{aiAgentsKey, `{"codex":{"command":["codex","\u0000"]}}`, "arguments without NUL"},
		{aiAgentsKey, `{"codex":{"env":{"":"value"}}}`, "variable names"},
		{aiAgentsKey, `{"codex":{"env":{"BAD=NAME":"value"}}}`, "variable names"},
		{aiAgentsKey, `{"codex":{"options":{"":"m1"}}}`, ".options"},
		{aiAgentsKey, `{"codex":{"options":{"model":""}}}`, ".options"},
		{aiAgentsKey, `{"codex":{"options":{"model":null}}}`, "null is not supported"},
	} {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			path := writeSettings(t, "{\n  \""+test.key+"\": "+test.value+"\n}")
			assertLoadedSettings(t, path, Defaults(), []string{test.key})
			_, warnings, _ := Load(path)
			if warnings[0].Line != 2 || !strings.Contains(warnings[0].Msg, test.message) {
				t.Fatalf("warning = %+v, want line 2 with %q", warnings[0], test.message)
			}
		})
	}
}

func TestCloneAIAgentSettings(t *testing.T) {
	set := Defaults()
	set.AIAgents["custom"] = AIAgent{
		Command: []string{"original"}, Env: map[string]string{"MODE": "original"},
		Options: map[string]string{"model": "original"},
	}
	clone := set.Clone()
	clone.AIAgents["custom"].Command[0] = "changed"
	clone.AIAgents["custom"].Env["MODE"] = "changed"
	clone.AIAgents["custom"].Options["model"] = "changed"
	delete(clone.AIAgents, "custom")
	agent := set.AIAgents["custom"]
	if agent.Command[0] != "original" || agent.Env["MODE"] != "original" || agent.Options["model"] != "original" || len(Defaults().AIAgents) != 0 {
		t.Fatalf("clone or defaults shared AI agent data: %+v", agent)
	}
}

func TestSaveAIAgentPreservesJSONC(t *testing.T) {
	const source = `// Workbench settings
{
  "ai.enabled": true, // keep explicit default
  "ai.agents": {
    "claude-code" : {"disabled": false}, // keep preset format
    "custom": {
      "command": ["old"], // keep command comment
    }, // keep custom note
  },
  "editor.tabSize": 99, // keep invalid unrelated setting
  "future.option": [ "preserved", ],
}
`
	path := writeSettings(t, source)
	want := Defaults()
	want.AIAgents[AIAgentClaudeCode] = AIAgent{}
	want.AIAgents["custom"] = AIAgent{
		Command: []string{"new", "--acp"}, Env: map[string]string{"MODE": "fast"},
		Options: map[string]string{"model": "m2", "thought": "high"},
	}
	want.AIDefaultAgent = "custom"
	if err := SaveAIAgent(path, "custom", want.AIAgents["custom"]); err != nil {
		t.Fatal(err)
	}
	if err := SaveAIDefaultAgent(path, "custom"); err != nil {
		t.Fatal(err)
	}
	warningKeys := []string{"editor.tabSize", "future.option"}
	assertLoadedSettings(t, path, want, warningKeys)
	if err := RemoveAIAgent(path, "custom"); err != nil {
		t.Fatal(err)
	}
	if err := SaveAIDefaultAgent(path, ""); err != nil {
		t.Fatal(err)
	}
	delete(want.AIAgents, "custom")
	want.AIDefaultAgent = ""
	assertLoadedSettings(t, path, want, warningKeys)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{
		`// Workbench settings`, `"ai.enabled": true, // keep explicit default`,
		`"claude-code" : {"disabled": false}, // keep preset format`,
		`// keep command comment`, `// keep custom note`,
		`"editor.tabSize": 99, // keep invalid unrelated setting`, `"future.option": [ "preserved", ],`,
	} {
		if !strings.Contains(string(data), kept) {
			t.Errorf("saved file lost %q:\n%s", kept, data)
		}
	}
}

func TestSaveAISettingsFromSnapshot(t *testing.T) {
	const source = `{"ai.agents":{"codex":{"disabled":false},"custom":{"command":["old"]}}}`
	path := writeSettings(t, source)
	set := Defaults()
	set.AIAgents[AIAgentCodex] = AIAgent{}
	set.AIAgents["custom"] = AIAgent{Command: []string{"new"}}
	saveAndCheck(t, path, set, strings.Replace(source, `"old"`, `"new"`, 1))
	assertLoadedSettings(t, path, set, nil)

	t.Run("provider credential", func(t *testing.T) {
		const source = `{
  "editor.tabSize": 2,
  "ai.providers": {
    "internal": {"baseUrl":"https://api.example.test","credentialRef":"CaFe","future":null}, // keep provider
  },
  "ai.commitMessage": {"provider":"internal","backend":"provider"},
  "ai.agents": {"codex":{"options":{"model":"m2"}}},
  "git.commitMessageIncludeHistory": false,
}
`
		path := writeSettings(t, source)
		loaded, warnings, err := Load(path)
		if err != nil || len(warnings) != 0 {
			t.Fatalf("Load warnings = %v, error = %v", warnings, err)
		}
		set := loaded.Clone()
		set.EditorTabSize = 8
		saveAndCheck(t, path, set, strings.Replace(source, `"editor.tabSize": 2`, `"editor.tabSize": 8`, 1))
		assertLoadedSettings(t, path, set, nil)
		if got := set.AIProviders["internal"].CredentialRef; got != "CaFe" {
			t.Errorf("CredentialRef = %q, want CaFe", got)
		}
	})
}

func TestSaveAIAgentReplacesInvalidOverride(t *testing.T) {
	path := writeSettings(t, `{"ai.agents":{"codex":{"disabled":null}}}`)
	if err := SaveAIAgent(path, AIAgentCodex, AIAgent{}); err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.AIAgents[AIAgentCodex] = AIAgent{}
	assertLoadedSettings(t, path, want, nil)
}

func TestSaveAISettingsMissingAndInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	if err := RemoveAIAgent(path, "custom"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removing a missing agent created a settings file: %v", err)
	}
	if err := SaveAIAgent(path, AIAgentKimi, AIAgent{Disabled: true}); err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.AIAgents[AIAgentKimi] = AIAgent{Disabled: true}
	want.AIAgents["custom"] = AIAgent{Command: []string{"example"}}
	if err := SaveAIAgent(path, "custom", want.AIAgents["custom"]); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)
	if err := SaveAIAgent(path, "custom", AIAgent{}); err == nil || !strings.Contains(err.Error(), ".command") {
		t.Fatalf("saving invalid agent = %v, want command validation error", err)
	}
	assertLoadedSettings(t, path, want, nil)
	for _, id := range []string{AIAgentKimi, "custom"} {
		if err := RemoveAIAgent(path, id); err != nil {
			t.Fatal(err)
		}
	}
	assertLoadedSettings(t, path, Defaults(), nil)

	const malformed = "{ /* keep original file */\n"
	path = writeSettings(t, malformed)
	if err := SaveAIDefaultAgent(path, AIAgentKimi); err == nil {
		t.Fatal("saving into a malformed file succeeded")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != malformed {
		t.Fatalf("malformed file changed: %s, %v", data, err)
	}
}

func TestSaveAISettingsRejectsConcurrentChange(t *testing.T) {
	path := writeSettings(t, "{}\n")
	err := updateAISetting(path, aiDefaultAgentKey, func(json.RawMessage) (json.RawMessage, error) {
		// Editor writes reach the file without taking the settings writer lock.
		if err := os.WriteFile(path, []byte(`{"ai.agents":{"codex":{"disabled":true}}}`), 0o600); err != nil {
			return nil, err
		}
		return json.Marshal(AIAgentKimi)
	})
	if !errors.Is(err, fsutil.ErrDestinationChanged) {
		t.Fatalf("saving from stale source = %v, want destination changed error", err)
	}
	want := Defaults()
	want.AIAgents[AIAgentCodex] = AIAgent{Disabled: true}
	assertLoadedSettings(t, path, want, nil)
}
