package keymap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// ponytail: one lock serializes keymap file changes across paths in the process.
// Use per-path locks if writes to multiple files contend.
var keymapFilesMu sync.Mutex

type storedBinding struct {
	Key     string `json:"key"`
	Command string `json:"command"`
	When    string `json:"when,omitempty"`
}

// AppendUser appends new bindings to a JSONC array and returns the number written.
func AppendUser(path, goos string, bindings []Binding) (int, error) {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()

	original, existing, err := readUserBindings(path)
	if err != nil {
		return 0, err
	}
	source := original
	if source == nil {
		source = []byte("[\n]\n")
	}
	additions, err := newUserBindings(goos, existing, bindings)
	if err != nil || len(additions) == 0 {
		return 0, err
	}
	updated, err := insertUserBindings(source, additions)
	if err != nil {
		return 0, err
	}
	if err := writeUserBindings(path, original, updated); err != nil {
		return 0, fmt.Errorf("write keybindings %q: %w", path, err)
	}
	return len(additions), nil
}

func writeUserBindings(path string, original, updated []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	options := fsutil.AtomicWriteOptions{Perm: 0o600, NoReplace: original == nil}
	if original != nil {
		options.BeforeCommit = func() error {
			current, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return fsutil.ErrDestinationChanged
			}
			if err != nil {
				return err
			}
			if !bytes.Equal(current, original) {
				return fsutil.ErrDestinationChanged
			}
			return nil
		}
	}
	_, err := fsutil.WriteFileAtomicChecked(path, updated, options)
	if errors.Is(err, fs.ErrExist) {
		return errors.Join(fsutil.ErrDestinationChanged, err)
	}
	return err
}

func newUserBindings(goos string, existing, incoming []Binding) ([]storedBinding, error) {
	seen := make(map[Binding]bool, len(existing)+len(incoming))
	for _, binding := range existing {
		if identity, err := bindingIdentity(binding, goos); err == nil {
			seen[identity] = true
		}
	}
	var additions []storedBinding
	for _, binding := range incoming {
		identity, err := bindingIdentity(binding, goos)
		if err != nil {
			return nil, fmt.Errorf("keybinding %q: %w", binding.Action, err)
		}
		if !seen[identity] {
			additions = append(additions, storeBinding(binding))
			seen[identity] = true
		}
	}
	return additions, nil
}

func storeBinding(binding Binding) storedBinding {
	return storedBinding{Key: binding.Keys, Command: binding.Action, When: binding.When}
}

func bindingIdentity(binding Binding, goos string) (Binding, error) {
	if strings.TrimSpace(binding.Keys) == "" {
		binding.Keys = "" // Includes removals that apply to all keys for the action.
		return binding, nil
	}
	chord, err := Parse(binding.Keys, goos)
	if err != nil {
		return Binding{}, err
	}
	binding.Keys = Format(chord, goos)
	return binding, nil
}

const jsonBindingSpace = " \t\r\n"

// The source has already been validated as a JSONC array. Masking comments
// preserves offsets so brackets and commas inside comments cannot affect edits.
func insertUserBindings(source []byte, additions []storedBinding) ([]byte, error) {
	masked, err := withoutComments(source)
	if err != nil {
		return nil, err
	}
	close := len(bytes.TrimRight(masked, jsonBindingSpace)) - 1
	last := len(bytes.TrimRight(masked[:close], jsonBindingSpace)) - 1
	trailing := masked[last] == ','
	newline, indent := bindingArrayStyle(source[:close], masked[:close])
	pos := close
	line := bytes.LastIndexAny(source[:close], "\r\n") + 1
	closingOnOwnLine := newline != "" && len(bytes.Trim(source[line:close], " \t")) == 0
	if closingOnOwnLine {
		pos = line
	}

	var result bytes.Buffer
	result.Write(source[:last+1])
	if !trailing && masked[last] != '[' {
		result.WriteByte(',')
	}
	result.Write(source[last+1 : pos])
	if !closingOnOwnLine {
		result.WriteString(newline)
	}
	for i, binding := range additions {
		encoded, err := json.Marshal(binding)
		if err != nil {
			return nil, err
		}
		result.WriteString(indent)
		result.Write(encoded)
		if trailing || i+1 < len(additions) {
			result.WriteByte(',')
		}
		result.WriteString(newline)
	}
	result.Write(source[pos:])
	return result.Bytes(), nil
}

func bindingArrayStyle(source, masked []byte) (newline, indent string) {
	open := len(masked) - len(bytes.TrimLeft(masked, jsonBindingSpace))
	breakAt := bytes.IndexAny(source[open:], "\r\n")
	if breakAt < 0 {
		return "", ""
	}
	breakAt += open
	newline = string(source[breakAt : breakAt+1])
	if bytes.HasPrefix(source[breakAt:], []byte("\r\n")) {
		newline = "\r\n"
	}
	first := len(masked) - len(bytes.TrimLeft(masked[open+1:], jsonBindingSpace))
	if first < len(masked) {
		line := bytes.LastIndexAny(source[:first], "\r\n") + 1
		prefix := source[line:first]
		if len(bytes.Trim(prefix, " \t")) == 0 {
			return newline, string(prefix)
		}
	}
	return newline, "\t"
}
