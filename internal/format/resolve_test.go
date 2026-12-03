package format

import (
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestResolveAutomatic(t *testing.T) {
	cfg := Config{Formatters: map[string]settings.Formatter{
		"z-lang":   {Languages: []string{"shellscript"}},
		"a-file":   {FileTypes: []string{".sh"}},
		"disabled": {Languages: []string{"shellscript"}, Disabled: true},
		"manual":   {Command: []string{"manual"}},
	}}
	for _, tt := range []struct {
		name, path, lang string
		lsp              LSPState
		want             []string
	}{
		{name: "external only", path: "app.SH", lsp: LSPUnavailable, want: []string{"a-file"}},
		{name: "LSP only", path: "main.go", lang: "go", lsp: LSPSupported, want: []string{"lsp"}},
		{name: "both", path: "app.sh", lang: "shellscript", lsp: LSPSupported, want: []string{"a-file", "z-lang", "lsp"}},
		{name: "neither", path: "notes.txt", lsp: LSPUnavailable},
		{name: "pending", path: "main.go", lang: "go", lsp: LSPPending, want: []string{"lsp"}},
		{name: "pending with external", path: "app.sh", lsp: LSPPending, want: []string{"a-file", "lsp"}},
		{name: "unsupported", path: "app.sh", lang: "shellscript", lsp: LSPUnsupported, want: []string{"a-file", "z-lang"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(cfg, tt.path, tt.lang, tt.lsp)
			checkCandidates(t, got, tt.lsp, tt.want)
			if got.Key != "" || got.Err != nil || got.Off || got.Explicit || got.Ambiguous != (len(tt.want) > 1) {
				t.Fatalf("unexpected automatic resolution: %+v", got)
			}
			var want string
			if len(tt.want) > 0 {
				want = tt.want[0]
			}
			checkChosen(t, got, tt.lsp, want)
		})
	}
}

func TestResolveDefaults(t *testing.T) {
	formatters := map[string]settings.Formatter{
		"a-manual": {Command: []string{"manual"}},
		"z-auto":   {FileTypes: []string{".conf"}},
		"disabled": {FileTypes: []string{".conf"}, Disabled: true},
	}
	for _, tt := range []struct {
		name, key, chosen string
		defaults          map[string]string
		lsp               LSPState
		want              []string
		err               error
		off               bool
	}{
		{name: "basename wins and adds unmatched formatter", key: "nginx.conf", chosen: "a-manual",
			defaults: map[string]string{"nginx.conf": "a-manual", ".conf": "off", "ini": "lsp"}, lsp: LSPSupported,
			want: []string{"a-manual", "z-auto", "lsp"}},
		{name: "extension wins", key: ".conf", chosen: "z-auto",
			defaults: map[string]string{".conf": "z-auto", "ini": "off"}, lsp: LSPSupported, want: []string{"z-auto", "lsp"}},
		{name: "language", key: "ini", chosen: "lsp",
			defaults: map[string]string{"ini": "lsp"}, lsp: LSPSupported, want: []string{"z-auto", "lsp"}},
		{name: "off", key: "nginx.conf", off: true,
			defaults: map[string]string{"nginx.conf": "off", ".conf": "z-auto"}, lsp: LSPSupported, want: []string{"z-auto", "lsp"}},
		{name: "LSP pending", key: ".conf", chosen: "lsp",
			defaults: map[string]string{".conf": "lsp"}, lsp: LSPPending, want: []string{"z-auto", "lsp"}},
		{name: "LSP unavailable", key: ".conf", err: ErrLSPUnavailable,
			defaults: map[string]string{".conf": "lsp", "ini": "z-auto"}, lsp: LSPUnavailable, want: []string{"z-auto"}},
		{name: "LSP unsupported", key: ".conf", err: ErrLSPUnavailable,
			defaults: map[string]string{".conf": "lsp"}, lsp: LSPUnsupported, want: []string{"z-auto"}},
		{name: "missing", key: "nginx.conf", err: ErrFormatterNotFound,
			defaults: map[string]string{"nginx.conf": "missing", ".conf": "z-auto"}, lsp: LSPSupported, want: []string{"z-auto", "lsp"}},
		{name: "disabled", key: "ini", err: ErrFormatterDisabled,
			defaults: map[string]string{"ini": "disabled"}, lsp: LSPSupported, want: []string{"z-auto", "lsp"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(Config{Formatters: formatters, Default: tt.defaults}, "/etc/nginx/nginx.conf", "ini", tt.lsp)
			checkCandidates(t, got, tt.lsp, tt.want)
			checkChosen(t, got, tt.lsp, tt.chosen)
			if got.Key != tt.key || got.Err != tt.err || got.Off != tt.off || got.Ambiguous || got.Explicit != (tt.chosen != "") {
				t.Fatalf("unexpected explicit resolution: %+v", got)
			}
		})
	}
}

func checkCandidates(t *testing.T, got Resolution, lsp LSPState, want []string) {
	t.Helper()
	if len(got.Candidates) != len(want) {
		t.Fatalf("candidates = %+v, want %v", got.Candidates, want)
	}
	for i, name := range want {
		checkCandidate(t, got.Candidates[i], lsp, name)
	}
}

func checkChosen(t *testing.T, got Resolution, lsp LSPState, want string) {
	t.Helper()
	if want == "" {
		if got.Chosen != nil {
			t.Fatalf("chosen = %+v, want nil", got.Chosen)
		}
		return
	}
	if got.Chosen == nil {
		t.Fatalf("chosen = nil, want %q", want)
	}
	checkCandidate(t, *got.Chosen, lsp, want)
}

func checkCandidate(t *testing.T, got Candidate, lsp LSPState, want string) {
	t.Helper()
	kind, pending := KindExternal, false
	if want == "lsp" {
		kind, pending, want = KindLSP, lsp == LSPPending, ""
	}
	if got.Kind != kind || got.Name != want || got.Pending != pending {
		t.Fatalf("candidate = %+v, want kind=%v name=%q pending=%v", got, kind, want, pending)
	}
}

func TestResolveFileTypes(t *testing.T) {
	cfg := Config{Formatters: map[string]settings.Formatter{
		"filename":  {FileTypes: []string{"nginx.conf", "Dockerfile"}},
		"extension": {FileTypes: []string{".CONF", ".BASHRC"}},
		"empty":     {Languages: []string{""}},
	}}
	for _, tt := range []struct {
		path string
		want []string
	}{
		{path: "Dockerfile", want: []string{"filename"}},
		{path: "dockerfile"},
		{path: "/etc/NGINX.conf", want: []string{"extension"}},
		{path: `\\wsl.localhost\Debian\etc\nginx.conf`, want: []string{"extension", "filename"}},
		{path: ".bashrc", want: []string{"extension"}},
		{},
	} {
		t.Run(tt.path, func(t *testing.T) {
			checkCandidates(t, Resolve(cfg, tt.path, "", LSPUnavailable), LSPUnavailable, tt.want)
		})
	}
}

func TestResolveFormatterCopies(t *testing.T) {
	f := settings.Formatter{
		Command: []string{"tool"}, Languages: []string{"go"}, FileTypes: []string{".go"}, Env: map[string]string{"KEY": "value"},
	}
	got := Resolve(Config{Formatters: map[string]settings.Formatter{"tool": f}}, "main.go", "go", LSPUnavailable)
	checkChosen(t, got, LSPUnavailable, "tool")
	got.Chosen.Formatter.Command[0] = "changed"
	got.Chosen.Formatter.Languages[0] = "changed"
	got.Chosen.Formatter.FileTypes[0] = "changed"
	got.Chosen.Formatter.Env["KEY"] = "changed"
	for _, candidate := range []settings.Formatter{got.Candidates[0].Formatter, f} {
		if candidate.Command[0] != "tool" || candidate.Languages[0] != "go" ||
			candidate.FileTypes[0] != ".go" || candidate.Env["KEY"] != "value" {
			t.Fatalf("chosen formatter shares data with %+v", candidate)
		}
	}
	got.Candidates[0].Formatter.Command[0] = "changed"
	if f.Command[0] != "tool" {
		t.Fatal("candidate formatter shares data with the configuration")
	}
}

func TestKeys(t *testing.T) {
	for _, tt := range []struct {
		path, lang string
		want       []string
	}{
		{path: "/site/Nginx.CONF", lang: "ini", want: []string{"Nginx.CONF", ".conf", "ini"}},
		{path: `\\wsl.localhost\Ubuntu\work\Nginx.CONF`, lang: "ini", want: []string{"Nginx.CONF", ".conf", "ini"}},
		{path: "Dockerfile", want: []string{"Dockerfile"}},
		{path: ".BASHRC", want: []string{".BASHRC", ".bashrc"}},
		{lang: "go", want: []string{"go"}},
		{},
	} {
		if got := Keys(tt.path, tt.lang); !slices.Equal(got, tt.want) {
			t.Errorf("Keys(%q, %q) = %v, want %v", tt.path, tt.lang, got, tt.want)
		}
	}
}
