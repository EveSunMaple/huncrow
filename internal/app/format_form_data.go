package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/locales"
)

const (
	formatInputStdinIdx = 0
	formatInputFileIdx  = 1
)

type formatFormDraft struct {
	name             string
	command          string
	languages        lspTokenDraft
	fileTypes        lspTokenDraft
	inputIndex       int
	hadExplicitStdin bool
	env              string
	disabled         bool
	legacyEnv        map[string]string
}

type formatFormValidation struct {
	name         string
	entry        settings.Formatter
	nameErr      string
	commandErr   string
	fileTypesErr string
	inputErr     string
	envErr       string
}

func (v formatFormValidation) valid() bool {
	return v.nameErr == "" && v.commandErr == "" && v.fileTypesErr == "" && v.inputErr == "" && v.envErr == ""
}

func newFormatFormDraft(name string, entry settings.Formatter) *formatFormDraft {
	entry = entry.Clone()
	env := strings.Join(lspEnvEntries(entry.Env), "\n")
	inputIdx := formatInputStdinIdx
	if entry.Input == "file" {
		inputIdx = formatInputFileIdx
	}
	d := &formatFormDraft{
		name:             name,
		command:          shellenv.JoinCommandLine(entry.Command),
		languages:        newLSPTokenDraft(entry.Languages),
		fileTypes:        newLSPTokenDraft(entry.FileTypes),
		inputIndex:       inputIdx,
		hadExplicitStdin: entry.Input == "stdin",
		env:              env,
		disabled:         entry.Disabled,
	}
	if parsed, ok := parseLSPEnv(env); !ok || !maps.Equal(parsed, entry.Env) {
		d.legacyEnv = entry.Env
	}
	return d
}

func newFormatPresetDraft(preset format.Preset, existing map[string]settings.Formatter) *formatFormDraft {
	name := uniqueFormatterName(preset.ID, existing)
	return newFormatFormDraft(name, preset.Formatter)
}

func uniqueFormatterName(base string, existing map[string]settings.Formatter) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "formatter"
	}
	if _, exists := existing[base]; !exists {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		prefix := base
		if len(prefix)+len(suffix) > 64 {
			prefix = prefix[:64-len(suffix)]
		}
		candidate := prefix + suffix
		if _, exists := existing[candidate]; !exists {
			return candidate
		}
	}
}

func (d *formatFormDraft) environment() (map[string]string, bool) {
	if d.legacyEnv != nil {
		return d.legacyEnv, true
	}
	return parseLSPEnv(d.env)
}

func (d *formatFormDraft) explicitOnly() bool {
	return len(d.languages.values()) == 0 && len(d.fileTypes.values()) == 0
}

func (d *formatFormDraft) inputValue() string {
	switch d.inputIndex {
	case formatInputStdinIdx:
		if d.hadExplicitStdin {
			return "stdin"
		}
		return ""
	case formatInputFileIdx:
		return "file"
	default:
		return "invalid"
	}
}

func (d *formatFormDraft) validate(oldName string, existing map[string]settings.Formatter) formatFormValidation {
	var v formatFormValidation

	name := d.name
	if name != oldName {
		name = strings.TrimSpace(name)
	}
	v.name = name
	switch {
	case name == "":
		v.nameErr = locales.FormatFormErrNameRequired()
	case settings.ValidFormatterName(name) != nil:
		switch strings.ToLower(name) {
		case "lsp", "off", "auto":
			v.nameErr = locales.FormatFormErrNameReserved()
		default:
			v.nameErr = locales.FormatFormErrNameInvalid()
		}
	case name != oldName:
		if _, exists := existing[name]; exists {
			v.nameErr = locales.FormatFormErrNameTaken()
		}
	}

	command, cmdErr := shellenv.SplitCommandLine(d.command)
	if cmdErr != nil {
		v.commandErr = locales.FormatFormErrCommandSyntax()
	}

	env, envOK := d.environment()
	if !envOK {
		v.envErr = locales.LspInvalidEnv()
	}

	entry := settings.Formatter{
		Command:   command,
		Languages: d.languages.values(),
		FileTypes: d.fileTypes.values(),
		Env:       env,
		Input:     d.inputValue(),
		Disabled:  d.disabled,
	}
	v.entry = entry

	// Validate each field via Formatter.Validate so multiple invalid fields
	// report inline errors at their own inputs simultaneously.
	if v.commandErr == "" {
		if field, err := (settings.Formatter{Command: entry.Command}).Validate(); err != nil {
			assignFormatterFieldError(&v, field)
		}
	}
	if field, err := (settings.Formatter{Command: []string{"x"}, FileTypes: entry.FileTypes}).Validate(); err != nil {
		assignFormatterFieldError(&v, field)
	}
	if field, err := (settings.Formatter{Command: []string{"x"}, Input: entry.Input}).Validate(); err != nil {
		assignFormatterFieldError(&v, field)
	}
	if v.envErr == "" {
		if field, err := (settings.Formatter{Command: []string{"x"}, Env: entry.Env}).Validate(); err != nil {
			assignFormatterFieldError(&v, field)
		}
	}
	if field, err := entry.Validate(); err != nil {
		assignFormatterFieldError(&v, field)
	}
	return v
}

func assignFormatterFieldError(v *formatFormValidation, field string) {
	switch field {
	case "command":
		if v.commandErr == "" {
			v.commandErr = locales.FormatFormErrCommandRequired()
		}
	case "fileTypes":
		if v.fileTypesErr == "" {
			v.fileTypesErr = locales.FormatFormErrFileTypes()
		}
	case "input":
		if v.inputErr == "" {
			v.inputErr = locales.FormatFormErrInput()
		}
	case "env":
		if v.envErr == "" {
			v.envErr = locales.LspInvalidEnv()
		}
	}
}

// applyFormatterSave returns updated copies of format.formatters and
// format.default after adding, updating, or renaming a formatter.
// Renaming updates any format.default entries pointing at oldName.
func applyFormatterSave(formatters map[string]settings.Formatter, defaults map[string]string, oldName, name string, entry settings.Formatter) (map[string]settings.Formatter, map[string]string) {
	nextFormatters := maps.Clone(formatters)
	if nextFormatters == nil {
		nextFormatters = make(map[string]settings.Formatter)
	}
	nextDefaults := maps.Clone(defaults)
	if oldName != "" && oldName != name {
		delete(nextFormatters, oldName)
		for k, v := range nextDefaults {
			if v == oldName {
				nextDefaults[k] = name
			}
		}
	}
	nextFormatters[name] = entry.Clone()
	return nextFormatters, nextDefaults
}

// normalizeDefaultFileTypeKey trims and validates a filename or single
// extension for format.default, lowercasing extensions starting with '.'.
func normalizeDefaultFileTypeKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", false
	}
	if _, err := (settings.Formatter{Command: []string{"x"}, FileTypes: []string{key}}).Validate(); err != nil {
		return "", false
	}
	if strings.HasPrefix(key, ".") {
		key = strings.ToLower(key)
	}
	return key, true
}

func formattersMatch(formatters map[string]settings.Formatter, matches func(...string) bool) bool {
	for _, name := range slices.Sorted(maps.Keys(formatters)) {
		f := formatters[name]
		if matches(name, shellenv.JoinCommandLine(f.Command)) ||
			matches(f.Command...) ||
			matches(f.Languages...) ||
			matches(f.FileTypes...) {
			return true
		}
	}
	return false
}
