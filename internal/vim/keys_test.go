package vim

import (
	"reflect"
	"strings"
	"testing"
)

func feedText(t *testing.T, s *Session, keys ...string) Request {
	t.Helper()
	var req Request
	for i, key := range keys {
		var consumed bool
		req, consumed = s.Feed(Key{Text: key})
		if !consumed || (i < len(keys)-1 && req != (Request{})) {
			t.Fatalf("Feed(%q) in %q = %+v, %v", key, keys, req, consumed)
		}
	}
	return req
}

func TestVimKeys(t *testing.T) {
	var s Session
	for _, tc := range []struct {
		keys   []string
		motion Motion
	}{
		{[]string{"h"}, MotionLeft}, {[]string{"j"}, MotionDown},
		{[]string{"k"}, MotionUp}, {[]string{"l"}, MotionRight},
		{[]string{"w"}, MotionWord}, {[]string{"b"}, MotionBackWord}, {[]string{"e"}, MotionEndWord},
		{[]string{"0"}, MotionLineStart}, {[]string{"^"}, MotionFirstNonBlank}, {[]string{"$"}, MotionLineEnd},
		{[]string{"g", "g"}, MotionFirstLine}, {[]string{"G"}, MotionLastLine}, {[]string{"%"}, MotionMatchPair},
	} {
		want := Request{Kind: RequestMove, Motion: tc.motion, Count: 1}
		if got := feedText(t, &s, tc.keys...); got != want {
			t.Errorf("%q = %+v, want %+v", tc.keys, got, want)
		}
	}
	for _, tc := range []struct {
		keys     []string
		operator Operator
		motion   Motion
		object   Object
		target   Mode
	}{
		{[]string{"d", "d"}, OperatorDelete, MotionWholeLine, ObjectNone, Normal},
		{[]string{"y", "a", "w"}, OperatorYank, MotionNone, ObjectAroundWord, Normal},
		{[]string{"c", "i", "w"}, OperatorChange, MotionNone, ObjectInnerWord, Insert},
		{[]string{"d", "%"}, OperatorDelete, MotionMatchPair, ObjectNone, Normal},
		{[]string{"y", "g", "g"}, OperatorYank, MotionFirstLine, ObjectNone, Normal},
	} {
		want := Request{Kind: RequestEdit, Operator: tc.operator, Motion: tc.motion, Object: tc.object, Count: 1, TargetMode: tc.target}
		if got := feedText(t, &s, tc.keys...); got != want {
			t.Errorf("%q = %+v, want %+v", tc.keys, got, want)
		}
	}
	for _, prefix := range [][]string{{"d"}, {"g"}, {"c", "i"}} {
		if req := feedText(t, &s, prefix...); req != (Request{}) {
			t.Fatalf("prefix %q emits %+v", prefix, req)
		}
		if req, consumed := s.Feed(Key{Kind: KeyEscape}); !consumed || req != (Request{}) || s.Status().PendingKeys != "" {
			t.Fatalf("Esc after %q = %+v, %v, %+v", prefix, req, consumed, s.Status())
		}
	}
	for _, keys := range [][]string{{"d", "z"}, {"g", "w"}, {"c", "i", "a"}, {"dd"}, {"<Redo>"}, {"界"}} {
		got := feedText(t, &s, keys...)
		status := s.Status()
		if got != (Request{}) || status.PendingKeys != "" || status.Message.Code != UnknownCommand {
			t.Errorf("%q = %+v, %+v", keys, got, status)
		}
		if next := feedText(t, &s, "w"); next.Kind != RequestMove || next.Motion != MotionWord || s.Status().Message.Code != "" {
			t.Errorf("w after %q = %+v, %+v", keys, next, s.Status())
		}
	}
	for _, kind := range []KeyKind{KeyEnter, KeyBackspace, KeyDelete, KeyTab} {
		if req, consumed := s.Feed(Key{Kind: kind}); !consumed || req != (Request{}) || s.Status().Message.Code != UnknownCommand {
			t.Errorf("editing key %d = %+v, %v, %+v", kind, req, consumed, s.Status())
		}
	}
	for _, kind := range []KeyKind{KeyEscape, KeyNative} {
		if req, consumed := s.Feed(Key{Kind: kind}); consumed || req != (Request{}) {
			t.Errorf("idle native key %d = %+v, %v", kind, req, consumed)
		}
	}
}

func TestVimCounts(t *testing.T) {
	var s Session
	for i, step := range []struct {
		key, pending string
		count        int
		awaiting     Awaiting
	}{
		{"2", "2", 2, AwaitingNone}, {"d", "2d", 2, AwaitingMotion}, {"3", "2d3", 6, AwaitingMotion},
	} {
		req := feedText(t, &s, step.key)
		status := s.Status()
		if req != (Request{}) || status.PendingKeys != step.pending || status.Count != step.count || status.Awaiting != step.awaiting ||
			(i > 0 && status.Operator != OperatorDelete) {
			t.Fatalf("prefix %q = %+v, %+v", step.pending, req, status)
		}
	}
	want := Request{Kind: RequestEdit, Operator: OperatorDelete, Motion: MotionWord, Count: 6, HasCount: true}
	if got := feedText(t, &s, "w"); got != want || !reflect.DeepEqual(s.Status(), Status{}) {
		t.Fatalf("2d3w = %+v, state %+v", got, s.Status())
	}
	for _, tc := range []struct {
		keys     []string
		count    int
		explicit bool
		motion   Motion
	}{
		{[]string{"1", "0", "l"}, 10, true, MotionRight},
		{[]string{"G"}, 1, false, MotionLastLine}, {[]string{"1", "G"}, 1, true, MotionLastLine},
		{[]string{"2", "g", "g"}, 2, true, MotionFirstLine},
		{[]string{"2", "d", "0"}, 2, true, MotionLineStart},
		{[]string{"9", "9", "9", "9", "l"}, 9999, true, MotionRight},
		{[]string{"9", "y", "1", "1", "1", "1", "y"}, 9999, true, MotionWholeLine},
	} {
		if got := feedText(t, &s, tc.keys...); got.Count != tc.count || got.HasCount != tc.explicit || got.Motion != tc.motion {
			t.Errorf("%q = %+v, want count %d (%v), motion %d", tc.keys, got, tc.count, tc.explicit, tc.motion)
		}
	}
	for _, tc := range []struct {
		key  string
		want Request
	}{
		{"x", Request{Kind: RequestEdit, Edit: EditDeleteChar}},
		{"p", Request{Kind: RequestEdit, Edit: EditPutAfter}},
		{"P", Request{Kind: RequestEdit, Edit: EditPutBefore}},
		{"J", Request{Kind: RequestEdit, Edit: EditJoin}},
		{"~", Request{Kind: RequestEdit, Edit: EditToggleCase}},
		{"u", Request{Kind: RequestHistory, History: HistoryUndo}},
	} {
		tc.want.Count, tc.want.HasCount = 2, true
		if got := feedText(t, &s, "2", tc.key); got != tc.want {
			t.Errorf("2%s = %+v, want %+v", tc.key, got, tc.want)
		}
	}
	if got := feedText(t, &s, "2", "c", "3", "i", "w"); got.Count != 6 || got.Operator != OperatorChange || got.Object != ObjectInnerWord {
		t.Errorf("2c3iw = %+v", got)
	}
	for _, tc := range []struct {
		keys []string
		code MessageCode
	}{
		{[]string{"1", "%"}, UnsupportedCount}, {[]string{"2", "d", "%"}, UnsupportedCount},
		{[]string{"2", "o"}, UnsupportedCount}, {[]string{"1", "O"}, UnsupportedCount},
	} {
		if got := feedText(t, &s, tc.keys...); got != (Request{}) || s.Status().Message.Code != tc.code || s.Status().PendingKeys != "" {
			t.Errorf("%q = %+v, %+v, want %v and no pending state", tc.keys, got, s.Status(), tc.code)
		}
	}
	t.Run("overflow consumes the whole command", func(t *testing.T) {
		for _, tc := range []struct{ prefix, tail string }{
			{"10000", "x"}, {"2d5000", "w"}, {"9999d2", "0w"},
			{"10000", "d0"}, {"10000", "diw"}, {"10000", "gg"},
			{"10000", "fX"}, {"10000", "r界"}, {"10000", "/"}, {"10000", "n"},
		} {
			var s Session
			feedText(t, &s, "/")
			s.SetPromptText("prior query")
			s.SubmitPrompt()
			s.Finish(Result{Success: true, SearchDone: true, Match: &Match{Start: 1, End: 12}})
			if got := feedText(t, &s, strings.Split(tc.prefix, "")...); got != (Request{}) || s.Status().PendingKeys != tc.prefix || s.Status().Message.Code != CountTooLarge {
				t.Fatalf("overflow prefix %q = %+v, %+v", tc.prefix, got, s.Status())
			}
			got := feedText(t, &s, strings.Split(tc.tail, "")...)
			status := s.Status()
			if got != (Request{}) || status.PendingKeys != "" || status.Message.Code != CountTooLarge || status.PromptKind != PromptNone ||
				status.Searching || status.Match == nil || status.CharFind != (CharFind{}) {
				t.Errorf("%s%s = %+v, %+v", tc.prefix, tc.tail, got, status)
			}
			if next := feedText(t, &s, "x"); next != (Request{Kind: RequestEdit, Edit: EditDeleteChar, Count: 1}) {
				t.Errorf("x after %s%s = %+v", tc.prefix, tc.tail, next)
			}
		}
		feedText(t, &s, "1", "0", "0", "0", "0")
		if got, ok := s.Feed(Key{Kind: KeyRedo}); !ok || got != (Request{}) || s.Status().PendingKeys != "" || s.Status().Message.Code != CountTooLarge {
			t.Errorf("10000 Redo = %+v, %v, %+v", got, ok, s.Status())
		}
		feedText(t, &s, "1", "0", "0", "0", "0", "r")
		if got, ok := s.Feed(Key{Kind: KeyEscape}); !ok || got != (Request{}) || s.Status().PendingKeys != "" {
			t.Fatalf("10000r Esc = %+v, %v, %+v", got, ok, s.Status())
		}
		if got := feedText(t, &s, "x"); got.Edit != EditDeleteChar || got.Count != 1 || got.HasCount {
			t.Errorf("x after overflow Esc = %+v", got)
		}
	})
}

func TestVimCharArgument(t *testing.T) {
	var s Session
	if req := feedText(t, &s, "2", "d", "f"); req != (Request{}) || s.Status().Awaiting != AwaitingFindChar {
		t.Fatalf("2df = %+v, %+v", req, s.Status())
	}
	if req := feedText(t, &s, "界"); req.Kind != RequestEdit || req.Operator != OperatorDelete || req.Motion != MotionFind || req.Count != 2 || req.CharArg != "界" {
		t.Fatalf("2df界 = %+v", req)
	}
	for _, tc := range []struct {
		key       string
		direction Direction
		till      bool
	}{{"f", Forward, false}, {"F", Backward, false}, {"t", Forward, true}, {"T", Backward, true}} {
		if req := feedText(t, &s, tc.key, "e\u0301"); req.Motion != MotionFind || req.CharArg != "e\u0301" || req.Direction != tc.direction || req.Till != tc.till {
			t.Errorf("%s e+accent = %+v", tc.key, req)
		}
	}
	for _, tc := range []struct {
		key       string
		direction Direction
	}{{";", Backward}, {",", Forward}, {";", Backward}} {
		if req := feedText(t, &s, "2", tc.key); req.Motion != MotionRepeatFind || req.Count != 2 || req.CharArg != "e\u0301" || !req.Till || req.Direction != tc.direction {
			t.Errorf("2%s = %+v", tc.key, req)
		}
	}
	if req := feedText(t, &s, "3", "r"); req != (Request{}) || s.Status().Awaiting != AwaitingReplaceChar {
		t.Fatalf("3r = %+v, %+v", req, s.Status())
	}
	if req := feedText(t, &s, "界"); req.Edit != EditReplaceChar || req.CharArg != "界" || req.Count != 3 {
		t.Fatalf("3r界 = %+v", req)
	}
	if req := feedText(t, &s, "r", "👨‍👩‍👧‍👦"); req.Edit != EditReplaceChar || req.CharArg != "👨‍👩‍👧‍👦" {
		t.Fatalf("r family emoji = %+v", req)
	}
	old := s.Status().CharFind
	for _, prefix := range []string{"f", "r"} {
		feedText(t, &s, prefix)
		if req, consumed := s.Feed(Key{Kind: KeyEscape}); !consumed || req != (Request{}) || s.Status().CharFind != old || s.Status().Awaiting != AwaitingNone {
			t.Errorf("%s Esc = %+v, %v, %+v", prefix, req, consumed, s.Status())
		}
		for _, key := range []Key{{Text: "界x"}, {Text: "\t"}, {Text: "\xff"}, {Kind: KeyEnter}, {Kind: KeyLeft}} {
			feedText(t, &s, prefix)
			if req, consumed := s.Feed(key); !consumed || req != (Request{}) || s.Status().Message.Code != UnsupportedArgument || s.Status().CharFind != old {
				t.Errorf("%s %+v = %+v, %v, %+v", prefix, key, req, consumed, s.Status())
			}
		}
	}
	s.Reset()
	if req := feedText(t, &s, ";"); req != (Request{}) || s.Status().Message.Code != NoPreviousCharFind {
		t.Errorf("repeat without find = %+v, %+v", req, s.Status())
	}
}

func TestVimControlRequests(t *testing.T) {
	var s Session
	for _, mode := range []Mode{Normal, Visual, VisualLine} {
		s.Finish(Result{Success: true, Mode: &mode})
		for _, tc := range []struct {
			key  KeyKind
			kind RequestKind
			move Motion
			hist HistoryCommand
		}{
			{KeyRedo, RequestHistory, MotionNone, HistoryRedo},
			{KeyHalfDown, RequestMove, MotionHalfDown, HistoryNone},
			{KeyHalfUp, RequestMove, MotionHalfUp, HistoryNone},
			{KeyLeft, RequestMove, MotionLeft, HistoryNone}, {KeyRight, RequestMove, MotionRight, HistoryNone},
			{KeyUp, RequestMove, MotionUp, HistoryNone}, {KeyDown, RequestMove, MotionDown, HistoryNone},
		} {
			for _, count := range []int{1, 3} {
				if count == 3 {
					feedText(t, &s, "3")
				}
				want := Request{Kind: tc.kind, Mode: mode, Motion: tc.move, History: tc.hist, Count: count, HasCount: count == 3}
				if got, consumed := s.Feed(Key{Kind: tc.key}); !consumed || got != want || s.Status().PendingKeys != "" {
					t.Errorf("key %d with count %d in mode %d = %+v, %v, want %+v", tc.key, count, mode, got, consumed, want)
				}
			}
		}
	}
	for _, tc := range []struct {
		prefix string
		key    KeyKind
		want   Request
	}{
		{"d", KeyRedo, Request{Kind: RequestHistory, History: HistoryRedo}},
		{"2d5000", KeyRedo, Request{Kind: RequestHistory, History: HistoryRedo}},
		{"2g", KeyHalfDown, Request{Kind: RequestMove, Motion: MotionHalfDown}},
		{"f", KeyHalfUp, Request{Kind: RequestMove, Motion: MotionHalfUp}},
		{"ci", KeyRedo, Request{Kind: RequestHistory, History: HistoryRedo}},
		{"3r", KeyHalfDown, Request{Kind: RequestMove, Motion: MotionHalfDown, Mode: Visual}},
		{"F", KeyRedo, Request{Kind: RequestHistory, History: HistoryRedo, Mode: VisualLine}},
	} {
		var s Session
		s.Finish(Result{Success: true, Mode: &tc.want.Mode})
		if got := feedText(t, &s, strings.Split(tc.prefix, "")...); got != (Request{}) {
			t.Fatalf("%s emitted %+v before key %d", tc.prefix, got, tc.key)
		}
		tc.want.Count = 1
		if got, consumed := s.Feed(Key{Kind: tc.key}); !consumed || got != tc.want || s.Status().PendingKeys != "" || s.Status().Message.Code != "" {
			t.Errorf("%s then key %d = %+v, %v, %+v, want %+v", tc.prefix, tc.key, got, consumed, s.Status(), tc.want)
		}
		if next := feedText(t, &s, "l"); next != (Request{Kind: RequestMove, Motion: MotionRight, Mode: tc.want.Mode, Count: 1}) {
			t.Errorf("l after %s and key %d = %+v", tc.prefix, tc.key, next)
		}
	}
}
