package lsp

import (
	"encoding/json"
	"testing"
)

func TestWSLURITranslation(t *testing.T) {
	winPath := `\\wsl.localhost\Ubuntu\home\eazed\proj\main.go`
	uri := fileURIForWSL("Ubuntu", winPath)
	if want := "file:///home/eazed/proj/main.go"; uri != want {
		t.Fatalf("fileURIForWSL = %q, want %q", uri, want)
	}

	gotPath, err := uriPathForWSL("Ubuntu", uri)
	if err != nil {
		t.Fatalf("uriPathForWSL: %v", err)
	}
	if gotPath != winPath {
		t.Fatalf("uriPathForWSL = %q, want %q", gotPath, winPath)
	}

	// Non-WSL paths inside initializeParamsFor keep processId; WSL paths set nil.
	wslParams, err := initializeParamsFor("Ubuntu", `\\wsl.localhost\Ubuntu\home\eazed\proj`,
		json.RawMessage(`{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}`))
	if err != nil {
		t.Fatalf("initializeParamsFor: %v", err)
	}
	if got, want := string(wslParams["initializationOptions"].(json.RawMessage)),
		`{"tsdk":"/home/eazed/proj/node_modules/typescript/lib"}`; got != want {
		t.Fatalf("WSL initializationOptions = %s, want %s", got, want)
	}
	if wslParams["processId"] != nil {
		t.Fatalf("WSL processId = %v, want nil", wslParams["processId"])
	}
	if got, want := wslParams["rootUri"], "file:///home/eazed/proj"; got != want {
		t.Fatalf("WSL rootUri = %v, want %q", got, want)
	}
}
