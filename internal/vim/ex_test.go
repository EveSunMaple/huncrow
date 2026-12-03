package vim

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestVimEx(t *testing.T) {
	for _, tt := range []struct {
		text string
		want Action
	}{
		{"w", Save},
		{"q", Close},
		{"wq", SaveAndClose},
		{"\t redo\u3000", Redo},
		{"", ActionNone},
		{"\t\u3000", ActionNone},
	} {
		if action, err := ParseEx(tt.text); err != nil || action != tt.want {
			t.Errorf("ParseEx(%q) = %v, %v, want %v", tt.text, action, err, tt.want)
		}
	}
	for _, text := range []string{"w file", "q!", "s/a/b/", "%s", "w|q", "W", "w q", " q\nw ", ":w", "redo 2"} {
		action, err := ParseEx(text)
		var command *CommandError
		if action != ActionNone || !errors.As(err, &command) || command.Code != UnknownCommand || !slices.Equal(command.Args, []string{strings.TrimSpace(text)}) {
			t.Errorf("ParseEx(%q) = %v, %#v", text, action, err)
		}
	}
	var s Session
	feedText(t, &s, ":")
	s.SetPromptText("redo")
	req, consumed := s.SubmitPrompt()
	if !consumed || req.Kind != RequestAction || req.PromptKind != PromptEx {
		t.Fatalf("Ex redo submission = %+v, %v", req, consumed)
	}
	if action, err := ParseEx(req.PromptText); err != nil || action != Redo {
		t.Fatalf("Ex redo intent = %v, %v", action, err)
	}
}
