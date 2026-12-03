package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

type formatLSPSupport uint8

const (
	formatLSPNone formatLSPSupport = iota
	formatLSPUnknown
	formatLSPSupported
	formatLSPUnsupported
)

type formatDefaultWarningKind uint8

const (
	formatDefaultWarnNone formatDefaultWarningKind = iota
	formatDefaultWarnMissing
	formatDefaultWarnDisabled
	formatDefaultWarnNoLSP
	formatDefaultWarnLSPUnsupported
)

type formatDefaultExternalSource struct {
	Name    string
	Missing bool
	Err     string
}

type formatDefaultRow struct {
	Key              string
	DisplayName      string
	IsFileType       bool
	HasLSP           bool
	LSPServer        string
	LSPSupport       formatLSPSupport
	ExternalSources  []formatDefaultExternalSource
	Configured       string // "", "lsp", "off", or formatter name
	AutoLabel        string
	ShowBothAutoHint bool
	WarningKind      formatDefaultWarningKind
}

type formatDefaultOption struct {
	Value    string // "", "lsp", "off", or formatter name
	Label    string
	Note     string
	Sep      bool
	Selected bool
}

var languageDisplayNames = map[string]string{
	"arkts":           "ArkTS",
	"astro":           "Astro",
	"c":               "C",
	"cmake":           "CMake",
	"cpp":             "C++",
	"csharp":          "C#",
	"css":             "CSS",
	"dart":            "Dart",
	"dockerfile":      "Dockerfile",
	"elixir":          "Elixir",
	"go":              "Go",
	"graphql":         "GraphQL",
	"haskell":         "Haskell",
	"html":            "HTML",
	"java":            "Java",
	"javascript":      "JavaScript",
	"javascriptreact": "JavaScript React",
	"json":            "JSON",
	"jsonc":           "JSON with Comments",
	"kotlin":          "Kotlin",
	"less":            "Less",
	"lua":             "Lua",
	"luau":            "Luau",
	"markdown":        "Markdown",
	"mdx":             "MDX",
	"ocaml":           "OCaml",
	"php":             "PHP",
	"python":          "Python",
	"ruby":            "Ruby",
	"rust":            "Rust",
	"scala":           "Scala",
	"scss":            "SCSS",
	"shell":           "Shell",
	"shellscript":     "Shell Script",
	"sql":             "SQL",
	"svelte":          "Svelte",
	"swift":           "Swift",
	"terraform":       "Terraform",
	"toml":            "TOML",
	"typescript":      "TypeScript",
	"typescriptreact": "TypeScript React",
	"vue":             "Vue",
	"xml":             "XML",
	"yaml":            "YAML",
	"zig":             "Zig",
}

func formatLanguageDisplayName(key string) string {
	if strings.HasPrefix(key, ".") || strings.Contains(key, ".") {
		return key
	}
	if name, ok := languageDisplayNames[key]; ok {
		return name
	}
	return key
}

// formatDefaultRows computes the sorted, deduplicated rows for format.default:
// union of active LSP server language IDs, languages and file types declared by
// formatters, existing format.default keys, and session-added file type keys.
func formatDefaultRows(
	specs []lsp.ServerSpec,
	lspSupport map[string]formatLSPSupport,
	formatters map[string]settings.Formatter,
	look map[string]formatLookResult,
	defaults map[string]string,
	extraKeys []string,
) []formatDefaultRow {
	enabledSpecs := make([]lsp.ServerSpec, 0, len(specs))
	langServer := make(map[string]string)
	specFileTypeKeys := make(map[string]bool)
	for _, spec := range specs {
		if spec.Disabled {
			continue
		}
		enabledSpecs = append(enabledSpecs, spec)
		for _, lang := range spec.Languages {
			lang = strings.TrimSpace(lang)
			if lang != "" {
				if _, exists := langServer[lang]; !exists {
					langServer[lang] = spec.Name
				}
			}
		}
		for ft := range spec.FileTypes {
			specFileTypeKeys[ft] = true
		}
	}

	keys := make(map[string]bool)
	declaredLangs := make(map[string]bool)
	declaredFileTypes := make(map[string]bool)

	for lang := range langServer {
		keys[lang] = true
		declaredLangs[lang] = true
	}
	for _, name := range slices.Sorted(maps.Keys(formatters)) {
		f := formatters[name]
		for _, lang := range f.Languages {
			lang = strings.TrimSpace(lang)
			if lang != "" {
				keys[lang] = true
				declaredLangs[lang] = true
			}
		}
		for _, ft := range f.FileTypes {
			ft = strings.TrimSpace(ft)
			if ft == "" {
				continue
			}
			if strings.HasPrefix(ft, ".") {
				ft = strings.ToLower(ft)
			}
			keys[ft] = true
			declaredFileTypes[ft] = true
		}
	}
	for _, k := range extraKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if strings.HasPrefix(k, ".") {
			k = strings.ToLower(k)
		}
		keys[k] = true
		declaredFileTypes[k] = true
	}
	for k := range defaults {
		if strings.TrimSpace(k) == "" {
			continue
		}
		keys[k] = true
	}

	autoCfg := format.Config{Formatters: formatters}
	rows := make([]formatDefaultRow, 0, len(keys))
	for k := range keys {
		isFileType := isDefaultKeyFileType(k, declaredLangs, declaredFileTypes, specFileTypeKeys)
		samplePath, sampleLang := formatDefaultSampleInput(k, isFileType, enabledSpecs)

		serverName := ""
		if sampleLang != "" {
			serverName = langServer[sampleLang]
		}
		hasLSP := serverName != ""
		support := formatLSPNone
		if hasLSP {
			if st, ok := lspSupport[serverName]; ok && st != formatLSPNone {
				support = st
			} else {
				support = formatLSPUnknown
			}
		}

		resolveLSP := formatLSPStateForResolve(support)
		res := format.Resolve(autoCfg, samplePath, sampleLang, resolveLSP)

		var externalSources []formatDefaultExternalSource
		for _, cand := range res.Candidates {
			if cand.Kind != format.KindExternal {
				continue
			}
			lr := look[cand.Name]
			externalSources = append(externalSources, formatDefaultExternalSource{
				Name:    cand.Name,
				Missing: lr.checked && !lr.found,
				Err:     lr.err,
			})
		}

		configured := defaults[k]
		row := formatDefaultRow{
			Key:             k,
			DisplayName:     formatLanguageDisplayName(k),
			IsFileType:      isFileType,
			HasLSP:          hasLSP,
			LSPServer:       serverName,
			LSPSupport:      support,
			ExternalSources: externalSources,
			Configured:      configured,
			AutoLabel:       formatDefaultAutoLabel(res),
			WarningKind:     formatDefaultWarningFor(configured, hasLSP, support, formatters),
		}
		if hasLSP && support != formatLSPUnsupported && len(externalSources) > 0 && configured == "" {
			row.ShowBothAutoHint = true
		}
		rows = append(rows, row)
	}

	slices.SortFunc(rows, func(a, b formatDefaultRow) int {
		if c := strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)); c != 0 {
			return c
		}
		if c := strings.Compare(a.DisplayName, b.DisplayName); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	return rows
}

func isDefaultKeyFileType(key string, declaredLangs, declaredFileTypes, specFileTypes map[string]bool) bool {
	if strings.HasPrefix(key, ".") || strings.Contains(key, ".") {
		return true
	}
	if declaredLangs[key] {
		return false
	}
	if declaredFileTypes[key] || specFileTypes[key] {
		return true
	}
	_, knownLang := languageDisplayNames[key]
	return !knownLang && strings.ToLower(key) != key
}

func formatDefaultSampleInput(key string, isFileType bool, enabledSpecs []lsp.ServerSpec) (samplePath, sampleLang string) {
	if !isFileType {
		return "", key
	}
	if strings.HasPrefix(key, ".") {
		samplePath = "file" + key
	} else {
		samplePath = key
	}
	sampleLang = lsp.LanguageFor(enabledSpecs, samplePath)
	return samplePath, sampleLang
}

func formatLSPStateForResolve(support formatLSPSupport) format.LSPState {
	switch support {
	case formatLSPSupported:
		return format.LSPSupported
	case formatLSPUnsupported:
		return format.LSPUnsupported
	case formatLSPUnknown:
		return format.LSPPending
	default:
		return format.LSPUnavailable
	}
}

func formatDefaultAutoLabel(res format.Resolution) string {
	if res.Chosen == nil {
		return locales.FormatDefaultAutoNone()
	}
	if res.Chosen.Kind == format.KindExternal {
		return locales.FormatDefaultAutoTool(res.Chosen.Name)
	}
	return locales.FormatDefaultAutoLSP()
}

func formatDefaultWarningFor(configured string, hasLSP bool, support formatLSPSupport, formatters map[string]settings.Formatter) formatDefaultWarningKind {
	switch configured {
	case "", "off":
		return formatDefaultWarnNone
	case "lsp":
		if !hasLSP {
			return formatDefaultWarnNoLSP
		}
		if support == formatLSPUnsupported {
			return formatDefaultWarnLSPUnsupported
		}
		return formatDefaultWarnNone
	default:
		f, ok := formatters[configured]
		if !ok {
			return formatDefaultWarnMissing
		}
		if f.Disabled {
			return formatDefaultWarnDisabled
		}
		return formatDefaultWarnNone
	}
}

// formatDefaultOptions returns the dropdown options for one format.default row:
// Auto (with resolved target), Language Server (only when an active LSP exists),
// matching enabled formatters, a separator followed by non-matching enabled
// formatters, and finally Off.
func formatDefaultOptions(row formatDefaultRow, formatters map[string]settings.Formatter, look map[string]formatLookResult) []formatDefaultOption {
	opts := []formatDefaultOption{
		{
			Value:    "",
			Label:    row.AutoLabel,
			Selected: row.Configured == "",
		},
	}
	if row.HasLSP {
		opts = append(opts, formatDefaultOption{
			Value:    "lsp",
			Label:    locales.FormatDefaultOptionLSP(),
			Selected: row.Configured == "lsp",
		})
	}

	matching := make(map[string]bool, len(row.ExternalSources))
	for _, src := range row.ExternalSources {
		matching[src.Name] = true
		note := ""
		if src.Missing {
			note = locales.FormatFormatterNotFound()
		}
		opts = append(opts, formatDefaultOption{
			Value:    src.Name,
			Label:    src.Name,
			Note:     note,
			Selected: row.Configured == src.Name,
		})
	}

	var other []string
	for _, name := range slices.Sorted(maps.Keys(formatters)) {
		if !formatters[name].Disabled && !matching[name] {
			other = append(other, name)
		}
	}
	if len(other) > 0 {
		opts = append(opts, formatDefaultOption{Sep: true})
		for _, name := range other {
			note := ""
			if lr := look[name]; lr.checked && !lr.found {
				note = locales.FormatFormatterNotFound()
			}
			opts = append(opts, formatDefaultOption{
				Value:    name,
				Label:    name,
				Note:     note,
				Selected: row.Configured == name,
			})
		}
	}

	opts = append(opts,
		formatDefaultOption{Sep: true},
		formatDefaultOption{
			Value:    "off",
			Label:    locales.FormatDefaultOptionOff(),
			Selected: row.Configured == "off",
		},
	)
	return opts
}

func formatDefaultTriggerText(row formatDefaultRow) string {
	switch row.Configured {
	case "":
		return row.AutoLabel
	case "lsp":
		return locales.FormatDefaultOptionLSP()
	case "off":
		return locales.FormatDefaultOptionOff()
	default:
		return row.Configured
	}
}

func formatDefaultMatch(specs []lsp.ServerSpec, formatters map[string]settings.Formatter, defaults map[string]string, extraKeys []string, matches func(...string) bool) bool {
	rows := formatDefaultRows(specs, nil, formatters, nil, defaults, extraKeys)
	for _, row := range rows {
		if matches(row.Key, row.DisplayName, row.LSPServer, row.Configured) {
			return true
		}
		for _, src := range row.ExternalSources {
			if matches(src.Name) {
				return true
			}
		}
	}
	return false
}
