package search

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestIndexApplySubtreeHint(t *testing.T) {
	root := searchTempDir(t)
	old := writeSearchFixture(t, root, "area/old.txt", "")
	sibling := writeSearchFixture(t, root, "area-other/old.txt", "")
	writeSearchFixture(t, root, ".ignore", "*.hidden\n")
	ix := NewIndex(root, IndexOptions{Exclude: []string{"cache/"}, UseIgnoreFiles: true})
	refreshIndex(t, ix)

	for _, name := range []string{old, sibling} {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	writeSearchFixture(t, root, "area/nested/new.txt", "")
	writeSearchFixture(t, root, "area/nested/private.hidden", "")
	writeSearchFixture(t, root, "area/cache/excluded.txt", "")
	writeSearchFixture(t, root, "area-other/new.txt", "")

	ix.Apply([]workspace.Change{{Op: workspace.Hint, Path: filepath.Dir(old), IsDir: true}})
	checkIndex(t, ix, ".ignore", "area-other/old.txt", "area/nested/new.txt")
	if ix.NeedsRefresh() {
		t.Fatal("subtree hint marked the index dirty")
	}

	ix.Apply([]workspace.Change{{Op: workspace.Hint, Path: root, IsDir: true}})
	if !ix.NeedsRefresh() {
		t.Fatal("root hint did not mark the index dirty")
	}
	refreshIndex(t, ix)
	checkIndex(t, ix, ".ignore", "area-other/new.txt", "area/nested/new.txt")
}

func TestIndexApplyUnlocatableHint(t *testing.T) {
	root := searchTempDir(t)
	name := writeSearchFixture(t, root, "file.txt", "")
	child := filepath.Dir(writeSearchFixture(t, root, "dir/nested.txt", ""))
	ix := NewIndex(root, IndexOptions{})
	for _, change := range []workspace.Change{
		{Op: workspace.Hint, Path: "dir", IsDir: true},
		{Op: workspace.Hint, Path: searchTempDir(t), IsDir: true},
		{Op: workspace.Hint, Path: filepath.Join(root, "missing"), IsDir: true},
		{Op: workspace.Hint, Path: name, IsDir: true},
		{Op: workspace.Hint, Path: child},
	} {
		refreshIndex(t, ix)
		ix.Apply([]workspace.Change{change})
		if !ix.NeedsRefresh() {
			t.Fatalf("hint %+v did not mark the index dirty", change)
		}
		checkIndex(t, ix, "dir/nested.txt", "file.txt")
	}
}

func TestIndexApplyHintLimit(t *testing.T) {
	root := searchTempDir(t)
	old := writeSearchFixture(t, root, "area/old.txt", "")
	writeSearchFixture(t, root, "sibling/keep.txt", "")
	ix := NewIndex(root, IndexOptions{MaxFiles: 2})
	refreshIndex(t, ix)

	omitted := writeSearchFixture(t, root, "sibling/omitted.txt", "")
	ix.Apply([]workspace.Change{{Op: workspace.Created, Path: omitted}})
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	newName := writeSearchFixture(t, root, "area/new.txt", "")
	hint := workspace.Change{Op: workspace.Hint, Path: filepath.Dir(old), IsDir: true}
	ix.Apply([]workspace.Change{hint})
	checkIndex(t, ix, "area/new.txt", "sibling/keep.txt")
	if !ix.Truncated() || ix.NeedsRefresh() {
		t.Fatal("subtree replacement at capacity should stay truncated without a refresh")
	}

	if err := os.Remove(newName); err != nil {
		t.Fatal(err)
	}
	ix.Apply([]workspace.Change{hint})
	checkIndex(t, ix, "sibling/keep.txt")
	if !ix.NeedsRefresh() {
		t.Fatal("free capacity should trigger a refresh for entries omitted elsewhere")
	}
	refreshIndex(t, ix)
	checkIndex(t, ix, "sibling/keep.txt", "sibling/omitted.txt")
}
