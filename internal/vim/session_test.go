package vim

import (
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestVimModeEnum(t *testing.T) {
	var s Session
	if !reflect.DeepEqual(s.Status(), Status{Mode: Normal}) {
		t.Fatalf("zero session = %+v", s.Status())
	}
	for _, tc := range []struct {
		key    string
		kind   RequestKind
		motion Motion
		edit   EditCommand
	}{
		{"i", RequestMode, MotionInsertBefore, EditNone}, {"a", RequestMode, MotionInsertAfter, EditNone},
		{"I", RequestMode, MotionFirstNonBlank, EditNone}, {"A", RequestMode, MotionInsertEnd, EditNone},
		{"o", RequestEdit, MotionNone, EditOpenBelow}, {"O", RequestEdit, MotionNone, EditOpenAbove},
	} {
		want := Request{Kind: tc.kind, TargetMode: Insert, Motion: tc.motion, Edit: tc.edit, Count: 1}
		if req := feedText(t, &s, tc.key); req != want || s.Status().Mode != Normal {
			t.Errorf("%q = %+v, %+v, want %+v", tc.key, req, s.Status(), want)
		}
		s.Finish(Result{Mode: new(Insert), Cursor: &CursorState{Head: 10}, Message: Message{Code: ReadOnly, Severity: SeverityError}})
		if status := s.Status(); status.Mode != Normal || status.Cursor.Head != 0 || status.Message.Code != ReadOnly {
			t.Errorf("rejected %q = %+v", tc.key, status)
		}
	}
	req := feedText(t, &s, "i")
	s.Finish(Result{Success: true, Mode: &req.TargetMode})
	for _, key := range []Key{{Text: "w"}, {Text: "e\u0301中文"}, {Kind: KeyEnter}, {Kind: KeyTab}, {Kind: KeyBackspace}, {Kind: KeyUp}, {Kind: KeyRedo}, {Kind: KeyNative}} {
		if req, consumed := s.Feed(key); consumed || req != (Request{}) || s.Status().Mode != Insert {
			t.Errorf("Insert Feed(%+v) = %+v, %v, %+v", key, req, consumed, s.Status())
		}
	}
	leave, consumed := s.Feed(Key{Kind: KeyEscape})
	if !consumed || leave.Kind != RequestMode || leave.Mode != Insert || leave.TargetMode != Normal || leave.Motion != MotionExitInsert || s.Status().Mode != Insert {
		t.Fatalf("Insert Esc = %+v, %v, %+v", leave, consumed, s.Status())
	}
	s.Finish(Result{Success: true, Mode: &leave.TargetMode})
	for _, step := range []struct {
		key    string
		target Mode
	}{{"v", Visual}, {"V", VisualLine}, {"v", Visual}, {"v", Normal}, {"V", VisualLine}, {"V", Normal}, {"V", VisualLine}} {
		before := s.Status().Mode
		req := feedText(t, &s, step.key)
		if req.Kind != RequestSelect || req.Mode != before || req.TargetMode != step.target || s.Status().Mode != before {
			t.Fatalf("%s = %+v, %+v, want target %d", step.key, req, s.Status(), step.target)
		}
		s.Finish(Result{Success: true, Mode: &req.TargetMode})
	}
	visualCursor := CursorState{Anchor: 11, Head: 4}
	s.Finish(Result{Success: true, Cursor: &visualCursor})
	for _, tc := range []struct {
		keys     []string
		operator Operator
		edit     EditCommand
	}{{[]string{"d"}, OperatorDelete, EditNone}, {[]string{"c"}, OperatorChange, EditNone}, {[]string{"y"}, OperatorYank, EditNone},
		{[]string{"r", "x"}, OperatorNone, EditReplaceChar}, {[]string{"J"}, OperatorNone, EditJoin}, {[]string{"~"}, OperatorNone, EditToggleCase}} {
		if req := feedText(t, &s, tc.keys...); req.Kind != RequestEdit || req.Mode != VisualLine || req.Operator != tc.operator || req.Edit != tc.edit {
			t.Errorf("VisualLine %q = %+v", tc.keys, req)
		}
	}
	s.Finish(Result{Mode: new(Insert), Cursor: &CursorState{}, Message: Message{Code: ReadOnly}})
	if status := s.Status(); status.Mode != VisualLine || status.Cursor != visualCursor || status.Message.Code != ReadOnly {
		t.Fatalf("read-only VisualLine edit = %+v", status)
	}
	if got, ok := s.Feed(Key{Kind: KeyEscape}); !ok || got.Kind != RequestSelect || got.Mode != VisualLine || got.TargetMode != Normal {
		t.Errorf("VisualLine Esc = %+v, %v", got, ok)
	}
	for _, mode := range []Mode{Visual, VisualLine} {
		for _, prefix := range []string{"2", "2r", "10000"} {
			var s Session
			s.Finish(Result{Success: true, Mode: &mode, Cursor: &visualCursor})
			feedText(t, &s, strings.Split(prefix, "")...)
			got, ok := s.Feed(Key{Kind: KeyEscape})
			want := Request{Kind: RequestSelect, Mode: mode, TargetMode: Normal, Count: 1}
			if !ok || got != want || s.Status().PendingKeys != "" || s.Status().Cursor != visualCursor {
				t.Fatalf("mode %d, %s Esc = %+v, %v, %+v, want %+v", mode, prefix, got, ok, s.Status(), want)
			}
			collapsed := CursorState{Anchor: visualCursor.Head, Head: visualCursor.Head}
			s.Finish(Result{Success: true, Mode: &got.TargetMode, Cursor: &collapsed})
			if req := feedText(t, &s, "d"); req != (Request{}) || s.Status().Mode != Normal || s.Status().Cursor != collapsed || s.Status().Awaiting != AwaitingMotion {
				t.Errorf("d after %s Esc = %+v, %+v", prefix, req, s.Status())
			}
		}
	}
}

func TestVimPromptState(t *testing.T) {
	var s Session
	if req := feedText(t, &s, ":"); req != (Request{}) || s.Status().PromptKind != PromptEx {
		t.Fatalf("open Ex = %+v, %+v", req, s.Status())
	}
	s.SetPromptText("  redo ")
	if req, consumed := s.Feed(Key{Text: "文"}); consumed || req != (Request{}) || s.Status().PromptText != "  redo " {
		t.Errorf("prompt text input = %+v, %v, %+v", req, consumed, s.Status())
	}
	want := Request{Kind: RequestAction, Count: 1, PromptKind: PromptEx, PromptText: "  redo "}
	if req, consumed := s.Feed(Key{Kind: KeyEnter}); !consumed || req != want {
		t.Fatalf("Ex submit = %+v, %v, want %+v", req, consumed, want)
	}
	if req, consumed := s.SubmitPrompt(); consumed || req != (Request{}) || s.Status().PromptKind != PromptNone {
		t.Fatalf("second submission = %+v, %v, %+v", req, consumed, s.Status())
	}
	if req, consumed := s.Feed(Key{Kind: KeyEnter}); !consumed || req != (Request{}) {
		t.Errorf("second Enter = %+v, %v", req, consumed)
	}
	feedText(t, &s, ":")
	s.SetPromptText(" \t ")
	if req, consumed := s.SubmitPrompt(); !consumed || req != (Request{}) {
		t.Errorf("blank Ex = %+v, %v", req, consumed)
	}
	feedText(t, &s, "?")
	if req, consumed := s.SubmitPrompt(); !consumed || req != (Request{}) || s.Status().Message.Code != NoPreviousSearch {
		t.Errorf("empty query without history = %+v, %v, %+v", req, consumed, s.Status())
	}
	feedText(t, &s, "/")
	s.SetPromptText("中文")
	want = Request{Kind: RequestSearch, Count: 1, PromptKind: PromptForward, PromptText: "中文", Direction: Forward}
	if req, consumed := s.SubmitPrompt(); !consumed || req != want || !s.Status().Searching {
		t.Fatalf("forward query = %+v, %v, %+v", req, consumed, s.Status())
	}
	s.Finish(Result{SearchDone: true, Message: Message{Code: "NotFound"}})
	if status := s.Status(); status.Searching || status.LastQuery != "中文" || status.LastDirection != Forward || status.Match != nil {
		t.Fatalf("failed query = %+v", status)
	}
	feedText(t, &s, "f", "字")
	for _, mode := range []Mode{Visual, VisualLine} {
		cursor := CursorState{Anchor: 12, Head: 5}
		s.Finish(Result{Success: true, Mode: &mode, Cursor: &cursor})
		feedText(t, &s, "?")
		if status := s.Status(); status.PromptKind != PromptBackward || status.Mode != mode {
			t.Fatalf("backward draft in mode %d = %+v", mode, status)
		}
		s.SetPromptText("取消")
		s.CancelPending()
		if req, consumed := s.Feed(Key{Kind: KeyEscape}); !consumed || req != (Request{}) {
			t.Fatalf("prompt Esc = %+v, %v", req, consumed)
		}
		if status := s.Status(); status.PromptKind != PromptNone || status.PromptText != "" || status.Mode != mode || status.Cursor != cursor || status.LastQuery != "中文" || status.LastDirection != Forward {
			t.Fatalf("canceled draft = %+v", status)
		}
		if req := feedText(t, &s, ":"); req != (Request{}) || s.Status().Message.Code != UnknownCommand {
			t.Errorf("Visual Ex = %+v, %+v", req, s.Status())
		}
	}
	feedText(t, &s, "?")
	if req, ok := s.SubmitPrompt(); !ok || req.PromptText != "中文" || req.Direction != Backward || req.Mode != VisualLine {
		t.Fatalf("empty backward query = %+v, %v", req, ok)
	}
	for i, key := range []string{"n", "N", "n"} {
		direction := Backward
		if i == 1 {
			direction = Forward
		}
		if req := feedText(t, &s, "2", key); req.Kind != RequestSearch || req.PromptText != "中文" || req.Direction != direction || req.Count != 2 || !req.HasCount {
			t.Errorf("2%s = %+v", key, req)
		}
		s.Finish(Result{SearchDone: true})
	}
	if status := s.Status(); status.LastDirection != Backward || status.CharFind.Char != "字" {
		t.Errorf("distinct query and character histories = %+v", status)
	}
	feedText(t, &s, "/")
	s.SetPromptText("新\n查询")
	if req, ok := s.SubmitPrompt(); !ok || req != (Request{}) || s.Status().LastQuery != "中文" || s.Status().LastDirection != Backward || s.Status().Message.Code != UnsupportedArgument {
		t.Errorf("multiline query = %+v, %v, %+v", req, ok, s.Status())
	}
}

func TestVimSessionIsolation(t *testing.T) {
	var left, right Session
	left.Finish(Result{Success: true, Mode: new(Visual), Cursor: &CursorState{Anchor: 9, Head: 3}, ScrollLines: new(3)})
	feedText(t, &left, "t", "界")
	feedText(t, &left, "/")
	left.SetPromptText("左")
	left.SubmitPrompt()
	match := Match{Start: 4, End: 7, Wrapped: true}
	message := Message{Code: "Wrapped", Args: []string{"左"}}
	left.Finish(Result{Success: true, SearchDone: true, Match: &match, Message: message})
	feedText(t, &left, "2", "g")
	snapshot := left.Status()
	match.Start = 0
	message.Args[0] = "changed result"
	otherSnapshot := left.Status()
	otherSnapshot.Match.End = 0
	otherSnapshot.Message.Args[0] = "changed snapshot"
	if got := left.Status(); !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("aliased status: %+v, want %+v", got, snapshot)
	}
	if snapshot.Mode != Visual || snapshot.Cursor != (CursorState{Anchor: 9, Head: 3}) || snapshot.Count != 2 || snapshot.PendingKeys != "2g" || snapshot.Awaiting != AwaitingSecondG || snapshot.ScrollLines != 3 || snapshot.Searching || snapshot.Match == nil || *snapshot.Match != (Match{Start: 4, End: 7, Wrapped: true}) {
		t.Fatalf("left status = %+v", snapshot)
	}
	feedText(t, &right, "F", "右")
	feedText(t, &right, "?")
	right.SetPromptText("右")
	right.SubmitPrompt()
	right.Finish(Result{SearchDone: true, Message: Message{Code: "NotFound"}})
	if status := right.Status(); status.Mode != Normal || status.Cursor != (CursorState{}) || status.CharFind != (CharFind{Char: "右", Direction: Backward}) || status.ScrollLines != 0 || status.LastDirection != Backward || status.LastQuery != "右" || status.Message.Code != "NotFound" || status.PendingKeys != "" {
		t.Fatalf("right status = %+v", status)
	}
	left.CancelPending()
	if status := left.Status(); status.PendingKeys != "" || status.Awaiting != AwaitingNone || status.Count != 0 || status.CharFind != (CharFind{Char: "界", Direction: Forward, Till: true}) || status.LastDirection != Forward || status.LastQuery != "左" || status.Message.Code != "Wrapped" {
		t.Fatalf("left after CancelPending = %+v", status)
	}
	feedText(t, &left, "w")
	if snapshot.PendingKeys != "2g" || snapshot.Message.Args[0] != "左" || snapshot.Match.Start != 4 || snapshot.Match.End != 7 {
		t.Fatalf("old snapshot changed: %+v", snapshot)
	}
	left.Reset()
	if !reflect.DeepEqual(left.Status(), Status{}) || right.Status().LastQuery != "右" {
		t.Fatalf("Reset left = %+v, right = %+v", left.Status(), right.Status())
	}
	t.Run("read-only sharing", func(t *testing.T) {
		result := Result{Success: true, Mode: new(Visual), Cursor: &CursorState{Anchor: 9, Head: 3}, ScrollLines: new(3),
			SearchDone: true, Match: &Match{Start: 3, End: 6}, Message: Message{Code: "Wrapped", Args: []string{"query"}}}
		left.Finish(result)
		shared := left.Status()
		var readers sync.WaitGroup
		for range 2 {
			readers.Go(func() {
				var local Session
				local.Finish(result)
				if got := local.Status(); !reflect.DeepEqual(got, shared) {
					t.Errorf("read-only result produced %+v, want %+v", got, shared)
				}
			})
		}
		left.Reset()
		readers.Wait()
	})
}
