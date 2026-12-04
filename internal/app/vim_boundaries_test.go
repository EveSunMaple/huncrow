package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimReadOnlyRouting(t *testing.T) {
	for _, kind := range []tabKind{kindText, kindRevision} {
		tab := makeEditorTab(1, "readonly", "(one) two\nthree\n")
		tab.kind, tab.st.ReadOnly = kind, true
		w, q := vimTestWorkbench(tab)
		tt := vimRoutingTester(w)
		tt.ClickAt(110, 10)
		const original = "(one) two\nthree\n"
		tab.st.Select(0, 0)
		tt.Type("%")
		q.runOne(t)
		if tab.st.Cursor() != 4 {
			t.Fatalf("pair in read-only %v = %d", kind, tab.st.Cursor())
		}
		for _, key := range []string{"t", "o", "v", "y"} {
			tt.Type(key)
		}
		id := w.vimViewID(tab)
		for _, keys := range []string{"i", "a", "o", "dw", "cc", "x", "p", "rX", "J", "~", "u"} {
			selection, register := tab.st.Selection(), w.vim.register
			for _, key := range keys {
				tt.Type(string(key))
			}
			status := w.vimStatus(id)
			if !status.Active || !status.ReadOnly || status.Message.Code != vim.ReadOnly ||
				tab.st.Buffer.String() != original || tab.st.Buffer.CanUndo() ||
				tab.st.Selection() != selection || w.vim.register != register || status.PendingKeys != "" {
				t.Fatalf("read-only %v %q = %+v", kind, keys, status)
			}
		}
		tt.Key(ui.Ctrl, ui.KeyR)
		if w.vimStatus(id).Message.Code != vim.ReadOnly {
			t.Fatal("read-only Ctrl+R missed Vim")
		}
		tt.Type("/")
		prompt := w.vimStatus(id).PromptID
		w.setVimPromptText(prompt, "three")
		w.submitVimPrompt(prompt)
		q.runOne(t)
		if tab.st.Cursor() != len("(one) two\n") {
			t.Fatalf("read-only search cursor = %d", tab.st.Cursor())
		}
		dest := w.newUntitledTab()
		tt.Frame()
		tt.ClickAt(110, 10)
		tt.Type("p")
		if got := dest.st.Buffer.String(); got == "" || !strings.Contains(original, got) {
			t.Fatalf("cross-view read-only yank/paste = %q", got)
		}
	}
}

func TestVimTerminalAndDiff(t *testing.T) {
	for _, preset := range []keymap.Preset{keymap.PresetVSCode, keymap.PresetJetBrains} {
		tab := makeEditorTab(1, "active", "one\ntwo")
		w, _ := vimTestWorkbench(tab)
		w.goos = "darwin"
		w.keys = keymap.New(w.goos, keymap.PresetDefaults(preset, w.goos), nil)
		w.keyIdx = indexKeys(w.keys, w.goos)
		calls := 0
		w.cmds[actionProjectOpenRecent] = func() { calls++ }
		w.cmds["editor.replace"] = func() { calls++ }
		tt := vimRoutingTester(w)
		tt.ClickAt(110, 10)
		if err := tt.Click("Other control"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Ctrl, ui.KeyR)
		tt.ClickAt(110, 10)
		tt.Type("i")
		tt.Key(ui.Ctrl, ui.KeyR)
		if preset == keymap.PresetVSCode && calls != 2 {
			t.Fatalf("Ctrl+R in other control and Insert: %d calls", calls)
		}
		for _, key := range []ui.Key{ui.KeyR, ui.KeyD, ui.KeyU, ui.KeyI} {
			if w.termKey(&termSession{}, ui.Ctrl, key) {
				t.Fatalf("%s terminal took Ctrl+%v from its program", preset, key)
			}
		}
		toggled := false
		w.cmds["terminal.toggle"] = func() { toggled = true }
		toggle := w.shortcut("terminal.toggle")
		if !w.termKey(&termSession{}, toggle.Mods, toggle.Key) || !toggled {
			t.Fatalf("%s terminal whitelist did not toggle", preset)
		}
		tab.kind = kindDiff
		if status := w.vimStatus(w.vimViewID(tab)); status.Active || status.SuspendedReason != VimSuspendedDiff {
			t.Fatalf("diff status = %+v", status)
		}
	}
}

func TestVimCtrlOutsideCommandMode(t *testing.T) {
	for _, scope := range []string{"Insert", "unfocused", "disabled", "column"} {
		t.Run(scope, func(t *testing.T) {
			tab := makeEditorTab(1, "file", "one\ntwo")
			w, _ := vimTestWorkbench(tab)
			w.applySettings(w.set)
			w.keys = keymap.New(w.goos, nil, []keymap.Binding{
				{Keys: "ctrl+r", Action: "file.new"},
				{Keys: "ctrl+d", Action: "file.new"},
				{Keys: "ctrl+u", Action: "file.new"},
			})
			w.keyIdx = indexKeys(w.keys, w.goos)
			calls := 0
			w.cmds["file.new"] = func() { calls++ }
			tt := vimRoutingTester(w)
			tt.ClickAt(110, 10)
			switch scope {
			case "Insert":
				tt.Type("i")
			case "unfocused":
				if err := tt.Click("Other control"); err != nil {
					t.Fatal(err)
				}
			case "disabled", "column":
				s := w.set
				s.EditorVimMode = scope != "disabled"
				if scope == "column" {
					s.EditorSelectionMode = "column"
				}
				w.applySettings(s)
				tt.Frame()
			}
			for _, key := range []ui.Key{ui.KeyR, ui.KeyD, ui.KeyU} {
				tt.Key(ui.Ctrl, key)
			}
			if calls != 3 {
				t.Fatalf("only %d of the three Control keys reached their original bindings", calls)
			}
		})
	}
}
