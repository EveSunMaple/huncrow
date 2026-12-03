package mermaid

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRenderSVG(t *testing.T) {
	r := NewRenderer(t.Context())
	style := Style{Background: "#123456"}
	for name, src := range map[string]string{
		"flowchart": "flowchart TD\nA --> B",
		"sequence":  "sequenceDiagram\nA->>B: hello",
	} {
		t.Run(name, func(t *testing.T) {
			svg, err := r.Render(t.Context(), src, style)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(svg, []byte("<svg")) {
				t.Fatal("Render did not return SVG")
			}
			if bytes.Contains(svg, []byte(`width="100%" height="100%"`)) {
				t.Fatal("SVG contains a full-size background rectangle")
			}
		})
	}
}

func TestRenderLibraryErrors(t *testing.T) {
	r := NewRenderer(t.Context())
	_, err := r.Render(t.Context(), "graph TD\nA[unterminated", Style{})
	syntax := assertRenderError(t, err, ErrSyntax)
	if syntax.Line <= 0 || syntax.Msg == "" {
		t.Fatalf("syntax error = %+v, want a source line and message", syntax)
	}
	_, err = r.Render(t.Context(), "architecture-beta\n  x", Style{})
	assertRenderError(t, err, ErrUnsupported)
}

func TestRenderLimits(t *testing.T) {
	r := NewRenderer(t.Context())
	atLineLimit := strings.Repeat("a\n", 999) + "a"
	atByteLimit := strings.Repeat("a", 32<<10)
	const maxSVG = 4 << 20
	var calls atomic.Int32
	r.render = func(src string, _ Style) ([]byte, error) {
		calls.Add(1)
		if src == "oversized SVG" {
			return make([]byte, maxSVG+1), nil
		}
		return make([]byte, maxSVG), nil
	}
	for _, tc := range []struct {
		name, src string
		want      ErrorKind
	}{
		{"blank", " \n\t ", ErrSyntax},
		{"oversized bytes", atByteLimit + "a", ErrTooLarge},
		{"oversized lines", atLineLimit + "\na", ErrTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.Render(t.Context(), tc.src, Style{})
			assertRenderError(t, err, tc.want)
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("backend calls after invalid sources = %d, want 0", got)
	}
	for _, src := range []string{atByteLimit, atLineLimit} {
		svg, err := r.Render(t.Context(), src, Style{})
		if err != nil || len(svg) != maxSVG {
			t.Fatalf("Render at the limit returned %d bytes, error %v", len(svg), err)
		}
	}
	svg, err := r.Render(t.Context(), "oversized SVG", Style{})
	assertRenderError(t, err, ErrTooLarge)
	if len(svg) != 0 || calls.Load() != 3 {
		t.Fatalf("oversized SVG returned %d bytes after %d total backend calls", len(svg), calls.Load())
	}
}

func TestRenderCachesBySourceAndStyle(t *testing.T) {
	r := NewRenderer(t.Context())
	var calls atomic.Int32
	r.render = func(src string, _ Style) ([]byte, error) {
		calls.Add(1)
		if src == "broken" {
			return nil, errors.New("renderer backend failed")
		}
		return []byte(src), nil
	}
	for _, style := range []Style{
		{Series: []string{"#112233"}},
		{Series: []string{"#112233"}},
		{Series: []string{"#334455"}},
		{Series: []string{"#112233"}, FontFamily: "monospace"},
		{Series: []string{"#112233"}, FontFamily: "monospace", FontSize: 16},
	} {
		if svg, err := r.Render(t.Context(), "diagram", style); string(svg) != "diagram" || err != nil {
			t.Fatalf("Render = %q, %v", svg, err)
		}
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("backend calls after style changes = %d, want 4", got)
	}
	for range 2 {
		_, err := r.Render(t.Context(), "broken", Style{Series: []string{"#112233"}})
		if failure := assertRenderError(t, err, ErrFailed); failure.Msg != "renderer backend failed" {
			t.Fatalf("error message = %q, want original backend message", failure.Msg)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("backend calls after repeated failure = %d, want 5", got)
	}
}

func TestRenderEvictsLeastRecentlyUsed(t *testing.T) {
	for _, tc := range []struct {
		name          string
		capacity, svg int
	}{
		{"item count", 64, 1},
		{"total SVG bytes", 4, 4 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRenderer(t.Context())
			var calls atomic.Int32
			payload := make([]byte, tc.svg)
			r.render = func(string, Style) ([]byte, error) {
				calls.Add(1)
				return payload, nil
			}
			render := func(src int) {
				t.Helper()
				if svg, err := r.Render(t.Context(), strconv.Itoa(src), Style{}); err != nil || len(svg) != tc.svg {
					t.Fatalf("Render(%d) returned %d bytes, error %v", src, len(svg), err)
				}
			}
			for i := range tc.capacity {
				render(i)
			}
			if _, err, ready := r.Get("0", Style{}, nil); !ready || err != nil {
				t.Fatalf("oldest item at capacity = ready %t, error %v", ready, err)
			}
			render(tc.capacity)
			render(0)
			if got := calls.Load(); got != int32(tc.capacity+1) {
				t.Fatalf("recently accessed item was evicted: backend calls = %d", got)
			}
			render(1)
			if got := calls.Load(); got != int32(tc.capacity+2) {
				t.Fatalf("least recently used item survived: backend calls = %d", got)
			}
		})
	}
}

func assertRenderError(t *testing.T, err error, want ErrorKind) *Error {
	t.Helper()
	got, ok := err.(*Error)
	if !ok || got == nil || got.Kind != want {
		t.Fatalf("Render error = %T %v, want *Error of kind %d", err, err, want)
	}
	return got
}

func TestRenderAppliesFullStyle(t *testing.T) {
	r := NewRenderer(t.Context())
	st := Style{
		Background: "#101010", Text: "#202020", NodeFill: "#303030", NodeStroke: "#404040",
		Edge: "#505050", NoteFill: "#a1a1a1", NoteText: "#a2a2a2", Series: []string{"#b1b1b1", "#b2b2b2"},
	}
	cases := map[string][]string{
		"sequenceDiagram\n  A->>B: hi\n  Note over A,B: note": {"#a1a1a1", "#a2a2a2", "#303030"},
		"pie\n  \"x\" : 1\n  \"y\" : 2":                       {"#b1b1b1", "#b2b2b2"},
	}
	for src, want := range cases {
		svg, err := r.Render(t.Context(), src, st)
		if err != nil {
			t.Fatalf("Render(%q): %v", src, err)
		}
		for _, color := range want {
			if !strings.Contains(string(svg), color) {
				t.Errorf("Render(%q) lacks %s", src, color)
			}
		}
	}
}
