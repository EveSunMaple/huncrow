package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"strings"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const maxAgentStderrLine = 64 << 10

// A nil environment preserves the agent's diagnostics verbatim.
type agentDiagnostics struct {
	env       []string
	multiline []string
}

func newAgentDiagnostics(env []string) agentDiagnostics {
	var d agentDiagnostics
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy":
		default:
			continue
		}
		endpoint := strings.TrimSpace(value)
		if strings.HasPrefix(endpoint, "//") {
			value = "http:" + endpoint
			endpoint = value
		} else if !strings.Contains(endpoint, "://") {
			endpoint = "http://" + endpoint
		}
		_, authority, _ := strings.Cut(endpoint, "://")
		if i := strings.IndexAny(authority, "/?#"); i >= 0 {
			authority = authority[:i]
		}
		if !strings.ContainsRune(authority, '@') {
			continue
		}
		d.env = append(d.env, key+"="+value)
		if parsed, err := url.Parse(endpoint); err == nil && parsed.User != nil {
			password, _ := parsed.User.Password()
			d.recordMultiline(parsed.User.Username())
			d.recordMultiline(password)
		}
	}
	return d
}

func (d *agentDiagnostics) recordMultiline(credential string) {
	if strings.ContainsAny(credential, "\r\n") {
		d.multiline = append(d.multiline, strings.FieldsFunc(credential, func(r rune) bool { return r == '\r' || r == '\n' })...)
	}
}

// copyStderr defers an unterminated EOF line until the caller checks the exit status.
func (d agentDiagnostics) copyStderr(tail *stderrTail, src io.Reader) (string, error) {
	if d.env == nil {
		_, err := io.Copy(tail, src)
		return "", err
	}
	reader := bufio.NewReaderSize(src, maxAgentStderrLine)
	discarding := false
	for {
		line, err := reader.ReadSlice('\n')
		switch err {
		case bufio.ErrBufferFull:
			discarding = true
		case io.EOF:
			if !discarding {
				return d.stderrText(string(line)), nil
			}
			return "", nil
		case nil:
			if !discarding {
				text := string(line)
				body := strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
				tail.Write([]byte(d.stderrText(body) + text[len(body):]))
			}
			discarding = false
		default:
			return "", err
		}
	}
}

func (d agentDiagnostics) stderrText(text string) string {
	safe := d.text(text)
	for _, fragment := range d.multiline {
		// A decoded multiline credential can be split across stderr records.
		if strings.Contains(safe, fragment) {
			return "[redacted]"
		}
	}
	return safe
}

func (d agentDiagnostics) text(text string) string {
	if d.env == nil {
		return text
	}
	return netproxy.Redact(text, d.env)
}

func (d agentDiagnostics) wrap(err error) error {
	if d.env == nil || err == nil {
		return err
	}
	message := err.Error()
	if safe := d.text(message); safe != message {
		return diagnosticError{message: safe, cause: err}
	}
	return err
}

type diagnosticError struct {
	message string
	cause   error
}

func (e diagnosticError) Error() string { return e.message }
func (e diagnosticError) Unwrap() error { return e.cause }

func (d agentDiagnostics) rpcError(err *RPCError) *RPCError {
	if d.env == nil {
		return err
	}
	safe := *err
	safe.Message = d.text(err.Message)
	if d.hasSensitiveJSON(err.Data) {
		safe.Data = json.RawMessage(`"[redacted]"`)
	}
	return &safe
}

func (d agentDiagnostics) hasSensitiveJSON(data json.RawMessage) bool {
	raw := string(data)
	if d.text(raw) != raw {
		return true
	}
	if !bytes.ContainsRune(data, '\\') {
		return false
	}
	// Decode string tokens to also recognize credentials escaped by JSON.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return err != io.EOF
		}
		if value, ok := token.(string); ok && d.text(value) != value {
			return true
		}
	}
}
