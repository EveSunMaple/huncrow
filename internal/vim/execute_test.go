package vim

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestVimExecute(t *testing.T) {
	for _, tc := range []struct {
		name string
		code MessageCode
		fail func(*editView)
	}{
		{"apply rejected", EditFailed, func(v *editView) { v.applyErr = errors.New("host refused") }},
		{"version changed", StaleSnapshot, func(v *editView) { v.version++ }},
		{"selection changed", StaleSnapshot, func(v *editView) { v.state.selection = caret(1) }},
		{"buffer replaced", StaleSnapshot, func(v *editView) { v.bufferID++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := newEditView(editState{text: "one two"}, nil)
			reg := Register{Kind: RegisterCharacterwise, Text: "previous"}
			wantReg := reg
			reads := 0
			view.onRead = func() {
				reads++
				if reads == 2 {
					tc.fail(view)
				}
			}
			req := feedText(t, &view.session, "c", "w")
			err := view.session.Execute(req, Host{Editor: view, Register: &reg})
			if err == nil || view.session.Status().Message.Code != tc.code {
				t.Fatalf("execute error = %v, status = %+v", err, view.session.Status())
			}
			if view.state.text != "one two" || len(view.steps) != 0 || reg != wantReg || view.session.Status().Mode != Normal {
				t.Fatal("rejected change committed editor state, register or mode")
			}
		})
	}
	t.Run("visual search computes its long line selection before publishing", testVisualSearchWorker)
}

type visualSearchView struct {
	*editView
	text Text
}

func (v visualSearchView) Read() Frame {
	frame := v.editView.Read()
	frame.Text = v.text
	return frame
}

type searchPhaseText struct {
	Text
	canSlice func() bool
}

func (text searchPhaseText) Slice(start, end int) string {
	if !text.canSlice() {
		panic("Visual search read snapshot bytes while publishing on the session goroutine")
	}
	return text.Text.Slice(start, end)
}

func testVisualSearchWorker(t *testing.T) {
	prefix := strings.Repeat("e\u0301", 60_000)
	const hit = "👩‍💻"
	view := newEditView(editState{text: prefix + hit + "tail"}, nil)
	computing := false
	text := searchPhaseText{Text: view.Read().Text, canSlice: func() bool { return computing }}
	host := Host{
		Editor: visualSearchView{editView: view, text: text},
		Search: func(_ Frame, compute func(context.Context) (SearchResult, error), publish func(SearchResult, error)) {
			computing = true
			result, err := compute(t.Context())
			computing = false
			publish(result, err)
		},
	}
	req := Request{Kind: RequestSearch, Mode: Visual, Direction: Forward, PromptText: hit}
	if err := view.session.Execute(req, host); err != nil {
		t.Fatal(err)
	}
	status := view.session.Status()
	if status.Searching || status.Match == nil || status.Match.Start != len(prefix) ||
		view.state.selection != (Selection{Anchor: 0, Head: len(prefix) + len(hit)}) {
		t.Fatalf("long Visual search = %+v, selection %+v", status, view.state.selection)
	}
}

func TestVimResultOwnership(t *testing.T) {
	view := newEditView(editState{text: "one two two"}, nil)
	var finish []func()
	host := Host{Editor: view, Search: func(_ Frame, compute func(context.Context) (SearchResult, error), done func(SearchResult, error)) {
		result, err := compute(t.Context())
		finish = append(finish, func() { done(result, err) })
	}}
	req := Request{Kind: RequestSearch, Direction: Forward, PromptText: "two"}
	for range 2 {
		if err := view.session.Execute(req, host); err != nil {
			t.Fatal(err)
		}
	}
	finish[0]()
	if !view.session.Status().Searching || view.state.selection != caret(0) {
		t.Fatal("old result changed the new search")
	}
	finish[1]()
	if status := view.session.Status(); status.Searching || status.Match == nil || status.Match.Start != 4 || view.state.selection != caret(4) {
		t.Fatalf("new search did not apply: %+v, %+v", status, view.state.selection)
	}
	if err := view.session.Execute(req, host); err != nil {
		t.Fatal(err)
	}
	view.state.selection = caret(2)
	finish[2]()
	if status := view.session.Status(); status.Searching || status.Match != nil || view.state.selection != caret(2) {
		t.Fatalf("changed selection accepted an old result: %+v, %+v", status, view.state.selection)
	}
}
