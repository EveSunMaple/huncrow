package app

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestFormatSettingsCategoryAndOrder(t *testing.T) {
	if got := categoryOf("editor.formatOnSave"); got != catEditor {
		t.Errorf("categoryOf(editor.formatOnSave) = %v, want %v", got, catEditor)
	}
	for _, key := range []string{"format.formatters", "format.default"} {
		if got := categoryOf(key); got != catLSP {
			t.Errorf("categoryOf(%q) = %v, want %v", key, got, catLSP)
		}
	}

	var s settings.Settings
	if ptr := boolSetting(&s, "editor.formatOnSave"); ptr != &s.EditorFormatOnSave {
		t.Fatalf("boolSetting(editor.formatOnSave) did not return &s.EditorFormatOnSave")
	}

	var lspKeys []settings.KeyInfo
	for _, k := range settings.Keys() {
		if categoryOf(k.Key) == catLSP {
			lspKeys = append(lspKeys, k)
		}
	}
	sorted := sortLSPSettingKeys(lspKeys)
	gotKeys := make([]string, len(sorted))
	for i, k := range sorted {
		gotKeys[i] = k.Key
	}
	serversIdx := slices.Index(gotKeys, "lsp.servers")
	formattersIdx := slices.Index(gotKeys, "format.formatters")
	defaultIdx := slices.Index(gotKeys, "format.default")
	if serversIdx < 0 || formattersIdx < 0 || defaultIdx < 0 {
		t.Fatalf("missing expected keys in catLSP: %v", gotKeys)
	}
	if !(serversIdx < formattersIdx && formattersIdx < defaultIdx) {
		t.Errorf("catLSP key order = %v, want format.formatters and format.default after lsp.servers", gotKeys)
	}

	hint := locales.FormatFormCommandHint()
	for _, placeholder := range []string{"${file}", "${fileBasename}", "${fileDirname}", "${workspaceFolder}", "${tabSize}", "${insertSpaces}"} {
		if !strings.Contains(hint, placeholder) {
			t.Errorf("FormatFormCommandHint() = %q, missing placeholder %s", hint, placeholder)
		}
	}
}

func TestFormatFormValidation(t *testing.T) {
	existing := map[string]settings.Formatter{
		"prettier": {Command: []string{"prettier", "--stdin-filepath", "${file}"}},
	}

	for _, tc := range []struct {
		name      string
		oldName   string
		draft     formatFormDraft
		wantValid bool
		wantField string // "", "name", "command", "fileTypes", "input", "env"
	}{
		{
			name: "valid stdin formatter",
			draft: formatFormDraft{
				name:      "shfmt",
				command:   "shfmt --filename ${file} -",
				languages: newLSPTokenDraft([]string{"shellscript"}),
				fileTypes: newLSPTokenDraft([]string{".sh"}),
			},
			wantValid: true,
		},
		{
			name: "valid file input formatter",
			draft: formatFormDraft{
				name:       "my-tool",
				command:    "my-tool -w ${file}",
				inputIndex: formatInputFileIdx,
				env:        "FOO=bar\nEMPTY=",
				disabled:   true,
			},
			wantValid: true,
		},
		{
			name:    "editing keeps existing name",
			oldName: "prettier",
			draft: formatFormDraft{
				name:    "prettier",
				command: "prettier --stdin-filepath ${file}",
			},
			wantValid: true,
		},
		{
			name:      "empty name",
			draft:     formatFormDraft{command: "prettier"},
			wantField: "name",
		},
		{
			name:      "reserved name lsp",
			draft:     formatFormDraft{name: "lsp", command: "prettier"},
			wantField: "name",
		},
		{
			name:      "reserved name off case-insensitive",
			draft:     formatFormDraft{name: "Off", command: "prettier"},
			wantField: "name",
		},
		{
			name:      "reserved name auto",
			draft:     formatFormDraft{name: "auto", command: "prettier"},
			wantField: "name",
		},
		{
			name:      "invalid name chars",
			draft:     formatFormDraft{name: "bad name!", command: "prettier"},
			wantField: "name",
		},
		{
			name:      "duplicate name",
			draft:     formatFormDraft{name: "prettier", command: "prettier"},
			wantField: "name",
		},
		{
			name:      "empty command",
			draft:     formatFormDraft{name: "tool", command: "   "},
			wantField: "command",
		},
		{
			name:      "unclosed quote in command",
			draft:     formatFormDraft{name: "tool", command: `prettier "--stdin`},
			wantField: "command",
		},
		{
			name: "invalid file type with slash",
			draft: formatFormDraft{
				name:      "tool",
				command:   "tool",
				fileTypes: newLSPTokenDraft([]string{"dir/file.conf"}),
			},
			wantField: "fileTypes",
		},
		{
			name: "invalid file type uncommitted query",
			draft: formatFormDraft{
				name:      "tool",
				command:   "tool",
				fileTypes: lspTokenDraft{query: "..conf"},
			},
			wantField: "fileTypes",
		},
		{
			name: "invalid input mode",
			draft: formatFormDraft{
				name:       "tool",
				command:    "tool",
				inputIndex: 99,
			},
			wantField: "input",
		},
		{
			name: "invalid env syntax",
			draft: formatFormDraft{
				name:    "tool",
				command: "tool",
				env:     "MISSING_EQUALS",
			},
			wantField: "env",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.draft
			v := d.validate(tc.oldName, existing)
			if v.valid() != tc.wantValid {
				t.Fatalf("valid() = %v, want %v (v=%+v)", v.valid(), tc.wantValid, v)
			}
			fieldErrs := map[string]string{
				"name":      v.nameErr,
				"command":   v.commandErr,
				"fileTypes": v.fileTypesErr,
				"input":     v.inputErr,
				"env":       v.envErr,
			}
			if tc.wantField != "" && fieldErrs[tc.wantField] == "" {
				t.Errorf("expected error on field %q, got %+v", tc.wantField, fieldErrs)
			}
			for field, msg := range fieldErrs {
				if field != tc.wantField && msg != "" {
					t.Errorf("unexpected error on field %q: %q", field, msg)
				}
			}
		})
	}

	// Empty languages and file types triggers explicit-only notice.
	emptyScope := &formatFormDraft{name: "custom", command: "custom"}
	if !emptyScope.explicitOnly() {
		t.Error("expected explicitOnly() = true when languages and fileTypes are empty")
	}
	emptyScope.languages.query = "go"
	if emptyScope.explicitOnly() {
		t.Error("expected explicitOnly() = false when language query is non-empty")
	}

	// Legacy multiline env is preserved on round trip.
	legacy := settings.Formatter{
		Command: []string{"fmt"},
		Input:   "stdin",
		Env:     map[string]string{"SCRIPT": "a\nb=c"},
	}
	d := newFormatFormDraft("fmt", legacy)
	v := d.validate("fmt", nil)
	if !v.valid() || !maps.Equal(v.entry.Env, legacy.Env) || v.entry.Input != "stdin" {
		t.Errorf("legacy round trip = %+v, want env=%v input=stdin", v, legacy.Env)
	}
}

func TestApplyFormatterSaveAndRename(t *testing.T) {
	origFormatters := map[string]settings.Formatter{
		"prettier": {Command: []string{"prettier"}},
		"ruff":     {Command: []string{"ruff", "format", "-"}},
	}
	origDefaults := map[string]string{
		"typescript": "prettier",
		"json":       "prettier",
		"python":     "ruff",
		"go":         "lsp",
		"markdown":   "off",
	}

	updated := settings.Formatter{Command: []string{"npx", "prettier"}, Languages: []string{"typescript"}}
	nextF, nextD := applyFormatterSave(origFormatters, origDefaults, "prettier", "prettier-local", updated)

	if _, ok := nextF["prettier"]; ok {
		t.Error("old name prettier was not removed on rename")
	}
	if !reflect.DeepEqual(nextF["prettier-local"], updated) {
		t.Errorf("renamed formatter = %+v, want %+v", nextF["prettier-local"], updated)
	}
	wantDefaults := map[string]string{
		"typescript": "prettier-local",
		"json":       "prettier-local",
		"python":     "ruff",
		"go":         "lsp",
		"markdown":   "off",
	}
	if !maps.Equal(nextD, wantDefaults) {
		t.Errorf("updated defaults = %v, want %v", nextD, wantDefaults)
	}
	// Originals must remain unmodified.
	if origDefaults["typescript"] != "prettier" || len(origFormatters) != 2 {
		t.Error("original maps were mutated")
	}
}

func TestUniqueFormatterName(t *testing.T) {
	existing := map[string]settings.Formatter{
		"prettier":   {Command: []string{"prettier"}},
		"prettier-2": {Command: []string{"prettier"}},
	}
	if got := uniqueFormatterName("shfmt", existing); got != "shfmt" {
		t.Errorf("uniqueFormatterName(shfmt) = %q, want shfmt", got)
	}
	if got := uniqueFormatterName("prettier", existing); got != "prettier-3" {
		t.Errorf("uniqueFormatterName(prettier) = %q, want prettier-3", got)
	}

	longBase := strings.Repeat("a", 64)
	longExisting := map[string]settings.Formatter{longBase: {Command: []string{"x"}}}
	gotLong := uniqueFormatterName(longBase, longExisting)
	if err := settings.ValidFormatterName(gotLong); err != nil {
		t.Errorf("uniqueFormatterName(64 chars) = %q, invalid: %v", gotLong, err)
	}
}

func TestFormatPresetRows(t *testing.T) {
	presets := format.Presets()
	user := map[string]settings.Formatter{
		"prettier": presets[0].Formatter,
	}
	installed := map[string]bool{"shfmt": true, "prettier": true}

	all := formatPresetRows(presets, "", user, installed)
	if len(all) != len(presets) {
		t.Fatalf("len(all) = %d, want %d", len(all), len(presets))
	}

	prettierRows := formatPresetRows(presets, "prettier", user, installed)
	if len(prettierRows) != 1 || !prettierRows[0].added || !prettierRows[0].installed {
		t.Fatalf("prettier filter = %+v, want added=true installed=true", prettierRows)
	}

	nginxRows := formatPresetRows(presets, "nginx.conf", user, installed)
	if len(nginxRows) != 1 || nginxRows[0].preset.ID != "nginx" || nginxRows[0].added {
		t.Fatalf("nginx.conf filter = %+v", nginxRows)
	}

	none := formatPresetRows(presets, "no-such-tool-xyz", user, installed)
	if len(none) != 0 {
		t.Fatalf("unmatched query = %+v, want empty", none)
	}
}

func TestFormatDefaultRowsFourCases(t *testing.T) {
	specs := []lsp.ServerSpec{
		{
			Name:      "gopls",
			Languages: []string{"go"},
			FileTypes: map[string]string{".go": "go"},
		},
		{
			Name:      "typescript-language-server",
			Languages: []string{"typescript"},
			FileTypes: map[string]string{".ts": "typescript"},
		},
		{
			Name:      "pyright",
			Languages: []string{"python"},
			FileTypes: map[string]string{".py": "python"},
		},
		{
			Name:      "disabled-ls",
			Languages: []string{"ruby"},
			FileTypes: map[string]string{".rb": "ruby"},
			Disabled:  true,
		},
	}
	lspSupport := map[string]formatLSPSupport{
		"gopls":   formatLSPSupported,
		"pyright": formatLSPUnsupported,
		// typescript-language-server omitted -> unknown
	}
	formatters := map[string]settings.Formatter{
		"prettier": {
			Command:   []string{"prettier", "--stdin-filepath", "${file}"},
			Languages: []string{"typescript"},
		},
		"nginx": {
			Command:   []string{"nginxfmt", "-"},
			FileTypes: []string{"nginx.conf"},
		},
		"disabled-fmt": {
			Command:   []string{"disabled-fmt"},
			Languages: []string{"rust"},
			Disabled:  true,
		},
	}
	look := map[string]formatLookResult{
		"prettier": {checked: true, found: true, path: "/usr/local/bin/prettier"},
		"nginx":    {checked: true, found: false, err: "not found"},
	}
	defaults := map[string]string{
		"rust":    "disabled-fmt",
		".broken": "ghost",
		".nolsp":  "lsp",
		"python":  "lsp",
	}
	extraKeys := []string{".conf", "nginx.conf"} // duplicate nginx.conf should be deduped

	rows := formatDefaultRows(specs, lspSupport, formatters, look, defaults, extraKeys)

	byKey := make(map[string]formatDefaultRow, len(rows))
	for _, r := range rows {
		if _, dup := byKey[r.Key]; dup {
			t.Fatalf("duplicate row key %q", r.Key)
		}
		byKey[r.Key] = r
	}

	// Verify sorted by display name case-insensitively.
	for i := 1; i < len(rows); i++ {
		prev, cur := strings.ToLower(rows[i-1].DisplayName), strings.ToLower(rows[i].DisplayName)
		if prev > cur {
			t.Errorf("rows not sorted by display name: %q before %q", rows[i-1].DisplayName, rows[i].DisplayName)
		}
	}

	// Disabled LSP language without formatter/default should not be added.
	if _, ok := byKey["ruby"]; ok {
		t.Error("disabled LSP server language ruby should not be in rows")
	}

	for _, tc := range []struct {
		key         string
		wantDisplay string
		wantFile    bool
		wantLSP     bool
		wantServer  string
		wantSupport formatLSPSupport
		wantExt     []string
		wantMissing bool
		wantAuto    string
		wantHint    bool
		wantWarn    formatDefaultWarningKind
	}{
		{
			// Case 1: Only external tool (nginx.conf)
			key:         "nginx.conf",
			wantDisplay: "nginx.conf",
			wantFile:    true,
			wantLSP:     false,
			wantExt:     []string{"nginx"},
			wantMissing: true,
			wantAuto:    locales.FormatDefaultAutoTool("nginx"),
			wantHint:    false,
			wantWarn:    formatDefaultWarnNone,
		},
		{
			// Case 2: Only LSP (go)
			key:         "go",
			wantDisplay: "Go",
			wantFile:    false,
			wantLSP:     true,
			wantServer:  "gopls",
			wantSupport: formatLSPSupported,
			wantAuto:    locales.FormatDefaultAutoLSP(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnNone,
		},
		{
			// Case 3: Both LSP and external tool, Auto selected (typescript)
			key:         "typescript",
			wantDisplay: "TypeScript",
			wantFile:    false,
			wantLSP:     true,
			wantServer:  "typescript-language-server",
			wantSupport: formatLSPUnknown,
			wantExt:     []string{"prettier"},
			wantAuto:    locales.FormatDefaultAutoTool("prettier"),
			wantHint:    true,
			wantWarn:    formatDefaultWarnNone,
		},
		{
			// Case 4: Neither LSP nor external tool (.conf)
			key:         ".conf",
			wantDisplay: ".conf",
			wantFile:    true,
			wantLSP:     false,
			wantAuto:    locales.FormatDefaultAutoNone(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnNone,
		},
		{
			// Error state: references disabled formatter (rust -> disabled-fmt)
			key:         "rust",
			wantDisplay: "Rust",
			wantFile:    false,
			wantLSP:     false,
			wantAuto:    locales.FormatDefaultAutoNone(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnDisabled,
		},
		{
			// Error state: references nonexistent formatter (.broken -> ghost)
			key:         ".broken",
			wantDisplay: ".broken",
			wantFile:    true,
			wantLSP:     false,
			wantAuto:    locales.FormatDefaultAutoNone(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnMissing,
		},
		{
			// Error state: lsp configured where no LSP exists (.nolsp -> lsp)
			key:         ".nolsp",
			wantDisplay: ".nolsp",
			wantFile:    true,
			wantLSP:     false,
			wantAuto:    locales.FormatDefaultAutoNone(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnNoLSP,
		},
		{
			// Error state: lsp configured where LSP is known unsupported (python -> lsp)
			key:         "python",
			wantDisplay: "Python",
			wantFile:    false,
			wantLSP:     true,
			wantServer:  "pyright",
			wantSupport: formatLSPUnsupported,
			wantAuto:    locales.FormatDefaultAutoNone(),
			wantHint:    false,
			wantWarn:    formatDefaultWarnLSPUnsupported,
		},
	} {
		t.Run(tc.key, func(t *testing.T) {
			row, ok := byKey[tc.key]
			if !ok {
				t.Fatalf("row %q missing from result", tc.key)
			}
			var gotExt []string
			gotMissing := false
			for _, s := range row.ExternalSources {
				gotExt = append(gotExt, s.Name)
				if s.Missing {
					gotMissing = true
				}
			}
			if row.DisplayName != tc.wantDisplay ||
				row.IsFileType != tc.wantFile ||
				row.HasLSP != tc.wantLSP ||
				row.LSPServer != tc.wantServer ||
				row.LSPSupport != tc.wantSupport ||
				!slices.Equal(gotExt, tc.wantExt) ||
				gotMissing != tc.wantMissing ||
				row.AutoLabel != tc.wantAuto ||
				row.ShowBothAutoHint != tc.wantHint ||
				row.WarningKind != tc.wantWarn {
				t.Errorf("row %q = %+v (ext=%v missing=%v), want display=%q file=%v lsp=%v server=%q support=%v ext=%v missing=%v auto=%q hint=%v warn=%v",
					tc.key, row, gotExt, gotMissing,
					tc.wantDisplay, tc.wantFile, tc.wantLSP, tc.wantServer, tc.wantSupport,
					tc.wantExt, tc.wantMissing, tc.wantAuto, tc.wantHint, tc.wantWarn)
			}
		})
	}

	// When both exist and explicit "lsp" is configured, hint hides while AutoLabel still resolves to external tool.
	explicitRows := formatDefaultRows(specs, lspSupport, formatters, look, map[string]string{"typescript": "lsp"}, nil)
	for _, r := range explicitRows {
		if r.Key == "typescript" {
			if r.ShowBothAutoHint {
				t.Error("expected ShowBothAutoHint=false when explicit lsp is selected")
			}
			if r.AutoLabel != locales.FormatDefaultAutoTool("prettier") {
				t.Errorf("AutoLabel = %q, want %q", r.AutoLabel, locales.FormatDefaultAutoTool("prettier"))
			}
		}
	}
}

func TestFormatDefaultOptionsFourCases(t *testing.T) {
	formatters := map[string]settings.Formatter{
		"prettier":     {Command: []string{"prettier"}, Languages: []string{"typescript"}},
		"nginx":        {Command: []string{"nginxfmt"}, FileTypes: []string{"nginx.conf"}},
		"disabled-fmt": {Command: []string{"disabled-fmt"}, Disabled: true},
	}
	look := map[string]formatLookResult{
		"nginx": {checked: true, found: false, err: "missing"},
	}

	optionValues := func(opts []formatDefaultOption) []string {
		out := make([]string, len(opts))
		for i, o := range opts {
			if o.Sep {
				out[i] = "---"
			} else {
				out[i] = o.Value
			}
		}
		return out
	}

	for _, tc := range []struct {
		name string
		row  formatDefaultRow
		want []string
	}{
		{
			name: "only external tool",
			row: formatDefaultRow{
				Key:             "nginx.conf",
				HasLSP:          false,
				ExternalSources: []formatDefaultExternalSource{{Name: "nginx", Missing: true}},
				AutoLabel:       locales.FormatDefaultAutoTool("nginx"),
			},
			want: []string{"", "nginx", "---", "prettier", "---", "off"},
		},
		{
			name: "only LSP",
			row: formatDefaultRow{
				Key:       "go",
				HasLSP:    true,
				LSPServer: "gopls",
				AutoLabel: locales.FormatDefaultAutoLSP(),
			},
			want: []string{"", "lsp", "---", "nginx", "prettier", "---", "off"},
		},
		{
			name: "both LSP and external tool",
			row: formatDefaultRow{
				Key:             "typescript",
				HasLSP:          true,
				LSPServer:       "typescript-language-server",
				ExternalSources: []formatDefaultExternalSource{{Name: "prettier"}},
				AutoLabel:       locales.FormatDefaultAutoTool("prettier"),
				Configured:      "lsp",
			},
			want: []string{"", "lsp", "prettier", "---", "nginx", "---", "off"},
		},
		{
			name: "neither LSP nor external tool",
			row: formatDefaultRow{
				Key:       ".conf",
				HasLSP:    false,
				AutoLabel: locales.FormatDefaultAutoNone(),
			},
			want: []string{"", "---", "nginx", "prettier", "---", "off"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := formatDefaultOptions(tc.row, formatters, look)
			if got := optionValues(opts); !slices.Equal(got, tc.want) {
				t.Errorf("options = %v, want %v", got, tc.want)
			}
			for _, o := range opts {
				if o.Value == "disabled-fmt" {
					t.Error("disabled formatter should not appear in dropdown options")
				}
				if o.Value == "nginx" && o.Note != locales.FormatFormatterNotFound() {
					t.Errorf("missing formatter note = %q, want %q", o.Note, locales.FormatFormatterNotFound())
				}
				if !o.Sep && o.Selected != (o.Value == tc.row.Configured) {
					t.Errorf("option %q selected = %v, want %v", o.Value, o.Selected, o.Value == tc.row.Configured)
				}
			}
		})
	}

	// No non-matching tools omits the extra separator.
	onlyOne := map[string]settings.Formatter{"prettier": formatters["prettier"]}
	opts := formatDefaultOptions(formatDefaultRow{
		Key:             "typescript",
		HasLSP:          true,
		ExternalSources: []formatDefaultExternalSource{{Name: "prettier"}},
	}, onlyOne, nil)
	if got, want := optionValues(opts), []string{"", "lsp", "prettier", "---", "off"}; !slices.Equal(got, want) {
		t.Errorf("options without other tools = %v, want %v", got, want)
	}
}

func TestFormatLookGenerationAndProbeSupport(t *testing.T) {
	st := formatSettingsState{gen: 3, looking: true}
	if st.applyLookResults(2, map[string]formatLookResult{"prettier": {checked: true, found: true}}) {
		t.Fatal("stale generation result was accepted")
	}
	if !st.looking || len(st.results) != 0 {
		t.Fatal("stale generation mutated state")
	}
	want := map[string]formatLookResult{"prettier": {checked: true, found: true, path: "/bin/prettier"}}
	if !st.applyLookResults(3, want) {
		t.Fatal("current generation result was rejected")
	}
	if st.looking || !reflect.DeepEqual(st.results, want) {
		t.Errorf("state after apply = %+v, want results=%+v", st, want)
	}

	w := Workbench{}
	specs := []lsp.ServerSpec{
		{Name: "gopls", Languages: []string{"go"}, Command: []string{"gopls"}},
		{Name: "pyright", Languages: []string{"python"}, Command: []string{"pyright-langserver", "--stdio"}},
		{Name: "clangd", Languages: []string{"c"}, Command: []string{"clangd", "--new-arg"}},
	}
	w.recordLSPProbe("gopls", []string{"gopls"}, true)
	w.recordLSPProbe("pyright", []string{"pyright-langserver", "--stdio"}, false)
	w.recordLSPProbe("clangd", []string{"clangd"}, true) // stale command

	sup := w.lspFormattingSupportFor(specs)
	if sup["gopls"] != formatLSPSupported {
		t.Errorf("gopls support = %v, want supported", sup["gopls"])
	}
	if sup["pyright"] != formatLSPUnsupported {
		t.Errorf("pyright support = %v, want unsupported", sup["pyright"])
	}
	if sup["clangd"] != formatLSPNone {
		t.Errorf("clangd with stale probed command = %v, want none/unknown", sup["clangd"])
	}
}

func TestFormatSettingsSearchAndFileTypeValidation(t *testing.T) {
	w := Workbench{
		set: settings.Settings{
			FormatFormatters: map[string]settings.Formatter{
				"nginx": {
					Command:   []string{"nginxfmt", "-"},
					FileTypes: []string{"nginx.conf"},
				},
			},
			FormatDefault: map[string]string{
				".conf": "nginx",
			},
		},
	}
	match := func(q string) func(...string) bool {
		return func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), strings.ToLower(q)) {
					return true
				}
			}
			return false
		}
	}
	for _, tc := range []struct {
		key   string
		query string
		want  bool
	}{
		{"format.formatters", "nginxfmt", true},
		{"format.formatters", "nginx.conf", true},
		{"format.formatters", "nonexistent-xyz", false},
		{"format.default", "TypeScript", true},
		{"format.default", ".conf", true},
		{"format.default", "gopls", true},
		{"format.default", "nonexistent-xyz", false},
	} {
		if got := w.settingMatches(tc.key, match(tc.query)); got != tc.want {
			t.Errorf("settingMatches(%q, %q) = %v, want %v", tc.key, tc.query, got, tc.want)
		}
	}

	for _, tc := range []struct {
		raw    string
		want   string
		wantOK bool
	}{
		{" nginx.conf ", "nginx.conf", true},
		{" .CONF ", ".conf", true},
		{"Dockerfile", "Dockerfile", true},
		{"", "", false},
		{".", "", false},
		{"..conf", "", false},
		{"a/b.conf", "", false},
		{`a\b.conf`, "", false},
	} {
		got, ok := normalizeDefaultFileTypeKey(tc.raw)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("normalizeDefaultFileTypeKey(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.wantOK)
		}
	}
}
