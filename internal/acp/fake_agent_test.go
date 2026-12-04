package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
)

const fakeAgentModeEnv = "HUNCROW_ACP_FAKE_AGENT_MODE"

var (
	fakeAgentModes      = map[string]func(*testWire) error{}
	fakeAgentInitialize = map[string]json.RawMessage{}
)

func TestMain(m *testing.M) {
	mode := os.Getenv(fakeAgentModeEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	wire := &testWire{reader: bufio.NewReader(os.Stdin), writer: os.Stdout}
	if err := runFakeAgent(wire, mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runFakeAgent(wire *testWire, mode string) error {
	run, ok := fakeAgentModes[mode]
	if !ok {
		return fmt.Errorf("unknown fake agent mode %q", mode)
	}
	msg, err := wire.receive()
	if err != nil {
		return err
	}
	if msg.JSONRPC != "2.0" || msg.Method != "initialize" || len(msg.ID) == 0 {
		return fmt.Errorf("expected initialize request, got %+v", msg)
	}
	if err := checkFakeInitialize(msg.Params, mode != "text-capabilities" && mode != "text-callbacks"); err != nil {
		return err
	}
	result := fakeAgentInitialize[mode]
	if result == nil {
		result = json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"fake-agent","version":"1.0"},"agentCapabilities":{},"authMethods":[]}`)
	}
	if err := wire.send(testMessage{ID: msg.ID, Result: result}); err != nil {
		return err
	}
	return run(wire)
}

func checkFakeInitialize(params json.RawMessage, filesAndTerminalAuth bool) error {
	var request struct {
		Version uint16 `json:"protocolVersion"`
		Info    struct {
			Name    string  `json:"name"`
			Version *string `json:"version"`
		} `json:"clientInfo"`
		Caps struct {
			FS       map[string]bool            `json:"fs"`
			Terminal *bool                      `json:"terminal"`
			Auth     map[string]bool            `json:"auth"`
			Session  map[string]json.RawMessage `json:"session"`
		} `json:"clientCapabilities"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return err
	}
	caps := request.Caps
	read, advertisesRead := caps.FS["readTextFile"]
	write, advertisesWrite := caps.FS["writeTextFile"]
	auth, advertisesAuth := caps.Auth["terminal"]
	if request.Version != 1 || !advertisesRead || read != filesAndTerminalAuth ||
		!advertisesWrite || write != filesAndTerminalAuth || caps.Terminal == nil || *caps.Terminal ||
		!advertisesAuth || auth != filesAndTerminalAuth || len(caps.Session) != 0 {
		return fmt.Errorf("unexpected initialize capabilities: %s", params)
	}
	if request.Info.Name == "" || request.Info.Version == nil {
		return fmt.Errorf("missing initialize client info: %s", params)
	}
	return nil
}

type testMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type testWire struct {
	reader *bufio.Reader
	writer io.Writer
}

func (w *testWire) receive() (testMessage, error) {
	var msg testMessage
	line, err := w.reader.ReadBytes('\n')
	if err != nil {
		return msg, err
	}
	return msg, json.Unmarshal(line, &msg)
}

func (w *testWire) send(msg testMessage) error {
	if msg.JSONRPC == "" {
		msg.JSONRPC = "2.0"
	}
	return json.NewEncoder(w.writer).Encode(msg)
}

func testJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func fakeSpec(t testing.TB, mode string) LaunchSpec {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return LaunchSpec{
		Command: executable,
		Env:     append(os.Environ(), fakeAgentModeEnv+"="+mode, "GORACE=atexit_sleep_ms=0"),
		Dir:     t.TempDir(),
	}
}
