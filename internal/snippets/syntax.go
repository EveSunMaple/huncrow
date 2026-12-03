package snippets

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type partKind uint8

const (
	partText partKind = iota
	partStop
	partDefault
	partChoice
	partTransform
)

type snippetPart struct {
	kind      partKind
	id        int
	name      string // empty for a numbered reference
	text      string // plain text or the first choice
	end       int    // first part outside a default
	transform *snippetTransform
}

type openDefault struct {
	part   int
	offset int
}

type snippetSyntax struct {
	body  string
	parts []snippetPart
	open  []openDefault
	err   error
}

var unescapeText = strings.NewReplacer(`\$`, `$`, `\}`, `}`, `\\`, `\`)

func parseSnippet(body string) snippetSyntax {
	s := snippetSyntax{body: body}
	start := 0
	for i := 0; i < len(body); {
		if escaped(body, i, `$}\`) {
			i += 2
			continue
		}
		if body[i] == '}' && len(s.open) > 0 {
			s.addText(start, i)
			s.parts[s.open[len(s.open)-1].part].end = len(s.parts)
			s.open = s.open[:len(s.open)-1]
			i++
			start = i
			continue
		}
		if body[i] != '$' {
			i++
			continue
		}
		part, end, problem := readReference(body, i)
		if end == i+1 && problem == "" {
			i++ // A dollar sign without a reference is ordinary text.
			continue
		}
		s.addText(start, i)
		if problem != "" {
			s.invalid(i, end, problem)
		} else {
			if part.kind == partDefault {
				s.open = append(s.open, openDefault{part: len(s.parts), offset: i})
			}
			s.parts = append(s.parts, part)
		}
		i, start = end, end
	}
	if len(s.open) > 0 {
		first := s.open[0]
		s.parts = s.parts[:first.part]
		s.invalid(first.offset, len(body), "unclosed snippet default")
	} else {
		s.addText(start, len(body))
	}
	return s
}

func (s *snippetSyntax) addText(start, end int) {
	if start < end {
		s.parts = append(s.parts, snippetPart{kind: partText, text: unescapeText.Replace(s.body[start:end])})
	}
}

func (s *snippetSyntax) invalid(start, end int, reason string) {
	if s.err == nil {
		s.err = fmt.Errorf("%s at byte %d", reason, start)
	}
	s.parts = append(s.parts, snippetPart{kind: partText, text: s.body[start:end]})
}

func readReference(body string, start int) (snippetPart, int, string) {
	i := start + 1
	braced := i < len(body) && body[i] == '{'
	if braced {
		i++
	}
	part := snippetPart{kind: partStop}
	nameEnd := identifierEnd(body, i)
	switch {
	case nameEnd > i:
		part.name = body[i:nameEnd]
		i = nameEnd
	case i < len(body) && digit(body[i]):
		end := digitEnd(body, i)
		id, err := strconv.ParseUint(body[i:end], 10, 31)
		if err != nil {
			if braced {
				end = badReferenceEnd(body, end)
			}
			return part, end, "invalid snippet tab stop"
		}
		part.id, i = int(id), end
	case braced:
		return part, badReferenceEnd(body, i), "invalid snippet reference"
	case i+1 < len(body) && (body[i] == '-' || body[i] == '+') && digit(body[i+1]):
		return part, digitEnd(body, i+1), "invalid snippet tab stop"
	default:
		return part, i, ""
	}
	if !braced {
		return part, i, ""
	}
	return readBracedReference(body, i, part)
}

func readBracedReference(body string, i int, part snippetPart) (snippetPart, int, string) {
	if i == len(body) {
		return part, i, "unclosed snippet reference"
	}
	switch body[i] {
	case '}':
		return part, i + 1, ""
	case ':':
		part.kind = partDefault
		return part, i + 1, ""
	case '|':
		if part.name == "" && part.id > 0 {
			if first, end, ok := readChoice(body, i+1); ok {
				part.kind, part.text = partChoice, first
				return part, end, ""
			}
		}
		return part, badReferenceEnd(body, i), "invalid snippet choice"
	case '/':
		if transform, end, ok := readTransform(body, i+1); ok {
			part.kind, part.transform = partTransform, transform
			return part, end, ""
		}
		return part, badReferenceEnd(body, i), "invalid snippet transform"
	default:
		return part, badReferenceEnd(body, i), "invalid snippet reference"
	}
}

var unescapeChoice = strings.NewReplacer(`\,`, `,`, `\|`, `|`, `\\`, `\`)

func readChoice(body string, start int) (string, int, bool) {
	firstEnd, optionStart := start, start
	for i := start; i < len(body); i++ {
		if escaped(body, i, `,|\`) {
			i++
			continue
		}
		switch body[i] {
		case '|', ',':
			if i == optionStart {
				return "", 0, false
			}
			if optionStart == start {
				firstEnd = i
			}
			if body[i] == '|' {
				if i+1 < len(body) && body[i+1] == '}' {
					return unescapeChoice.Replace(body[start:firstEnd]), i + 2, true
				}
				return "", 0, false
			}
			optionStart = i + 1
		}
	}
	return "", 0, false
}

// A malformed reference is literal as a whole, including any nested references.
func badReferenceEnd(body string, start int) int {
	depth := 1
	for i := start; i < len(body); i++ {
		if escaped(body, i, `$}\`) {
			i++
			continue
		}
		if body[i] == '$' && i+1 < len(body) && body[i+1] == '{' {
			depth++
			i++
		} else if body[i] == '}' {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(body)
}

func escaped(body string, i int, special string) bool {
	return body[i] == '\\' && i+1 < len(body) && strings.IndexByte(special, body[i+1]) >= 0
}

func identifierEnd(body string, i int) int {
	if i == len(body) || !identifierStart(body[i]) {
		return i
	}
	i++
	for i < len(body) && (identifierStart(body[i]) || digit(body[i])) {
		i++
	}
	return i
}

func identifierStart(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func digitEnd(body string, i int) int {
	for i < len(body) && digit(body[i]) {
		i++
	}
	return i
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

// Validate checks snippet syntax and reports the first problem.
func Validate(body string) error {
	if !utf8.ValidString(body) {
		return fmt.Errorf("snippet is not valid UTF-8")
	}
	return parseSnippet(body).err
}

// UsesSelection reports whether body references a selection variable.
func UsesSelection(body string) bool {
	return usesVariable(body, "TM_SELECTED_TEXT", "SELECTION")
}

// BodyUsesVariable reports whether body contains a snippet reference to name.
// Plain text, escaped references, and text inside choices are ignored.
func BodyUsesVariable(body, name string) bool {
	return usesVariable(body, name)
}

func usesVariable(body string, names ...string) bool {
	for _, part := range parseSnippet(body).parts {
		if part.name == "" {
			continue
		}
		for _, name := range names {
			if part.name == name {
				return true
			}
		}
	}
	return false
}
