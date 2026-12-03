package agents

import (
	"encoding/xml"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
)

const (
	ideContextOpen  = `<ide_context kind="`
	ideContextClose = "</ide_context>"
)

var ideContextPathLine = strings.NewReplacer("\r", `\r`, "\n", `\n`)

// FormatIDEContext renders a file, selection, or diff as a tagged prompt block.
// It returns an empty string for unsupported kinds or unresolvable paths.
func FormatIDEContext(ref Ref, root string) string {
	filePath := ref.Path
	if !isAbsoluteIDEPath(filePath) {
		if root != "" {
			filePath = filepath.Join(root, filePath)
		}
		var err error
		filePath, err = filepath.Abs(filePath)
		if err != nil {
			return ""
		}
	}
	name := ideContextPathLine.Replace(ideContextPathLabel(filePath, root))

	var kind, description, lines, language string
	withBody := false
	switch ref.Kind {
	case RefFile:
		kind = "file"
		lines = fmt.Sprintf(` line="%d"`, ref.StartLine)
		description = fmt.Sprintf("The user is viewing %s in the editor with the cursor on line %d. This may or may not be related to the request; read the file only if needed.", name, ref.StartLine)
	case RefSelection:
		kind = "selection"
		lines = fmt.Sprintf(` start="%d" end="%d"`, ref.StartLine, ref.EndLine)
		selection := fmt.Sprintf("lines %d-%d of %s", ref.StartLine, ref.EndLine, name)
		withBody = len(ref.Text) <= maxEmbeddedFileBytes
		if withBody {
			description = "The user has selected " + selection + " in the editor. This may or may not be related to the request."
			language = strings.TrimPrefix(path.Ext(acp.ResourceLinkBlock(filePath).Name), ".")
			if strings.ContainsAny(language, "`\r\n") {
				language = ""
			}
		} else {
			description = "The user's selection of " + selection + " is too large to include. Read the file only if needed."
		}
	case RefDiff:
		kind = "diff"
		description = "Changes in " + name
		language = "diff"
		withBody = true
	default:
		return ""
	}

	var tag strings.Builder
	tag.WriteString(ideContextOpen + kind + `" path="`)
	xml.EscapeText(&tag, []byte(filePath))
	tag.WriteByte('"')
	tag.WriteString(lines)
	if ref.Implicit && ref.Kind != RefDiff {
		tag.WriteString(` implicit="true"`)
	}
	tag.WriteString(">\n" + description + "\n")
	if withBody {
		fence := backtickFence(ref.Text)
		// The added LF separates the payload from the closing fence, even
		// when the payload already ends with a newline.
		tag.WriteString(fence + language + "\n")
		tag.WriteString(ref.Text)
		tag.WriteString("\n" + fence + "\n")
	}
	tag.WriteString(ideContextClose)
	return tag.String()
}

func isAbsoluteIDEPath(filePath string) bool {
	if strings.HasPrefix(filePath, "/") || strings.HasPrefix(filePath, `\\`) {
		return true
	}
	if len(filePath) < 3 || filePath[1] != ':' || (filePath[2] != '/' && filePath[2] != '\\') {
		return false
	}
	drive := filePath[0] | 0x20
	return 'a' <= drive && drive <= 'z'
}

func ideContextPathLabel(filePath, root string) string {
	if filepath.IsAbs(root) && filepath.IsAbs(filePath) {
		if relative, err := filepath.Rel(root, filePath); err == nil {
			return filepath.ToSlash(relative)
		}
	}
	return filePath
}

func backtickFence(content string) string {
	length := 3
	for run := range strings.FieldsFuncSeq(content, func(r rune) bool { return r != '`' }) {
		length = max(length, len(run)+1)
	}
	return strings.Repeat("`", length)
}

// ParseIDEContext splits complete context tags from readable user text.
// A truncated tag remains readable once the message is final.
func ParseIDEContext(text string) (rest string, refs []Ref) {
	return parseIDEContext(text, true)
}

func parseIDEContext(text string, final bool) (string, []Ref) {
	original := text
	var rest strings.Builder
	var refs []Ref
	for {
		start := strings.IndexByte(text, '<')
		if start < 0 {
			break
		}
		ref, consumed := parseIDEContextTag(text[start:])
		switch {
		case consumed > 0:
			rest.WriteString(text[:start])
			refs = append(refs, ref)
			text = text[start+consumed:]
		case consumed == 0:
			rest.WriteString(text[:start+1])
			text = text[start+1:]
		case final:
			if len(refs) == 0 {
				return original, nil
			}
			return strings.TrimSpace(rest.String() + text), refs
		default:
			rest.WriteString(text[:start])
			return strings.TrimSpace(rest.String()), refs
		}
	}
	if len(refs) == 0 {
		return original, nil
	}
	rest.WriteString(text)
	return strings.TrimSpace(rest.String()), refs
}

// parseIDEContextTag returns the consumed byte count, zero for ordinary text,
// or -1 when a potential generated tag needs more bytes.
func parseIDEContextTag(text string) (Ref, int) {
	attributes, ok := strings.CutPrefix(text, ideContextOpen)
	if !ok {
		if strings.HasPrefix(ideContextOpen, text) {
			return Ref{}, -1
		}
		return Ref{}, 0
	}

	end := strings.IndexAny(attributes, "<>")
	if end < 0 {
		for _, prefix := range [...]string{`file" path="`, `selection" path="`, `diff" path="`} {
			if strings.HasPrefix(prefix, attributes) || strings.HasPrefix(attributes, prefix) {
				return Ref{}, -1
			}
		}
	}
	if end < 0 || attributes[end] != '>' {
		return Ref{}, 0
	}
	end += len(ideContextOpen) + 1
	ref, valid := parseIDEContextHeader(text[:end])
	if !valid {
		return Ref{}, 0
	}
	body, consumed := parseIDEContextBody(text[end:], ref.Kind)
	if consumed <= 0 {
		return Ref{}, consumed
	}
	ref.Text = body
	return ref, end + consumed
}

func parseIDEContextHeader(text string) (Ref, bool) {
	token, err := xml.NewDecoder(strings.NewReader(text)).Token()
	header, ok := token.(xml.StartElement)
	if err != nil || !ok || strings.HasSuffix(text, "/>") {
		return Ref{}, false
	}
	attrs := make(map[string]string, len(header.Attr))
	for _, attr := range header.Attr {
		if _, duplicate := attrs[attr.Name.Local]; duplicate || attr.Name.Space != "" {
			return Ref{}, false
		}
		attrs[attr.Name.Local] = attr.Value
	}
	ref := Ref{Path: attrs["path"]}
	if !isAbsoluteIDEPath(ref.Path) {
		return Ref{}, false
	}
	if implicit, present := attrs["implicit"]; present {
		if implicit != "true" {
			return Ref{}, false
		}
		ref.Implicit = true
		delete(attrs, "implicit")
	}
	switch attrs["kind"] {
	case "file":
		ref.Kind = RefFile
		line, err := strconv.Atoi(attrs["line"])
		ref.StartLine = line
		return ref, len(attrs) == 3 && err == nil && line > 0
	case "selection":
		ref.Kind = RefSelection
		start, startErr := strconv.Atoi(attrs["start"])
		end, endErr := strconv.Atoi(attrs["end"])
		ref.StartLine, ref.EndLine = start, end
		return ref, len(attrs) == 4 && startErr == nil && endErr == nil && start > 0 && end >= start
	case "diff":
		ref.Kind = RefDiff
		return ref, len(attrs) == 2 && !ref.Implicit
	default:
		return Ref{}, false
	}
}

func parseIDEContextBody(text string, kind RefKind) (string, int) {
	if text == "" {
		return "", -1
	}
	description, ok := strings.CutPrefix(text, "\n")
	if !ok {
		return "", 0
	}
	line, content, ok := strings.Cut(description, "\n")
	if !ok {
		return "", -1
	}
	if line == "" {
		return "", 0
	}
	if content == "" {
		return "", -1
	}
	if kind != RefDiff {
		if remaining, closed := strings.CutPrefix(content, ideContextClose); closed {
			return "", len(text) - len(remaining)
		}
		if strings.HasPrefix(ideContextClose, content) {
			return "", -1
		}
	}
	if kind == RefFile || content[0] != '`' {
		return "", 0
	}
	opener, payload, ok := strings.Cut(content, "\n")
	if !ok {
		return "", -1
	}
	language := strings.TrimLeft(opener, "`")
	fence := opener[:len(opener)-len(language)]
	if len(fence) < 3 || strings.ContainsAny(language, "`\r") {
		return "", 0
	}
	// The closing fence is longer than any backtick run in the original
	// payload, so the framing cannot match a line inside the payload.
	body, remaining, closed := strings.Cut(payload, "\n"+fence+"\n"+ideContextClose)
	if !closed {
		return "", -1
	}
	return body, len(text) - len(remaining)
}
