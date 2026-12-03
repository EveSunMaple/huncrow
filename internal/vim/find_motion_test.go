package vim

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
)

func hasCommandError(err error, code MessageCode) bool {
	var command *CommandError
	return errors.As(err, &command) && command.Code == code
}

func TestVimCharFindRepeat(t *testing.T) {
	t.Run("explicit counts and transient direction", func(t *testing.T) {
		view := newTargetView("aXaXaX", 0)
		for _, step := range []struct {
			keys []string
			head int
		}{
			{[]string{"2", "f", "X"}, 3}, {[]string{";"}, 5}, {[]string{","}, 3}, {[]string{";"}, 5},
			{[]string{"0"}, 0}, {[]string{"t", "X"}, 0}, {[]string{";"}, 2},
			{[]string{"$"}, 5}, {[]string{"T", "X"}, 4}, {[]string{";"}, 2}, {[]string{","}, 4},
			{[]string{"$"}, 5}, {[]string{"2", "F", "X"}, 1},
		} {
			if got := view.run(t, step.keys...); got.Cursor.Head != step.head {
				t.Fatalf("%v: got %+v, want head %d", step.keys, got, step.head)
			}
		}
		if history := view.state.Status().CharFind; history != (CharFind{Char: "X", Direction: Backward}) {
			t.Fatalf("remembered find: %+v", history)
		}
	})
	t.Run("operator endpoints", func(t *testing.T) {
		for _, tc := range []struct {
			head int
			keys []string
			span Span
		}{
			{0, []string{"d", "f", "X"}, Span{0, 2}}, {0, []string{"d", "t", "X"}, Span{0, 1}},
			{0, []string{"d", "2", "t", "X"}, Span{0, 3}}, {4, []string{"d", "F", "X"}, Span{3, 4}},
			{5, []string{"d", "T", "X"}, Span{4, 5}}, {4, []string{"d", "T", "X"}, Span{4, 4}},
			{0, []string{"c", "f", "X"}, Span{0, 2}},
		} {
			got := newTargetView("aXaXaX", tc.head).run(t, tc.keys...)
			if got.Span != tc.span || got.Kind != Characterwise {
				t.Errorf("%v at %d: got %+v, want characterwise span %+v", tc.keys, tc.head, got, tc.span)
			}
		}
		view := newTargetView("ae\u0301👩‍💻be\u0301", 0)
		if got := view.run(t, "f", "e\u0301"); got.Cursor.Head != 1 {
			t.Fatalf("first combining grapheme: %+v", got)
		}
		if got := view.run(t, "d", ";"); got.Span != (Span{1, 19}) {
			t.Fatalf("operator repeat includes the second full grapheme: %+v", got)
		}
		if got := view.run(t, "y", "f", "👩‍💻"); got.Span != (Span{1, 15}) {
			t.Fatalf("yank complete ZWJ grapheme: %+v", got)
		}
	})
	t.Run("unmatched and canceled requests", func(t *testing.T) {
		view := newTargetView("aXa\nZ", 0)
		view.feed(t, "/")
		view.state.SetPromptText("search only")
		if req, consumed := view.state.SubmitPrompt(); !consumed || req.Kind != RequestSearch {
			t.Fatalf("search request: %+v, consumed %v", req, consumed)
		}
		view.state.Finish(Result{SearchDone: true})
		if req := view.feed(t, ";"); req.Kind != RequestNone || view.state.Status().Message.Code != NoPreviousCharFind {
			t.Fatalf("; after search only: %+v, status %+v", req, view.state.Status())
		}
		view.run(t, "f", "X")
		view.feed(t, "t", "<Esc>")
		if history := view.state.Status().CharFind; history != (CharFind{Char: "X", Direction: Forward}) {
			t.Fatalf("canceled find changed history: %+v", history)
		}
		before := view.frame.Primary
		req := view.feed(t, "d", "f", "Z")
		status := view.state.Status()
		if got, err := ResolveTarget(view.frame, req, status.Cursor); got != (Target{}) || !hasCommandError(err, NoMatch) {
			t.Fatalf("operator find must stay on the same line: %+v, %v", got, err)
		}
		if view.frame.Primary != before || status.Cursor.Head != before.Head || status.Mode != Normal ||
			status.CharFind.Char != "Z" || status.LastQuery != "search only" {
			t.Fatalf("failed find state: selection %+v, status %+v", view.frame.Primary, status)
		}
		if req := view.feed(t, ";"); req.CharArg != "Z" || req.Motion != MotionRepeatFind {
			t.Fatalf("repeat of failed explicit find: %+v", req)
		}
		view.frame.Primary = Selection{}
		req = view.feed(t, "d", "2", "f", "X")
		if got, err := ResolveTarget(view.frame, req, status.Cursor); got != (Target{}) || !hasCommandError(err, NoMatch) {
			t.Fatalf("insufficient count must fail atomically: %+v, %v", got, err)
		}
	})
}

func TestVimMatchPairOperator(t *testing.T) {
	t.Run("cancel a scan of an unmatched bracket", testCancelPairScan)
	t.Run("bounded Unicode endpoint segmentation", testPairEndpointGraphemes)
	view := newTargetView("(a[b]c)", 0)
	for _, head := range []int{6, 0} {
		if got := view.run(t, "%"); got.Selection != (Selection{head, head}) {
			t.Fatalf("%%: %+v, want head %d", got, head)
		}
	}
	if got := view.run(t, "y", "%"); got.Span != (Span{0, 7}) || got.Kind != Characterwise {
		t.Fatalf("y%%: %+v", got)
	}
	for _, tc := range []struct {
		head int
		keys []string
		dest int
		span Span
	}{
		{0, []string{"%"}, 9, Span{9, 9}},
		{9, []string{"%"}, 1, Span{1, 1}},
		{6, []string{"%"}, 8, Span{8, 8}},
		{2, []string{"%"}, 4, Span{4, 4}},
		{9, []string{"d", "%"}, 1, Span{1, 10}},
		{0, []string{"c", "%"}, 9, Span{0, 10}},
	} {
		got := newTargetView("p({x}\n(y))\nz", tc.head).run(t, tc.keys...)
		if got.Cursor.Head != tc.dest || got.Span != tc.span || got.Kind != Characterwise {
			t.Errorf("%v at %d: got %+v, want head %d and range %+v", tc.keys, tc.head, got, tc.dest, tc.span)
		}
	}
	for _, text := range []string{"word\n(x)", "(x\n(y)", "x]"} {
		view := newTargetView(text, 0)
		req := view.feed(t, "d", "%")
		if got, err := ResolveTarget(view.frame, req, CursorState{}); got != (Target{}) || !hasCommandError(err, NoMatch) {
			t.Errorf("unmatched %q: %+v, %v", text, got, err)
		}
	}
	view = newTargetView("(a[b]c)", 6)
	view.frame.ReadOnly = true
	view.run(t, "v")
	got := view.run(t, "%")
	if got.Selection != (Selection{7, 0}) || got.Span != (Span{0, 7}) ||
		got.Cursor != (CursorState{Anchor: 6, Head: 0}) || view.state.Status().Mode != Visual {
		t.Fatalf("readonly reverse Visual %%: %+v", got)
	}
}

type pairScanSnapshot struct {
	memoryText
	onSlice func(start, end int)
}

func (snapshot pairScanSnapshot) Slice(start, end int) string {
	snapshot.onSlice(start, end)
	return snapshot.memoryText.Slice(start, end)
}

func testCancelPairScan(t *testing.T) {
	t.Run("64 MiB on the starting line", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		view := newTargetView("("+strings.Repeat("x", (64<<20)-1), 0)
		reads := 0
		view.frame.Text = pairScanSnapshot{memoryText: view.frame.Text.(memoryText), onSlice: func(start, end int) {
			reads++
			if reads > 1 {
				t.Fatalf("read [%d,%d) after canceling first read", start, end)
			}
			if end-start > 4096 {
				t.Errorf("unbounded starting-line read: [%d,%d)", start, end)
			}
			cancel()
		}}
		got, err := ResolveTargetContext(ctx, view.frame, view.feed(t, "%"), CursorState{})
		if got != (Target{}) || !errors.Is(err, context.Canceled) || reads != 1 {
			t.Fatalf("canceled starting-line scan: %+v, %v, reads %d", got, err, reads)
		}
	})
	t.Run("long matched endpoint line", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		view := newTargetView("(\n)"+strings.Repeat("x", 128<<10), 0)
		reads := 0
		view.frame.Text = pairScanSnapshot{memoryText: view.frame.Text.(memoryText), onSlice: func(start, end int) {
			if ctx.Err() != nil {
				t.Fatalf("read [%d,%d) after cancellation", start, end)
			}
			if start >= 2 {
				reads++
				if end-start > pairScanChunk {
					t.Errorf("unbounded matched-line read: [%d,%d)", start, end)
				}
				if reads == 2 {
					cancel()
				}
			}
		}}
		got, err := ResolveTargetContext(ctx, view.frame, view.feed(t, "d", "%"), CursorState{})
		if got != (Target{}) || !errors.Is(err, context.Canceled) || reads != 2 {
			t.Fatalf("canceled matched endpoint: %+v, %v, endpoint reads %d", got, err, reads)
		}
	})
	t.Run("after segmenting the first block of a starting grapheme", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		view := newTargetView("("+strings.Repeat("\u0301", pairScanChunk), 0)
		reads := 0
		view.frame.Text = pairScanSnapshot{memoryText: view.frame.Text.(memoryText), onSlice: func(start, end int) {
			reads++
			if reads > 2 || end-start > pairScanChunk {
				t.Fatalf("unexpected endpoint read [%d,%d), read %d", start, end, reads)
			}
			if reads == 2 {
				if start == 0 {
					t.Fatal("expected segmentation to resume inside the starting grapheme")
				}
				cancel()
			}
		}}
		got, err := ResolveTargetContext(ctx, view.frame, view.feed(t, "%"), CursorState{})
		if got != (Target{}) || !errors.Is(err, context.Canceled) || reads != 2 {
			t.Fatalf("canceled between grapheme blocks: %+v, %v, reads %d", got, err, reads)
		}
	})
	for _, tc := range []struct {
		name, rest string
	}{
		{"many lines", strings.Repeat("plain text\n", 5000)},
		{"very long line", strings.Repeat("plain text ", 10000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			view := newTargetView("(\n"+tc.rest, 0)
			checked := false
			view.frame.Text = pairScanSnapshot{memoryText: view.frame.Text.(memoryText), onSlice: func(start, end int) {
				if checked {
					t.Fatalf("read [%d,%d) after cancellation", start, end)
				}
				if start >= 2 {
					if end-start > 4096 {
						t.Errorf("unbounded read before cancellation: [%d,%d)", start, end)
					}
					checked = true
					cancel()
				}
			}}
			req := view.feed(t, "d", "%")
			got, err := ResolveTargetContext(ctx, view.frame, req, CursorState{})
			if got != (Target{}) || !errors.Is(err, context.Canceled) || !checked {
				t.Fatalf("canceled pair scan: %+v, %v, reached document body %v", got, err, checked)
			}
			got, err = ResolveTargetContext(ctx, view.frame, req, CursorState{})
			if got != (Target{}) || !errors.Is(err, context.Canceled) {
				t.Fatalf("already canceled before target read: %+v, %v", got, err)
			}
		})
	}
}

func testPairEndpointGraphemes(t *testing.T) {
	t.Run("yank includes the full matched grapheme", func(t *testing.T) {
		input := "(" + strings.Repeat("x", 3*pairScanChunk) + ")\u0301"
		view := newTargetView(input, 0)
		view.frame.Text = pairScanSnapshot{memoryText: memoryText(input), onSlice: func(start, end int) {
			if end-start > pairScanChunk {
				t.Fatalf("unbounded paired-endpoint read: [%d,%d)", start, end)
			}
		}}
		if got := view.run(t, "y", "%"); got.Span != (Span{0, len(input)}) || got.Cursor.Head != len(input)-3 {
			t.Fatalf("y%% returned %+v, want the entire bracket and combining mark", got)
		}
	})
	for _, tc := range []struct{ name, input string }{
		{"flags with odd alignment", "é" + strings.Repeat("🇦", 2120)},
		{"emoji ZWJ chain", strings.Repeat("👩\u200d", 1350) + "💻"},
		{"Indic conjunct", strings.Repeat("क्", 1420) + "क"},
		{"combining marks on a bracket", ")" + strings.Repeat("\u0301", 4400)},
		{"prepend characters on a bracket", strings.Repeat("\u0600", 4400) + "("},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := pairScanSnapshot{memoryText: memoryText(tc.input), onSlice: func(start, end int) {
				if end-start > pairScanChunk {
					t.Fatalf("unbounded grapheme read: [%d,%d)", start, end)
				}
			}}
			text := &targetText{Text: snapshot, ctx: context.Background()}
			bounds, err := graphemeBoundaries(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			for _, offset := range []int{0, pairScanChunk - 1, pairScanChunk, pairScanChunk + 1, 2 * pairScanChunk, len(tc.input) - 1} {
				next := sort.Search(len(bounds), func(i int) bool { return bounds[i] > offset })
				want := Span{bounds[next-1], bounds[next]}
				got, err := text.pairEndpoint(offset, false)
				if err != nil || got.Span != want {
					t.Errorf("grapheme at byte %d: %+v, %v, want %+v", offset, got, err, want)
				}
			}
		})
	}
}
