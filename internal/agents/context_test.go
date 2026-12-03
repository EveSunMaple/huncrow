package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func TestBlocksFileEmbedding(t *testing.T) {
	// A three-byte rune and a trailing ASCII byte make the cutoff exact.
	boundary := strings.Repeat("中", (256*1024)/3) + "x"
	for _, tt := range []struct{ name, disk, content string }{
		{"at byte cutoff", boundary, boundary},
		{"open buffer overrides disk", "saved", "edited"},
		{"unsaved file", "", "new file contents"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "draft.txt")
			if tt.disk != "" {
				if err := os.WriteFile(filePath, []byte(tt.disk), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Blocks([]Ref{{Kind: RefFile, Path: filePath}}, acp.PromptCapabilities{EmbeddedContext: true}, func(path string) (string, error) {
				if path != filePath {
					t.Fatalf("read path = %q, want %q", path, filePath)
				}
				return tt.content, nil
			})
			if err != nil || len(got) != 1 || got[0].Type != "resource" || got[0].Resource == nil {
				t.Fatalf("Blocks = %+v, %v, want one embedded resource", got, err)
			}
			if !reflect.DeepEqual(got[0], acp.EmbeddedTextBlock(filePath, tt.content)) {
				t.Fatalf("embedded resource URI = %q, text bytes = %d, want matching path and text", got[0].Resource.URI, len(got[0].Resource.Text))
			}
		})
	}
}

func TestBlocksFileLinks(t *testing.T) {
	largeText := strings.Repeat("x", 256*1024+1)
	for _, tt := range []struct {
		name, disk, content string
		embedded, wantRead  bool
		missing, readFails  bool
		wantSize            int64 // -1 means there is no known size.
	}{
		{name: "no capability", wantSize: 0},
		{name: "disk exceeds limit", disk: largeText, content: "short buffer", embedded: true, wantSize: 256*1024 + 1},
		{name: "buffer exceeds limit", disk: "saved", content: largeText, embedded: true, wantRead: true, wantSize: 5},
		{name: "missing disk size", content: largeText, embedded: true, wantRead: true, missing: true, wantSize: 256*1024 + 1},
		{name: "invalid UTF-8", disk: "\xff", content: "\xff", embedded: true, wantRead: true, wantSize: 1},
		{name: "NUL byte", disk: "hello\x00", content: "hello\x00", embedded: true, wantRead: true, wantSize: 6},
		{name: "read failure", disk: "saved", embedded: true, wantRead: true, readFails: true, wantSize: 5},
		{name: "missing file and read failure", embedded: true, wantRead: true, missing: true, readFails: true, wantSize: -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "attached.txt")
			if !tt.missing {
				if err := os.WriteFile(filePath, []byte(tt.disk), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			read := func(string) (string, error) {
				called = true
				if tt.readFails {
					return "", errors.New("read failed")
				}
				return tt.content, nil
			}
			got, err := Blocks([]Ref{{Kind: RefFile, Path: filePath}}, acp.PromptCapabilities{EmbeddedContext: tt.embedded}, read)
			if called != tt.wantRead {
				t.Errorf("read called = %v, want %v", called, tt.wantRead)
			}
			want := acp.ResourceLinkBlock(filePath)
			if tt.wantSize >= 0 {
				want.Size = &tt.wantSize
			}
			if err != nil || !reflect.DeepEqual(got, []acp.ContentBlock{want}) {
				t.Fatalf("Blocks = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestBlocksNonRegularFile(t *testing.T) {
	got, err := Blocks([]Ref{{Kind: RefFile, Path: t.TempDir()}}, acp.PromptCapabilities{EmbeddedContext: true}, func(path string) (string, error) {
		t.Fatalf("read called for non-regular file %q", path)
		return "", nil
	})
	if err != nil || len(got) != 1 || got[0].Type != "resource_link" {
		t.Fatalf("Blocks = %+v, %v, want a resource link", got, err)
	}
}

func TestBlocksSelectionURI(t *testing.T) {
	for _, tt := range []struct {
		path, uri  string
		start, end int
	}{
		{"/workspace/main.go", "file:///workspace/main.go#L5", 5, 5},
		{"/workspace/資料/a #1.go", "file:///workspace/%E8%B3%87%E6%96%99/a%20%231.go#L2:4", 2, 4},
		{"C:\\開発\\one file.go", "file:///C:/%E9%96%8B%E7%99%BA/one%20file.go#L5:6", 5, 6},
		{"D:/開発/my file.go", "file:///D:/%E9%96%8B%E7%99%BA/my%20file.go#L5", 5, 5},
		{"\\\\server\\share\\file.go", "file://server/share/file.go#L1", 1, 1},
	} {
		t.Run(tt.path, func(t *testing.T) {
			ref := Ref{Kind: RefSelection, Path: tt.path, StartLine: tt.start, EndLine: tt.end, Text: "selected"}
			got, err := Blocks([]Ref{ref}, acp.PromptCapabilities{EmbeddedContext: true}, nil)
			if err != nil || len(got) != 1 || got[0].Type != "resource" || got[0].Resource == nil {
				t.Fatalf("Blocks = %+v, %v, want one embedded resource", got, err)
			}
			want := acp.TextResource{URI: tt.uri, Text: ref.Text, MimeType: "text/plain"}
			if *got[0].Resource != want {
				t.Fatalf("resource = %+v, want %+v", *got[0].Resource, want)
			}
		})
	}
}

func TestBlocksSelectionText(t *testing.T) {
	for _, tt := range []struct{ path, selection, fenced string }{
		{"/repo/main.go", "package main", "```go\npackage main\n```"},
		{"/repo/README", "intro\n", "```\nintro\n\n```"},
		{"/repo/`draft.md", "```go\ncode\n```\n", "````md\n```go\ncode\n```\n\n````"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			ref := Ref{Kind: RefSelection, Path: tt.path, StartLine: 10, EndLine: 11, Text: tt.selection}
			got, err := Blocks([]Ref{ref}, acp.PromptCapabilities{}, nil)
			want := fmt.Sprintf("<ide_context kind=\"selection\" path=\"%s\" start=\"10\" end=\"11\">\n"+
				"The user has selected lines 10-11 of %s in the editor. This may or may not be related to the request.\n"+
				"%s\n</ide_context>", tt.path, tt.path, tt.fenced)
			if err != nil || !reflect.DeepEqual(got, []acp.ContentBlock{acp.TextBlock(want)}) {
				t.Fatalf("Blocks = %+v, %v, want %q", got, err, want)
			}
		})
	}
}

func TestBlocksImplicitContext(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "main.go")
	if err := os.WriteFile(filePath, []byte("disk contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	selection := Ref{Kind: RefSelection, Path: filePath, StartLine: 4, EndLine: 6, Text: "selected", Implicit: true}
	file := Ref{Kind: RefFile, Path: filePath, StartLine: 6, Implicit: true}
	project := Ref{Kind: RefProject, Path: root}
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprintf("embedded=%t", embedded), func(t *testing.T) {
			blocks, err := Blocks([]Ref{selection, file, project}, acp.PromptCapabilities{EmbeddedContext: embedded}, func(path string) (string, error) {
				t.Fatalf("read called for implicit context at %q", path)
				return "", nil
			})
			if err != nil || len(blocks) != 3 || blocks[0].Type != "text" || blocks[1].Type != "text" {
				t.Fatalf("Blocks = %+v, %v, want two tagged text blocks and the project", blocks, err)
			}
			if !strings.Contains(blocks[0].Text, "selected lines 4-6 of main.go in the editor") ||
				!strings.Contains(blocks[1].Text, "viewing main.go in the editor with the cursor on line 6") ||
				!strings.Contains(blocks[1].Text, "read the file only if needed") ||
				strings.Contains(blocks[1].Text, "disk contents") {
				t.Fatalf("implicit block descriptions = %q, %q", blocks[0].Text, blocks[1].Text)
			}
			rest, got := ParseIDEContext(blocks[0].Text + blocks[1].Text)
			if rest != "" || !reflect.DeepEqual(got, []Ref{selection, file}) {
				t.Fatalf("parsed blocks = %q, %+v, want just the selection and cursor references", rest, got)
			}
		})
	}
}

func TestBlocksSelectionSizeLimit(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "main.go")
	atLimit := strings.Repeat("中", maxEmbeddedFileBytes/3) + "x"
	for _, embedded := range []bool{false, true} {
		for _, implicit := range []bool{false, true} {
			t.Run(fmt.Sprintf("embedded=%t/implicit=%t", embedded, implicit), func(t *testing.T) {
				caps := acp.PromptCapabilities{EmbeddedContext: embedded}
				at := Ref{Kind: RefSelection, Path: filePath, StartLine: 8, EndLine: 11, Text: atLimit, Implicit: implicit}
				over := at
				over.Text += "!"
				got, err := Blocks([]Ref{at, over}, caps, nil)
				if err != nil || len(got) != 2 {
					t.Fatalf("Blocks returned %d entries and %v, want two selections", len(got), err)
				}
				if embedded && !implicit {
					if got[0].Type != "resource" || got[0].Resource == nil || got[0].Resource.Text != atLimit {
						t.Fatal("selection at the byte limit was not embedded as a resource")
					}
				} else {
					rest, refs := ParseIDEContext(got[0].Text)
					if got[0].Type != "text" || rest != "" || len(refs) != 1 || refs[0] != at {
						t.Fatal("selection at the byte limit did not round trip in a text tag")
					}
				}
				want := over
				want.Text = ""
				rest, refs := ParseIDEContext(got[1].Text)
				if got[1].Type != "text" || rest != "" || len(refs) != 1 || refs[0] != want ||
					!strings.Contains(got[1].Text, "lines 8-11") || !strings.Contains(got[1].Text, "too large to include") {
					t.Fatal("selection over the byte limit did not produce a description-only tag with its line range")
				}
			})
		}
	}
}

func TestBlocksDiff(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "src", "main.go")
	unrooted, err := filepath.Abs("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	const diff = "@@ -1,2 +1,2 @@\n-before\n+after\n ```\n"
	for _, tt := range []struct {
		name, path, pathAttr, label string
		withProject                 bool
	}{
		{"project root after diff", absolute, absolute, "src/main.go", true},
		{"outside project root", filepath.Join(root, "..", "sibling.go"), filepath.Join(root, "..", "sibling.go"), "../sibling.go", true},
		{"relative with project root", "src/main.go", absolute, "src/main.go", true},
		{"relative with no known root", "src/main.go", unrooted, unrooted, false},
		{"absolute with no known root", absolute, absolute, absolute, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			refs := []Ref{{Kind: RefDiff, Path: tt.path, Text: diff}}
			if tt.withProject {
				refs = append(refs, Ref{Kind: RefProject, Path: root})
			}
			for _, embedded := range []bool{false, true} {
				got, err := Blocks(refs, acp.PromptCapabilities{EmbeddedContext: embedded}, nil)
				want := acp.TextBlock(fmt.Sprintf("<ide_context kind=\"diff\" path=\"%s\">\nChanges in %s\n````diff\n%s\n````\n</ide_context>",
					tt.pathAttr, tt.label, diff))
				if err != nil || len(got) != len(refs) || !reflect.DeepEqual(got[0], want) {
					t.Fatalf("Blocks (embedded=%t) = %+v, %v, want first block %+v", embedded, got, err, want)
				}
			}
		})
	}
}

func TestBlocksDedupAndOrder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project.txt")
	first := filepath.Join(root, "first.go")
	second := filepath.Join(root, "second.go")
	dir := filepath.Join(root, "dir.txt")
	implicit := Ref{Kind: RefFile, Path: first, StartLine: 3, Implicit: true}
	refs := []Ref{
		implicit,
		{Kind: RefFile, Path: first},
		{Kind: RefDir, Path: dir},
		{Kind: RefFile, Path: first},
		implicit,
		{Kind: RefSelection, Path: first, StartLine: 2, EndLine: 2, Text: "selected"},
		{Kind: RefProject, Path: root},
		{Kind: RefFile, Path: second},
	}
	var reads []string
	got, err := Blocks(refs, acp.PromptCapabilities{EmbeddedContext: true}, func(path string) (string, error) {
		reads = append(reads, path)
		return "file contents", nil
	})
	dirLink, projectLink := acp.ResourceLinkBlock(dir), acp.ResourceLinkBlock(root)
	dirLink.MimeType, projectLink.MimeType = "", ""
	selection := acp.EmbeddedTextBlock(first, "selected")
	selection.Resource.URI += "#L2"
	implicitBlock := acp.TextBlock(FormatIDEContext(implicit, root))
	want := []acp.ContentBlock{
		implicitBlock,
		acp.EmbeddedTextBlock(first, "file contents"),
		dirLink,
		implicitBlock,
		selection,
		projectLink,
		acp.EmbeddedTextBlock(second, "file contents"),
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Blocks = %+v, %v, want %+v", got, err, want)
	}
	if !reflect.DeepEqual(reads, []string{first, second}) {
		t.Fatalf("read paths = %q, want [%q %q]", reads, first, second)
	}
}

func TestRefLabel(t *testing.T) {
	const root = "/workspace/project"
	for _, tt := range []struct {
		ref  Ref
		want string
	}{
		{Ref{Kind: RefFile, Path: root + "/src/main.go"}, "main.go"},
		{Ref{Kind: RefDir, Path: root + "/src/"}, "src/"},
		{Ref{Kind: RefSelection, Path: root + "/src/main.go", StartLine: 10, EndLine: 20}, "main.go:10-20"},
		{Ref{Kind: RefDiff, Path: root + "/src/main.go"}, "main.go"},
		{Ref{Kind: RefProject, Path: root + "-2"}, "project-2"},
		{Ref{Kind: RefProject}, "project"},
		{Ref{Kind: RefFile, Path: "C:\\repo\\one file.txt"}, "one file.txt"},
	} {
		if got := tt.ref.Label(root); got != tt.want {
			t.Errorf("Ref %+v Label(%q) = %q, want %q", tt.ref, root, got, tt.want)
		}
	}
}

func TestReadPreferringOpenBufferThenDisk(t *testing.T) {
	dir := t.TempDir()
	onDisk := filepath.Join(dir, "disk.txt")
	if err := os.WriteFile(onDisk, []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(dir, "open.txt")
	read := ReadPreferring(func(p string) (string, bool) {
		if p == open {
			return "buffer", true
		}
		return "", false
	})
	if got, err := read(open); err != nil || got != "buffer" {
		t.Fatalf("open buffer = %q, %v", got, err)
	}
	if got, err := read(onDisk); err != nil || got != "disk" {
		t.Fatalf("disk = %q, %v", got, err)
	}
	if _, err := read(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing file read succeeded")
	}
	if got, err := ReadPreferring(nil)(onDisk); err != nil || got != "disk" {
		t.Fatalf("nil open = %q, %v", got, err)
	}
}
