package format

import (
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestPresets(t *testing.T) {
	presets := Presets()
	cfg := Config{Formatters: make(map[string]settings.Formatter, len(presets))}
	for _, p := range presets {
		if err := settings.ValidFormatterName(p.ID); err != nil {
			t.Errorf("preset ID %q: %v", p.ID, err)
		}
		if _, exists := cfg.Formatters[p.ID]; exists {
			t.Errorf("duplicate preset ID %q", p.ID)
		}
		cfg.Formatters[p.ID] = p.Formatter
		if field, err := p.Formatter.Validate(); err != nil {
			t.Errorf("preset %q, field %q: %v", p.ID, field, err)
		}
		homepage, err := url.Parse(p.Homepage)
		if p.Name == "" || err != nil || homepage.Scheme != "https" || homepage.Host == "" {
			t.Errorf("preset %q has missing name or invalid homepage: %+v", p.ID, p)
		}
	}
	checkCandidates(t, Resolve(cfg, "/etc/nginx/nginx.conf", "", LSPUnavailable), LSPUnavailable, []string{"nginx"})
	checkCandidates(t, Resolve(cfg, "/etc/other.conf", "", LSPUnavailable), LSPUnavailable, nil)
	checkCandidates(t, Resolve(cfg, "styles.css", "", LSPUnavailable), LSPUnavailable, []string{"prettier"})
}

func TestPresetsAreIndependent(t *testing.T) {
	want := slices.Clone(Presets())
	for i := range want {
		want[i].Formatter = want[i].Formatter.Clone()
	}
	changed := Presets()
	for i := range changed {
		p := &changed[i]
		p.ID = "changed"
		p.Formatter.Command[0] = "changed"
		if len(p.Formatter.Languages) > 0 {
			p.Formatter.Languages[0] = "changed"
		}
		if len(p.Formatter.FileTypes) > 0 {
			p.Formatter.FileTypes[0] = "changed"
		}
		if p.Formatter.Env != nil {
			p.Formatter.Env["KEY"] = "changed"
		}
	}
	if got := Presets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("changing presets affected later results: %+v", got)
	}
}
