// Package format selects and applies document formatters.
package format

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/wsl"
)

// LSPState is what the caller knows about language-server formatting for the file.
type LSPState uint8

const (
	LSPUnavailable LSPState = iota
	LSPPending
	LSPSupported
	LSPUnsupported
)

// Kind identifies the source of a formatting candidate.
type Kind uint8

const (
	KindLSP Kind = iota + 1
	KindExternal
)

// Candidate describes an available formatter.
type Candidate struct {
	Kind      Kind
	Name      string             // External formatter name. Empty for LSP.
	Formatter settings.Formatter // Used for external formatters.
	Pending   bool               // The language server is starting.
}

// Config contains the formatter settings. Treat its maps as read-only during Resolve.
type Config struct {
	Formatters map[string]settings.Formatter
	Default    map[string]string
}

// Resolution describes the available formatters and the selection, if any.
type Resolution struct {
	Key        string      // The matching format.default key.
	Candidates []Candidate // External tools by name, followed by an available LSP.
	Chosen     *Candidate
	Off        bool // Formatting was explicitly turned off.
	Explicit   bool // Chosen came from format.default.
	Ambiguous  bool // More than one candidate was available during automatic selection.
	Err        error
}

var (
	ErrFormatterNotFound = errors.New("format: configured formatter not found")
	ErrFormatterDisabled = errors.New("format: configured formatter is disabled")
	ErrLSPUnavailable    = errors.New("format: language server formatting is unavailable")
)

// Resolve selects a formatter using the file, language and known LSP capability.
func Resolve(cfg Config, path, lang string, lsp LSPState) Resolution {
	base, ext := fileKeys(path)
	var result Resolution
	var target string
	for _, key := range lookupKeys(base, ext, lang) {
		if name, ok := cfg.Default[key]; ok {
			result.Key, target = key, name
			break
		}
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Formatters)) {
		f := cfg.Formatters[name]
		explicit := result.Key != "" && name == target
		if !f.Disabled && (explicit || matches(f, base, ext, lang)) {
			result.Candidates = append(result.Candidates, Candidate{Kind: KindExternal, Name: name, Formatter: f.Clone()})
		}
	}
	if lsp == LSPSupported || lsp == LSPPending {
		result.Candidates = append(result.Candidates, Candidate{Kind: KindLSP, Pending: lsp == LSPPending})
	}

	if result.Key != "" {
		result.selectDefault(target, cfg.Formatters)
	} else if len(result.Candidates) > 0 {
		result.choose(result.Candidates[0])
		result.Ambiguous = len(result.Candidates) > 1
	}
	return result
}

func (r *Resolution) selectDefault(name string, formatters map[string]settings.Formatter) {
	if name == "off" {
		r.Off = true
		return
	}
	for _, c := range r.Candidates {
		if c.Kind == KindLSP && name == "lsp" || c.Kind == KindExternal && c.Name == name {
			r.choose(c)
			r.Explicit = true
			return
		}
	}
	if name == "lsp" {
		r.Err = ErrLSPUnavailable
	} else if _, ok := formatters[name]; ok {
		r.Err = ErrFormatterDisabled
	} else {
		r.Err = ErrFormatterNotFound
	}
}

func (r *Resolution) choose(c Candidate) {
	c.Formatter = c.Formatter.Clone()
	r.Chosen = &c
}

func matches(f settings.Formatter, base, ext, lang string) bool {
	if lang != "" && slices.Contains(f.Languages, lang) {
		return true
	}
	for _, fileType := range f.FileTypes {
		if strings.HasPrefix(fileType, ".") {
			if strings.ToLower(fileType) == ext {
				return true
			}
		} else if base != "" && fileType == base {
			return true
		}
	}
	return false
}

// Keys returns the file basename, lowercase extension and language ID, skipping
// empty values. Resolve checks format.default in this order.
func Keys(path, lang string) []string {
	base, ext := fileKeys(path)
	return lookupKeys(base, ext, lang)
}

func lookupKeys(base, ext, lang string) []string {
	var keys []string
	for _, key := range [...]string{base, ext, lang} {
		if key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

func fileKeys(path string) (base, ext string) {
	if path == "" {
		return "", ""
	}
	if target, ok := wsl.ParsePath(path); ok {
		path = target.LinuxPath
	}
	return filepath.Base(path), strings.ToLower(filepath.Ext(path))
}
