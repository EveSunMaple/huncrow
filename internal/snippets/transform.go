package snippets

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type snippetTransform struct {
	pattern string
	format  []captureFormat
	flags   string
}

type captureFormat struct {
	index int // -1 for plain text
	mode  string
	text  string
	other string
}

var unescapeFormat = strings.NewReplacer(`\\`, `\`, `\/`, `/`, `\$`, `$`, `\}`, `}`, `\:`, `:`)

func readTransform(body string, start int) (*snippetTransform, int, bool) {
	end := unescapedIndex(body, start, '/', `/\`)
	if end == len(body) {
		return nil, 0, false
	}
	pattern := strings.ReplaceAll(body[start:end], `\/`, `/`)
	format, flagStart, ok := readFormat(body, end+1)
	if !ok {
		return nil, 0, false
	}
	flags := flagStart
	for flags < len(body) && strings.IndexByte("dgimsuvy", body[flags]) >= 0 {
		if strings.IndexByte(body[flagStart:flags], body[flags]) >= 0 {
			return nil, 0, false
		}
		flags++
	}
	if flags == len(body) || body[flags] != '}' {
		return nil, 0, false
	}
	return &snippetTransform{pattern: pattern, format: format, flags: body[flagStart:flags]}, flags + 1, true
}

func readFormat(body string, start int) ([]captureFormat, int, bool) {
	var format []captureFormat
	for i := start; i < len(body); {
		if escaped(body, i, `\/$}:`) {
			i += 2
			continue
		}
		if body[i] == '/' {
			return addFormatText(format, body[start:i]), i + 1, true
		}
		if body[i] == '$' {
			captureStart := i + 1
			braced := captureStart < len(body) && body[captureStart] == '{'
			if braced {
				captureStart++
			}
			if captureStart < len(body) && digit(body[captureStart]) {
				capture, end, ok := readCapture(body, captureStart, braced)
				if !ok {
					return nil, 0, false
				}
				format = append(addFormatText(format, body[start:i]), capture)
				i, start = end, end
				continue
			}
		}
		i++
	}
	return nil, 0, false
}

func addFormatText(format []captureFormat, text string) []captureFormat {
	if text == "" {
		return format
	}
	return append(format, captureFormat{index: -1, text: unescapeFormat.Replace(text)})
}

func readCapture(body string, start int, braced bool) (captureFormat, int, bool) {
	end := digitEnd(body, start)
	index, err := strconv.ParseUint(body[start:end], 10, 31)
	if err != nil {
		return captureFormat{}, 0, false
	}
	part := captureFormat{index: int(index)}
	if !braced {
		return part, end, true
	}
	if end == len(body) {
		return part, 0, false
	}
	if body[end] == '}' {
		return part, end + 1, true
	}
	if body[end] != ':' {
		return part, 0, false
	}
	close := unescapedIndex(body, end+1, '}', `\/$}:`)
	if close == len(body) || close == end+1 {
		return part, 0, false
	}
	part, ok := readCaptureMode(part, body[end+1:close])
	return part, close + 1, ok
}

func readCaptureMode(part captureFormat, source string) (captureFormat, bool) {
	switch source[0] {
	case '/':
		if identifierEnd(source, 1) != len(source) || len(source) == 1 {
			return part, false
		}
		part.mode = source
	case '?':
		colon := unescapedIndex(source, 1, ':', `\/$}:`)
		if colon == len(source) {
			return part, false
		}
		part.mode = "?"
		part.text = unescapeFormat.Replace(source[1:colon])
		part.other = unescapeFormat.Replace(source[colon+1:])
	case '+':
		part.mode, part.text = "+", unescapeFormat.Replace(source[1:])
	case '-':
		part.mode, part.other = "-", unescapeFormat.Replace(source[1:])
	default:
		part.mode, part.other = "-", unescapeFormat.Replace(source)
	}
	return part, true
}

func unescapedIndex(body string, start int, stop byte, special string) int {
	for i := start; i < len(body); i++ {
		if escaped(body, i, special) {
			i++
		} else if body[i] == stop {
			return i
		}
	}
	return len(body)
}

func (t snippetTransform) apply(value string) string {
	if strings.Trim(t.flags, "gim") != "" {
		return value // Unsupported JavaScript flags cannot be translated to Go.
	}
	pattern := t.pattern
	if flags := strings.ReplaceAll(t.flags, "g", ""); flags != "" {
		pattern = "(?" + flags + ")" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return value
	}
	if !strings.Contains(t.flags, "g") {
		if match := re.FindStringSubmatchIndex(value); match != nil {
			return value[:match[0]] + t.replacement(value, match) + value[match[1]:]
		}
		return t.unmatched(value)
	}
	matches := re.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return t.unmatched(value)
	}
	var result strings.Builder
	start := 0
	for _, match := range matches {
		result.WriteString(value[start:match[0]])
		result.WriteString(t.replacement(value, match))
		start = match[1]
	}
	result.WriteString(value[start:])
	return result.String()
}

func (t snippetTransform) unmatched(value string) string {
	for _, part := range t.format {
		if part.other != "" {
			return t.replacement(value, nil)
		}
	}
	return value
}

func (t snippetTransform) replacement(value string, match []int) string {
	var result strings.Builder
	for _, part := range t.format {
		if part.index < 0 {
			result.WriteString(part.text)
			continue
		}
		capture := ""
		if part.index < len(match)/2 && match[part.index*2] >= 0 {
			capture = value[match[part.index*2]:match[part.index*2+1]]
		}
		result.WriteString(part.apply(capture))
	}
	return result.String()
}

func (f captureFormat) apply(value string) string {
	switch f.mode {
	case "/upcase":
		return strings.ToUpper(value)
	case "/downcase":
		return strings.ToLower(value)
	case "/capitalize":
		return firstRuneCase(value, unicode.ToUpper)
	case "/camelcase", "/pascalcase":
		return joinCaseWords(value, f.mode == "/camelcase")
	case "+":
		if value == "" {
			return ""
		}
		return f.text
	case "?":
		if value == "" {
			return f.other
		}
		return f.text
	case "-":
		if value == "" {
			return f.other
		}
	}
	return value
}

var caseWord = regexp.MustCompile(`[\p{L}0-9]+`)

func joinCaseWords(value string, camel bool) string {
	words := caseWord.FindAllString(value, -1)
	if len(words) == 0 {
		return value
	}
	var result strings.Builder
	for i, word := range words {
		if camel && i == 0 {
			result.WriteString(firstRuneCase(word, unicode.ToLower))
		} else {
			result.WriteString(firstRuneCase(word, unicode.ToUpper))
		}
	}
	return result.String()
}

func firstRuneCase(value string, convert func(rune) rune) string {
	if value == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(value)
	return string(convert(r)) + value[n:]
}
