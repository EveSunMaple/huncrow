package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
)

type modifierChordState struct {
	tap       keymap.ModifierTap
	prefix    keymap.Key
	deadline  time.Time
	repeating bool
}

func tappedModifier(code ui.KeyCode) keymap.Mods {
	switch code {
	case ui.CodeControlLeft, ui.CodeControlRight:
		return keymap.Ctrl
	case ui.CodeAltLeft, ui.CodeAltRight:
		return keymap.Alt
	case ui.CodeSuperLeft, ui.CodeSuperRight:
		return keymap.Meta
	default:
		return 0
	}
}

func (s *modifierChordState) clearPrefix() {
	s.prefix, s.deadline, s.repeating = keymap.Key{}, time.Time{}, false
}

func (s *modifierChordState) input(ev ui.InputEvent, keys *keymap.Keymap) string {
	switch ev.Kind {
	case ui.InputKeyDown, ui.InputKeyUp:
	case ui.InputText, ui.InputCompose, ui.InputCommand, ui.InputPointerDown:
		*s = modifierChordState{}
		return ""
	default:
		return ""
	}

	now := ev.Time
	if now.IsZero() {
		now = time.Now()
	}
	if s.prefix.Mods != 0 && !s.repeating && !now.Before(s.deadline) {
		s.clearPrefix()
	}
	ctx := keymap.Context{"editorFocus": true}
	mod, held := tappedModifier(ev.Code), keymapMods(ev.Mods)
	if ev.Kind == ui.InputKeyUp {
		if s.repeating && held&s.prefix.Mods == 0 {
			s.clearPrefix()
		}
		if mod != 0 {
			s.release(now, mod, held, keys, ctx)
		}
		return ""
	}
	if mod != 0 {
		s.tap.Down(now, mod, held, ev.Repeat)
		return ""
	}
	if ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight {
		s.tap.Other()
		return ""
	}
	return s.resolveKey(ev, keys, ctx)
}

func (s *modifierChordState) release(now time.Time, mod, held keymap.Mods, keys *keymap.Keymap, ctx keymap.Context) {
	tapped, ok := s.tap.Up(now, mod)
	if !ok || held != 0 {
		return
	}
	prefix := keymap.Key{Mods: tapped}
	if _, pending := keys.Resolve(keymap.Chord{prefix}, ctx); pending {
		s.prefix, s.deadline, s.repeating = prefix, now.Add(keymap.DoubleShiftDefaultWindow), false
	}
}

func (s *modifierChordState) resolveKey(ev ui.InputEvent, keys *keymap.Keymap, ctx keymap.Context) string {
	s.tap.Other()
	if s.prefix.Mods == 0 {
		return ""
	}
	key, ok := editorInputKey(ev)
	if ok && key.Mods&s.prefix.Mods != 0 {
		if action, _ := keys.Resolve(keymap.Chord{s.prefix, key}, ctx); action != "" {
			s.repeating = true
			return action
		}
	}
	s.clearPrefix()
	return ""
}

func (w *Workbench) syncModifierChord(c *ui.Context) {
	if t := w.modifierChordTab; t != nil && (w.hasModalOrOverlay() || w.termHasFocus || !t.editorHandle.Focused(c)) {
		w.modifierChord, w.modifierChordTab = modifierChordState{}, nil
	}
}

func (w *Workbench) editorModifierChord(t *docTab, ev ui.InputEvent) bool {
	if w.modifierChordTab != t {
		w.modifierChord, w.modifierChordTab = modifierChordState{}, t
	}
	if t == nil || w.hasModalOrOverlay() || w.termHasFocus {
		w.modifierChord, w.modifierChordTab = modifierChordState{}, nil
		return false
	}
	action := w.modifierChord.input(ev, w.keys)
	if action == "" {
		return false
	}
	t.colSel.clearRect()
	w.suppressEditorText = t
	w.pending = nil
	w.doubleShift.cancel()
	w.run(action)
	return true
}
