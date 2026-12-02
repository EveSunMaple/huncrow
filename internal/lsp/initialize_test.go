package lsp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestExpandWorkspaceFolder(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name string
		raw  string
		want any
	}{
		{
			"nested path",
			`{"typescript":{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}}`,
			map[string]any{"typescript": map[string]any{"tsdk": root + "/node_modules/typescript/lib"}},
		},
		{
			"array and multiple placeholders",
			`{"args":["${workspaceFolder}",{"dir":"a${workspaceFolder}b"}],"enabled":true}`,
			map[string]any{"args": []any{root, map[string]any{"dir": "a" + root + "b"}}, "enabled": true},
		},
		{
			"no placeholder",
			`{"args":["x"],"count":2}`,
			map[string]any{"args": []any{"x"}, "count": float64(2)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := expandWorkspaceFolder(json.RawMessage(tc.raw), root)
			if err != nil {
				t.Fatalf("expandWorkspaceFolder(%s) error: %v", tc.raw, err)
			}
			if !json.Valid(got) {
				t.Fatalf("expanded options are not valid JSON: %q", got)
			}
			var decoded any
			if err := json.Unmarshal(got, &decoded); err != nil {
				t.Fatalf("decode expanded options: %v", err)
			}
			if !reflect.DeepEqual(decoded, tc.want) {
				t.Errorf("expanded options = %#v, want %#v", decoded, tc.want)
			}
		})
	}
	if got, err := expandWorkspaceFolder(nil, root); err != nil || got != nil {
		t.Errorf("nil options = %q, %v; want nil, nil", got, err)
	}
	if _, err := expandWorkspaceFolder(json.RawMessage(`{"dir":"${workspaceFolder}"`), root); err == nil {
		t.Error("invalid JSON options containing the placeholder should fail")
	}
}

func TestExpandWorkspaceFolderEscapesPath(t *testing.T) {
	root := `C:\Users\ev\site "quoted"`
	got, err := expandWorkspaceFolder(json.RawMessage(`{"tsdk":"${workspaceFolder}/lib"}`), root)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		TSDK string `json:"tsdk"`
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("expanded options are not valid JSON: %v (%s)", err, got)
	}
	if want := root + "/lib"; decoded.TSDK != want {
		t.Errorf("tsdk = %q, want %q", decoded.TSDK, want)
	}
	if bytes.Contains(got, []byte(`"quoted"`)) {
		t.Errorf("quote in root was not escaped: %s", got)
	}
}
