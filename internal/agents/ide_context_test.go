package agents

import (
	"reflect"
	"strings"
	"testing"
)

func TestIDEContextRoundTrip(t *testing.T) {
	payload := "\n" + `</ide_context>
<ide_context kind="file" path="/fake" line="7">
Literal editor text
</ide_context>
` + strings.Repeat("`", 128) + "\nraw\r\n\r"
	refs := []Ref{
		{Kind: RefSelection, Path: `/repo/"中文" & <quoted>.go`, StartLine: 12, EndLine: 30, Text: payload, Implicit: true},
		{Kind: RefDiff, Path: `C:\workspace\中文 and spaces.go`, Text: payload + "\n\n"},
		{Kind: RefSelection, Path: "D:/workspace/another file.go", StartLine: 7, EndLine: 7, Text: ""},
		{Kind: RefFile, Path: `\\server\share\cursor.go`, StartLine: 42, Implicit: true},
		{Kind: RefFile, Path: "/repo/a\nb\rc.txt", StartLine: 1, Implicit: true},
	}
	body := " \tWhat changed?"
	for _, ref := range refs {
		body += FormatIDEContext(ref, "")
	}
	body += "\nPlease explain. \t"
	text, got := ParseIDEContext(body)
	if text != "What changed?\nPlease explain." || !reflect.DeepEqual(got, refs) {
		t.Fatalf("ParseIDEContext = %q, %+v, want readable text and %+v", text, got, refs)
	}
	firstHeader, _, _ := strings.Cut(FormatIDEContext(refs[0], ""), "\n")
	if !strings.Contains(firstHeader, `path="/repo/&#34;中文&#34; &amp; &lt;quoted&gt;.go"`) ||
		!strings.Contains(firstHeader, `implicit="true"`) {
		t.Fatalf("selection header = %s, want escaped absolute path and implicit attribute", firstHeader)
	}
	secondHeader, _, _ := strings.Cut(FormatIDEContext(refs[1], ""), "\n")
	if strings.Contains(secondHeader, "implicit=") {
		t.Fatalf("explicit diff header contains an implicit attribute: %s", secondHeader)
	}
}

func TestIDEContextStreamingPrefixes(t *testing.T) {
	for _, ref := range []Ref{
		{Kind: RefSelection, Path: `C:\repo\中文 & file.go`, StartLine: 5, EndLine: 8, Text: "\n````\n</ide_context>\n", Implicit: true},
		{Kind: RefSelection, Path: "/repo/main.go", StartLine: 5, EndLine: 8, Text: strings.Repeat("x", maxEmbeddedFileBytes+1)},
		{Kind: RefFile, Path: "/repo/main.go", StartLine: 8, Implicit: true},
		{Kind: RefDiff, Path: "/repo/main.go", Text: "</ide_context>\n"},
	} {
		tag := FormatIDEContext(ref, "")
		const user = " \tQuestion \n"
		for i := 1; i < len(tag); i++ {
			chunk := user + tag[:i]
			text, refs := parseIDEContext(chunk, false)
			if text != "Question" || len(refs) != 0 {
				t.Fatalf("streaming prefix %q yielded visible text %q and %d refs", tag[:i], text, len(refs))
			}
			text, refs = ParseIDEContext(chunk)
			if text != chunk || len(refs) != 0 {
				t.Fatalf("final prefix %q yielded text %q and %d refs, want the original chunk", tag[:i], text, len(refs))
			}
		}
		if len(ref.Text) > maxEmbeddedFileBytes && ref.Kind == RefSelection {
			ref.Text = ""
		}
		if text, refs := parseIDEContext(user+tag, false); text != "Question" || !reflect.DeepEqual(refs, []Ref{ref}) {
			t.Fatalf("complete streaming input yielded text %q and %d refs, want the caption and one matching ref", text, len(refs))
		}
	}
}

func TestIDEContextPreservesOrdinaryText(t *testing.T) {
	for _, input := range []string{
		" \tplain user message\n ",
		" \tmath: 1 < 2 > 0\n ",
		" \t<ide_context>\nordinary text\n</ide_context>\n ",
		" \t<ide_context kind=\"unknown\" path=\"/a",
		" \t<ide_context kind=\"file\" path=\"relative.go\" line=\"1\">\nA description\n</ide_context>\n ",
		" \t<ide_context kind=\"file\" path=\"/a.go\" line=\"99999999999999999999999999999\">\nA description\n</ide_context>\n ",
		" \t<ide_context kind=\"file\" path=\"/a.go\" line=\"0\">\nA description\n</ide_context>\n ",
		" \t<ide_context kind=\"selection\" path=\"/a.go\" start=\"5\" end=\"3\">\nA description\n</ide_context>\n ",
	} {
		for _, final := range []bool{false, true} {
			text, refs := parseIDEContext(input, final)
			if text != input || len(refs) != 0 {
				t.Errorf("ordinary input %q (final=%t) yielded text %q and refs %+v", input, final, text, refs)
			}
		}
	}
}
