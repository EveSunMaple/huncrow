package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenWindowsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a, b := t.TempDir(), t.TempDir()
	if got := OpenWindows(dir); len(got) != 0 {
		t.Fatalf("OpenWindows without a record = %v; want none", got)
	}
	if err := SaveOpenWindows(dir, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	if got := OpenWindows(dir); !slices.Equal(got, []string{a, b}) {
		t.Fatalf("OpenWindows = %v; want %v in activation order", got, []string{a, b})
	}
	if err := SaveOpenWindows(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(openWindowsPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("saving no windows should remove the record, stat error = %v", err)
	}
	if err := SaveOpenWindows(dir, nil); err != nil {
		t.Fatalf("removing a missing record should succeed: %v", err)
	}
}

func TestOpenWindowsSkipsInvalidRoots(t *testing.T) {
	dir := t.TempDir()
	a := t.TempDir()
	file := filepath.Join(a, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := []string{"", "relative", filepath.Join(a, "missing"), file, a, a + string(filepath.Separator)}
	if err := SaveOpenWindows(dir, roots); err != nil {
		t.Fatal(err)
	}
	if got := OpenWindows(dir); !slices.Equal(got, []string{a}) {
		t.Fatalf("OpenWindows = %v; want only the existing folder once", got)
	}
}

func TestOpenWindowsLimit(t *testing.T) {
	dir := t.TempDir()
	parent := t.TempDir()
	roots := make([]string, RecentLimit+3)
	for i := range roots {
		roots[i] = filepath.Join(parent, string(rune('a'+i)))
		if err := os.Mkdir(roots[i], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveOpenWindows(dir, roots); err != nil {
		t.Fatal(err)
	}
	if got := OpenWindows(dir); !slices.Equal(got, roots[:RecentLimit]) {
		t.Fatalf("OpenWindows returned %d roots; want the first %d", len(got), RecentLimit)
	}
}

func TestOpenWindowsInvalidRecord(t *testing.T) {
	for _, data := range []string{"not json", "null", `{"version":2,"folders":["/"]}`} {
		dir := t.TempDir()
		if err := os.WriteFile(openWindowsPath(dir), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := OpenWindows(dir); len(got) != 0 {
			t.Fatalf("OpenWindows(%q) = %v; want none", data, got)
		}
	}
}
