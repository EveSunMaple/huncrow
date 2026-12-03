package settings

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestLoadFormatSettingsAndClone(t *testing.T) {
	const source = `{
		"editor.formatOnSave": true,
		"format.formatters": {
			"prettier": {
				"command": ["prettier", "--stdin-filepath", "${file}"],
				"languages": ["typescript"],
				"fileTypes": [".Vue", "nginx.conf"],
				"env": {"NO_COLOR": ""},
				"input": "stdin",
				"disabled": true
			},
			"nginx.fmt-1": {"command": ["nginxfmt", "${file}"], "input": "file"}
		},
		"format.default": {
			"go": "lsp",
			"markdown": "off",
			" .vue ": "prettier",
			"nginx.conf": "nginx.fmt-1",
			"typescript": "not-installed"
		}
	}`
	want := Defaults()
	want.EditorFormatOnSave = true
	want.FormatFormatters = map[string]Formatter{
		"prettier": {
			Command:   []string{"prettier", "--stdin-filepath", "${file}"},
			Languages: []string{"typescript"},
			FileTypes: []string{".Vue", "nginx.conf"},
			Env:       map[string]string{"NO_COLOR": ""},
			Input:     "stdin",
			Disabled:  true,
		},
		"nginx.fmt-1": {Command: []string{"nginxfmt", "${file}"}, Input: "file"},
	}
	want.FormatDefault = map[string]string{
		"go": "lsp", "markdown": "off", " .vue ": "prettier", "nginx.conf": "nginx.fmt-1", "typescript": "not-installed",
	}
	path := writeSettings(t, source)
	assertLoadedSettings(t, path, want, nil)

	clone := want.Clone()
	clone.FormatDefault["go"] = "off"
	delete(clone.FormatFormatters, "nginx.fmt-1")
	formatter := clone.FormatFormatters["prettier"]
	formatter.Command[0] = "other"
	formatter.Languages[0] = "other"
	formatter.FileTypes[0] = ".other"
	formatter.Env["NO_COLOR"] = "1"
	assertLoadedSettings(t, path, want, nil)
}

func TestInvalidFormatterJSON(t *testing.T) {
	for _, test := range []struct{ value, message string }{
		{`null`, "expected a formatter object"},
		{`["fmt"]`, "expected a formatter object"},
		{`true`, "expected a formatter object"},
		{`{"command":["fmt"],"Command":["other"]}`, `unknown field "Command"`},
		{`{"command":["fmt"],"extra":false}`, `unknown field "extra"`},
		{`{"command":"fmt"}`, "command:"},
		{`{"command":[null],"command":["fmt"]}`, "command: null"},
		{`{"command":["fmt"],"env":{"NAME":null}}`, "env: null"},
		{`{"command":["fmt"],"disabled":null}`, "disabled: null"},
	} {
		t.Run(test.value, func(t *testing.T) {
			var formatter Formatter
			if err := json.Unmarshal([]byte(test.value), &formatter); err == nil || !strings.Contains(err.Error(), test.message) {
				t.Errorf("Unmarshal error = %v, want %q", err, test.message)
			}
		})
	}
}

func TestLoadInvalidFormatSettings(t *testing.T) {
	for _, test := range []struct{ key, value, message string }{
		{editorFormatOnSaveKey, `"false"`, "bool"},
		{formatFormattersKey, `null`, "null is not supported"},
		{formatFormattersKey, `{"custom":null}`, "null is not supported"},
		{formatFormattersKey, `{"custom":["fmt"]}`, "expected a formatter object"},
		{formatFormattersKey, `{"custom":{}}`, `"custom".command`},
		{formatFormattersKey, `{"custom":{"command":[]}}`, `"custom".command`},
		{formatFormattersKey, `{"custom":{"command":["fmt",""]}}`, `"custom".command`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"fileTypes":[".d.ts"]}}`, `"custom".fileTypes`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"fileTypes":["folder/file"]}}`, `"custom".fileTypes`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"input":"STDIN"}}`, `"custom".input`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"env":{"BAD=NAME":""}}}`, `"custom".env`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"env":{"NAME":"\u0000"}}}`, `"custom".env`},
		{formatFormattersKey, `{"custom":{"command":["fmt"],"comand":[]}}`, `unknown field "comand"`},
		{formatFormattersKey, `{"AuTo":{"command":["fmt"]}}`, "reserved formatter name"},
		{formatDefaultKey, `[]`, "cannot unmarshal array"},
		{formatDefaultKey, `{" ": "lsp"}`, "non-blank default formatter key"},
		{formatDefaultKey, `{"go": ""}`, `"go":`},
		{formatDefaultKey, `{"go": "1 invalid"}`, `"go":`},
		{formatDefaultKey, `{"go": "LSP"}`, "reserved formatter name"},
		{formatDefaultKey, `{"go": "auto"}`, "reserved formatter name"},
		{formatDefaultKey, `{"go": null}`, "null is not supported"},
	} {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			path := writeSettings(t, "{\n  \""+test.key+"\": "+test.value+"\n}\n")
			got, warnings, err := Load(path)
			if err != nil || !reflect.DeepEqual(got, Defaults()) {
				t.Fatalf("Load = %+v, error = %v, want defaults", got, err)
			}
			if len(warnings) != 1 || warnings[0].Key != test.key || warnings[0].Line != 2 || !strings.Contains(warnings[0].Msg, test.message) {
				t.Fatalf("Load warnings = %v, error = %v, want %q on line 2", warnings, err, test.message)
			}
		})
	}
}

func TestValidFormatterName(t *testing.T) {
	for _, name := range []string{"x", "2d-format_1.0", strings.Repeat("a", 64)} {
		if err := ValidFormatterName(name); err != nil {
			t.Errorf("ValidFormatterName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "-fmt", "_fmt", ".fmt", "A B", "é", "lSp", "oFf", "aUtO", strings.Repeat("a", 65)} {
		if err := ValidFormatterName(name); err == nil {
			t.Errorf("ValidFormatterName(%q) accepted an invalid name", name)
		}
	}
}

func TestSaveFormatSettingsPreservesJSONC(t *testing.T) {
	const source = `// Workbench settings
{
  "editor.formatOnSave" /* setting note */ : // format dirty buffers
    true,
  "format.formatters": {
    "nginx": { "command": ["nginxfmt", "${file}"], "input": "file", }, // nginx program
    "prettier": {
      "command": ["prettier", "--stdin-filepath", "${file}"], // use the document's file type
      "languages": ["typescript"],
    }, // prefer project prettier
  },
  "format.default": {
    "go": "lsp", // use gopls
    "typescript": "prettier",
  },
  "future.option" : [1, 2,], // preserve unrelated
}
`
	path := writeSettings(t, source)
	set, warnings, err := Load(path)
	if err != nil || len(warnings) != 1 || warnings[0].Key != "future.option" {
		t.Fatalf("Load warnings = %v, error = %v", warnings, err)
	}
	saveAndCheck(t, path, set, source)

	set.FormatFormatters["nginx"] = Formatter{Command: []string{"nginxfmt", "--check", "${file}"}, Input: "file"}
	set.FormatDefault["go"] = "off"
	want := strings.NewReplacer(
		`{ "command": ["nginxfmt", "${file}"], "input": "file", }`, `{"command":["nginxfmt","--check","${file}"],"input":"file"}`,
		`"go": "lsp"`, `"go": "off"`,
	).Replace(source)
	saveAndCheck(t, path, set, want)
	assertLoadedSettings(t, path, set, []string{"future.option"})

	if err := Save(path, Defaults()); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, Defaults(), []string{"future.option"})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, comment := range []string{
		"// Workbench settings", "/* setting note */", "// format dirty buffers",
		"// nginx program", "// use the document's file type", "// prefer project prettier",
		"// use gopls", `"future.option" : [1, 2,], // preserve unrelated`,
	} {
		if !strings.Contains(string(data), comment) {
			t.Errorf("Save removed %q from:\n%s", comment, data)
		}
	}
}

func TestSaveExplicitFormatDefaults(t *testing.T) {
	const source = `{
  "editor.formatOnSave": false, // opt-in only
  "format.formatters": { /* no custom tools */ },
  "format.default": { /* use automatic selection */ },
}
`
	path := writeSettings(t, source)
	assertLoadedSettings(t, path, Defaults(), nil)
	set := Defaults()
	set.FormatFormatters = nil
	set.FormatDefault = nil
	saveAndCheck(t, path, set, source)
}
