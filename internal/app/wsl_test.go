package app

import (
	"testing"

	"github.com/Licoy/huncrow/internal/wsl"
)

func TestWSLPickerItemsAndActionSupport(t *testing.T) {
	win := newTestWorkbench(t, "windows")
	win.cmds = win.commands()

	if !win.supportsAction(actionWSLOpenFolder) || !win.supportsAction(actionWSLNewTerminal) {
		t.Fatalf("expected WSL actions supported on windows")
	}
	if win.cmds[actionWSLOpenFolder] == nil || win.cmds[actionWSLNewTerminal] == nil {
		t.Fatalf("expected WSL actions registered on windows")
	}

	mac := newTestWorkbench(t, "darwin")
	if mac.supportsAction(actionWSLOpenFolder) || mac.supportsAction(actionWSLNewTerminal) {
		t.Fatalf("expected WSL actions unsupported on darwin")
	}

	win.wsl = wslState{
		distros: []wsl.Distro{
			{Name: "Debian", State: "Stopped", Version: 2},
			{Name: "Ubuntu", State: "Running", Version: 2, Default: true},
		},
	}
	items := win.wslPickerItems("")
	if len(items) != 2 || items[0].title != "Ubuntu" || items[1].title != "Debian" {
		t.Fatalf("wslPickerItems(\"\") = %+v, want Ubuntu (default) first then Debian", items)
	}

	filtered := win.wslPickerItems("deb")
	if len(filtered) != 1 || filtered[0].title != "Debian" {
		t.Fatalf("wslPickerItems(\"deb\") = %+v, want only Debian", filtered)
	}

	win.wsl = wslState{err: wsl.ErrNotInstalled}
	missing := win.wslPickerItems("")
	if len(missing) != 1 || !missing[0].disabled {
		t.Fatalf("wslPickerItems(ErrNotInstalled) = %+v, want single disabled row", missing)
	}
}

func TestWSLPathFormatting(t *testing.T) {
	p := `\\wsl.localhost\Ubuntu\home\eazed\proj`
	if got := projectBaseName(p); got != "proj" {
		t.Fatalf("projectBaseName(%q) = %q, want proj", p, got)
	}
	if got := projectBaseName(`\\wsl.localhost\Ubuntu\`); got != "Ubuntu" {
		t.Fatalf("projectBaseName(root) = %q, want Ubuntu", got)
	}
	if got := formatDisplayPath(p, ""); got != "WSL: Ubuntu · /home/eazed/proj" {
		t.Fatalf("formatDisplayPath = %q", got)
	}
	if got := formatParentPath(p, ""); got != "WSL: Ubuntu · /home/eazed" {
		t.Fatalf("formatParentPath = %q", got)
	}
}
