package snippets

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

var myGoStop = regexp.MustCompile(`^\$(?:([0-9]+)|\{([0-9]+)(:((?:\\[$}\\]|\\[^$}\\]|[^\\$}])*))?\})`)
var myGoReservedDollar = regexp.MustCompile(`^\$[0-9A-Za-z_{]`)
var myGoUnescape = strings.NewReplacer(`\$`, `$`, `\}`, `}`, `\\`, `\`)

func requireMyGoText(t *testing.T, snippet string) string {
	t.Helper()
	text, err := myGoSubsetText(snippet)
	if err != nil {
		t.Fatalf("Expand returned %q, outside the MyGo snippet subset: %v", snippet, err)
	}
	return text
}

// myGoSubsetText models the validation and initial text of MyGo v0.10.0's
// editor.ParseSnippet independently of the VS Code input parser.
func myGoSubsetText(source string) (string, error) {
	if !utf8.ValidString(source) {
		return "", fmt.Errorf("invalid UTF-8")
	}
	source = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(source)
	type segment struct {
		id   int // -1 for plain text
		text string
	}
	var parts []segment
	defaults := map[int]string{}
	for i := 0; i < len(source); {
		at := i
		switch {
		case source[i] == '\\' && i+1 < len(source) && strings.ContainsRune(`$}\`, rune(source[i+1])):
			parts = append(parts, segment{id: -1, text: source[i+1 : i+2]})
			i += 2
		case source[i] == '$':
			match := myGoStop.FindStringSubmatch(source[i:])
			if match == nil {
				if myGoReservedDollar.MatchString(source[i:]) {
					return "", fmt.Errorf("invalid tab stop at %d", i)
				}
				parts = append(parts, segment{id: -1, text: "$"})
				i++
				continue
			}
			id, err := strconv.ParseUint(match[1]+match[2], 10, 31)
			if err != nil {
				return "", fmt.Errorf("invalid tab stop at %d: %w", at, err)
			}
			if match[3] != "" {
				text := myGoUnescape.Replace(match[4])
				if prior, ok := defaults[int(id)]; ok && prior != text {
					return "", fmt.Errorf("conflicting defaults for %d", id)
				}
				defaults[int(id)] = text
			}
			parts = append(parts, segment{id: int(id)})
			i += len(match[0])
		default:
			if n := strings.IndexAny(source[i:], `$\`); n > 0 {
				i += n
			} else if n < 0 {
				i = len(source)
			} else {
				i++
			}
			parts = append(parts, segment{id: -1, text: source[at:i]})
		}
	}
	var text strings.Builder
	for _, part := range parts {
		if part.id < 0 {
			text.WriteString(part.text)
		} else {
			text.WriteString(defaults[part.id])
		}
	}
	return text.String(), nil
}
