package termsvc

import (
	"maps"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/wsl"
)

// Default selects a detected shell or interprets the setting as a custom command.
// Custom commands support double quotes for grouping. Backslashes are literal.
// An unmatched double quote leaves the original setting as the executable path.
func Default(setting string, env []string) Shell {
	return nativeProbe().defaultShell(runtime.GOOS, setting, env)
}

// ForDir resolves the terminal shell and effective host working directory for
// dir. When setting is "wsl:<distro>", or when dir is a WSL UNC path and
// setting is empty or "wsl", the command targets that distribution with --cd
// and returns an empty host working directory so Windows ConPTY avoids UNC cwd
// failures.
func ForDir(setting string, env []string, dir string) (Shell, string) {
	return nativeProbe().shellForDir(runtime.GOOS, setting, env, dir)
}

func (p probe) shellForDir(goos, setting string, env []string, dir string) (Shell, string) {
	if goos == "windows" {
		if shell, ok := p.wslShellForDir(setting, env, dir); ok {
			return shell, ""
		}
	}
	return p.defaultShell(goos, setting, env), dir
}

func (p probe) wslShellForDir(setting string, env []string, dir string) (Shell, bool) {
	target, hasTarget := wsl.ParsePath(dir)
	var distro string
	var linuxDir string

	if name, ok := parseWSLShellSetting(setting); ok {
		distro = name
		if hasTarget && strings.EqualFold(target.Distro, distro) {
			linuxDir = target.LinuxPath
		} else {
			linuxDir = "~"
		}
	} else if hasTarget && (strings.TrimSpace(setting) == "" || strings.EqualFold(strings.TrimSpace(setting), "wsl")) {
		distro = target.Distro
		linuxDir = target.LinuxPath
	} else {
		return Shell{}, false
	}

	wslPath := p.findWSLExecutable(env)
	if wslPath == "" {
		return Shell{}, false
	}
	return Shell{
		ID:   "wsl:" + distro,
		Name: "WSL (" + distro + ")",
		Path: wslPath,
		Args: wsl.CommandArgs(distro, linuxDir),
	}, true
}

func (p probe) findWSLExecutable(env []string) string {
	systemRoot := envValue("windows", env, "SystemRoot")
	if path := p.windowsFile(windowsJoin(systemRoot, `System32\wsl.exe`)); path != "" {
		return path
	}
	return p.windowsLookPath(env, "wsl.exe")
}

func parseWSLShellSetting(setting string) (string, bool) {
	trimmed := strings.TrimSpace(setting)
	if len(trimmed) > 4 && strings.EqualFold(trimmed[:4], "wsl:") {
		if distro := strings.TrimSpace(trimmed[4:]); distro != "" {
			return distro, true
		}
	}
	return "", false
}

func (p probe) defaultShell(goos, setting string, env []string) Shell {
	equal := func(a, b string) bool { return a == b }
	if goos == "windows" {
		equal = strings.EqualFold
	}
	shells := p.detect(goos, env)
	for _, shell := range shells {
		if equal(setting, shell.ID) || equal(setting, shell.Path) {
			return shell
		}
	}
	words, complete := commandWords(setting)
	if !complete {
		return customShell(setting, nil)
	}
	if len(words) == 0 {
		if len(shells) != 0 {
			return shells[0]
		}
		if goos == "windows" {
			return Shell{ID: "cmd", Name: "Command Prompt", Path: "cmd.exe"}
		}
		return Shell{ID: "sh", Name: "sh", Path: "/bin/sh"}
	}
	return customShell(p.customExecutable(goos, env, words[0]), words[1:])
}

func (p probe) customExecutable(goos string, env []string, executable string) string {
	isAbs := path.IsAbs
	if goos == "windows" {
		isAbs = windowsIsAbs
	}
	if executable == "" || isAbs(executable) {
		return executable
	}
	if resolved, err := p.lookPath(env, executable); err == nil && isAbs(resolved) {
		return resolved
	}
	return executable
}

func customShell(executable string, args []string) Shell {
	shell := Shell{ID: "custom", Path: executable, Args: args}
	shell.Name = Title(shell)
	return shell
}

func commandWords(command string) ([]string, bool) {
	var words []string
	var word strings.Builder
	var quoted, started bool
	for len(command) > 0 {
		char, width := utf8.DecodeRuneInString(command)
		switch {
		case char == '"':
			quoted = !quoted
			started = true
		case !quoted && unicode.IsSpace(char):
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteString(command[:width])
			started = true
		}
		command = command[width:]
	}
	if quoted {
		return nil, false
	}
	if started {
		words = append(words, word.String())
	}
	return words, true
}

// SessionEnv returns a new environment for a terminal session. Each layer
// overrides earlier ones and the base, except that PWD always uses cwd.
// "${env:NAME}" in a layer value expands to NAME in base (empty when unset).
// Entries with invalid environment variable names or values are skipped in layers.
// Effective layer entries follow the remaining entries, sorted by their keys.
func SessionEnv(base []string, cwd, version string, layers ...map[string]string) []string {
	return sessionEnv(runtime.GOOS, base, cwd, version, layers...)
}

func sessionEnv(goos string, base []string, cwd, version string, layers ...map[string]string) []string {
	windows := goos == "windows"
	overrides := []string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=huncrow",
		"TERM_PROGRAM_VERSION=" + version,
		"PWD=" + cwd,
	}
	if !windows && defaultLocale(envValue(goos, base, "LANG")) && defaultLocale(envValue(goos, base, "LC_ALL")) {
		overrides = append(overrides, "LANG=en_US.UTF-8")
	}
	return mergeSessionEnv(base, overrides, windows, layers...)
}

func mergeSessionEnv(base, overrides []string, windows bool, layers ...map[string]string) []string {
	env := make([]string, 0, len(base)+len(overrides))
	positions := make(map[string]int, len(base)+len(overrides))
	env = append(env, overrides...)
	for position, entry := range overrides {
		key, _ := splitSessionEnv(entry, windows)
		positions[key] = position
	}
	var baseValues map[string]string
	if len(layers) != 0 {
		baseValues = make(map[string]string, len(base))
	}
	for _, entry := range base {
		key, value := splitSessionEnv(entry, windows)
		if baseValues != nil && key != "" {
			baseValues[key] = value
		}
		if key == "TERM_SESSION_ID" || key == "ITERM_SESSION_ID" || key == "ELECTRON_RUN_AS_NODE" || strings.HasPrefix(key, "VSCODE_") {
			continue
		}
		if position, found := positions[key]; found {
			if position >= len(overrides) {
				env[position] = entry
			}
			continue
		}
		if (windows || baseValues != nil) && key != "" {
			positions[key] = len(env)
		}
		env = append(env, entry)
	}
	if baseValues != nil {
		return appendSessionEnvLayers(env, baseValues, windows, layers)
	}
	return env
}

func appendSessionEnvLayers(env []string, base map[string]string, windows bool, layers []map[string]string) []string {
	type variable struct{ name, value string }
	variables := make(map[string]variable)
	for _, layer := range layers {
		// On Windows the last spelling in key order wins within a layer.
		for _, name := range slices.Sorted(maps.Keys(layer)) {
			key := sessionEnvKey(name, windows)
			value := layer[name]
			if key == "PWD" || name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsRune(value, '\x00') {
				continue
			}
			variables[key] = variable{name, value}
		}
	}
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, _ := splitSessionEnv(entry, windows)
		_, replaced := variables[key]
		return replaced
	})
	ordered := slices.SortedFunc(maps.Values(variables), func(a, b variable) int {
		return strings.Compare(a.name, b.name)
	})
	for _, entry := range ordered {
		env = append(env, entry.name+"="+expandSessionEnv(entry.value, base, windows))
	}
	return env
}

var sessionEnvReference = regexp.MustCompile(`\$\{[^}]*\}`)

func expandSessionEnv(value string, base map[string]string, windows bool) string {
	return sessionEnvReference.ReplaceAllStringFunc(value, func(reference string) string {
		name, ok := strings.CutPrefix(reference[2:len(reference)-1], "env:")
		if !ok || name == "" {
			return reference
		}
		return base[sessionEnvKey(name, windows)]
	})
}

func defaultLocale(value string) bool {
	return value == "" || value == "C" || value == "POSIX"
}

func splitSessionEnv(entry string, windows bool) (string, string) {
	start := 0
	if windows && strings.HasPrefix(entry, "=") {
		// Windows drive working-directory entries have names like "=C:".
		start = 1
	}
	end := strings.IndexByte(entry[start:], '=')
	if end <= 0 {
		return "", ""
	}
	end += start
	return sessionEnvKey(entry[:end], windows), entry[end+1:]
}

func sessionEnvKey(name string, windows bool) string {
	if windows {
		return strings.ToUpper(name)
	}
	return name
}

// Title returns the detected shell name or the custom executable's base name.
func Title(shell Shell) string {
	if shell.ID != "custom" {
		return shell.Name
	}
	name := shell.Path[strings.LastIndexAny(shell.Path, `/\`)+1:]
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[:dot]
	}
	return name
}

// SettingValue is the terminal.shell value that resolves back to shell.
func SettingValue(shell Shell) string {
	if shell.ID == "wsl" {
		return "wsl"
	}
	return shell.Path
}
