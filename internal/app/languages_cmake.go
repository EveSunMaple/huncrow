package app

import (
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

var (
	cmakeOnce sync.Once
	cmakeLang *editor.Language
)

func cmakeLanguage() *editor.Language {
	cmakeOnce.Do(func() {
		cmakeLang = &editor.Language{
			Name:         "CMake",
			Extensions:   []string{".cmake"},
			Filenames:    []string{"CMakeLists.txt"},
			LineComment:  "#",
			BlockComment: [2]string{"#[[", "]]"},
			Brackets:     []editor.BracketPair{{Open: "(", Close: ")"}},
			AutoClose: []editor.BracketPair{
				{Open: "(", Close: ")"},
				{Open: "\"", Close: "\"", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
			},
			TabSize:   2,
			Tokenizer: cmakeTokenizer{},
		}
	})
	return cmakeLang
}

func isCMakePath(filePath string) bool {
	base := path.Base(strings.ReplaceAll(filePath, "\\", "/"))
	return strings.EqualFold(base, "CMakeLists.txt") || strings.EqualFold(path.Ext(base), ".cmake")
}

const (
	cmakeModeCode uint64 = iota
	cmakeModeQuotedString
	cmakeModeBracketComment
	cmakeModeBracketArg
)

func cmakePackState(mode uint64, eqCount int) uint64 {
	return mode | uint64(eqCount)<<4
}

func cmakeUnpackState(state uint64) (mode uint64, eqCount int) {
	return state & 0xf, int(state >> 4)
}

var cmakeControlKeywords = map[string]bool{
	"if": true, "elseif": true, "else": true, "endif": true,
	"foreach": true, "endforeach": true,
	"while": true, "endwhile": true,
	"function": true, "endfunction": true,
	"macro": true, "endmacro": true,
	"return": true, "break": true, "continue": true,
	"block": true, "endblock": true,
}

var cmakeConstants = map[string]bool{
	"ON": true, "OFF": true, "TRUE": true, "FALSE": true,
	"YES": true, "NO": true, "Y": true, "N": true,
	"IGNORE": true, "NOTFOUND": true,
}

var cmakeKeywordArgs = map[string]bool{
	"PUBLIC": true, "PRIVATE": true, "INTERFACE": true,
	"REQUIRED": true, "COMPONENTS": true,
	"STATIC": true, "SHARED": true, "MODULE": true, "OBJECT": true,
	"IMPORTED": true, "ALIAS": true, "VERSION": true, "LANGUAGES": true,
	"CACHE": true, "PARENT_SCOPE": true, "FORCE": true,
	"NAME": true, "COMMAND": true, "DEPENDS": true, "OUTPUT": true,
	"TARGET": true, "DESTINATION": true,
	"AND": true, "OR": true, "NOT": true,
	"STREQUAL": true, "EQUAL": true, "LESS": true, "GREATER": true,
	"MATCHES": true, "DEFINED": true, "EXISTS": true,
}

type cmakeTokenOut struct {
	toks []editor.Token
	base int
}

func (o *cmakeTokenOut) add(end int, kind editor.TokenKind) {
	if len(o.toks) > o.base {
		last := &o.toks[len(o.toks)-1]
		if last.End >= end {
			return
		}
		if last.Kind == kind {
			last.End = end
			return
		}
	}
	o.toks = append(o.toks, editor.Token{End: end, Kind: kind})
}

type cmakeTokenizer struct{}

func (t cmakeTokenizer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	out := cmakeTokenOut{toks: tokens, base: len(tokens)}
	mode, eqCount := cmakeUnpackState(state)
	atLineStart := mode == cmakeModeCode
	n := len(line)

	for i := 0; i < n; {
		switch mode {
		case cmakeModeBracketComment:
			closeEnd, closed := findCMakeBracketClose(line, i, eqCount)
			out.add(closeEnd, editor.TokenComment)
			i = closeEnd
			if closed {
				mode, eqCount = cmakeModeCode, 0
				atLineStart = false
			}
		case cmakeModeBracketArg:
			closeEnd, closed := findCMakeBracketClose(line, i, eqCount)
			out.add(closeEnd, editor.TokenString)
			i = closeEnd
			if closed {
				mode, eqCount = cmakeModeCode, 0
				atLineStart = false
			}
		case cmakeModeQuotedString:
			i, mode = t.lexQuotedString(&out, line, i)
			atLineStart = false
		default:
			var nextMode uint64
			var nextEq int
			i, nextMode, nextEq, atLineStart = t.lexCode(&out, line, i, atLineStart)
			mode, eqCount = nextMode, nextEq
		}
	}

	return out.toks, cmakePackState(mode, eqCount)
}

func (cmakeTokenizer) lexQuotedString(out *cmakeTokenOut, line string, i int) (int, uint64) {
	n := len(line)
	segStart := i
	for j := i; j < n; {
		c := line[j]
		if c == '\\' {
			if j > segStart {
				out.add(j, editor.TokenString)
			}
			e := min(n, j+2)
			if j+1 < n && line[j+1] >= utf8.RuneSelf {
				_, size := utf8.DecodeRuneInString(line[j+1:])
				e = j + 1 + size
			}
			out.add(e, editor.TokenEscape)
			j = e
			segStart = j
			continue
		}
		if c == '"' {
			out.add(j+1, editor.TokenString)
			return j + 1, cmakeModeCode
		}
		if c == '$' {
			if varEnd, ok := scanCMakeVarRef(line, j, true); ok {
				if j > segStart {
					out.add(j, editor.TokenString)
				}
				out.add(varEnd, editor.TokenVariable)
				j = varEnd
				segStart = j
				continue
			}
			if genEnd, ok := scanCMakeGenExpr(line, j, true); ok {
				if j > segStart {
					out.add(j, editor.TokenString)
				}
				emitCMakeGenExpr(out, line, j, genEnd, true)
				j = genEnd
				segStart = j
				continue
			}
		}
		if c < utf8.RuneSelf {
			j++
		} else {
			_, size := utf8.DecodeRuneInString(line[j:])
			j += size
		}
	}
	if n > segStart {
		out.add(n, editor.TokenString)
	}
	return n, cmakeModeQuotedString
}

func (cmakeTokenizer) lexCode(out *cmakeTokenOut, line string, i int, atLineStart bool) (int, uint64, int, bool) {
	n := len(line)
	c := line[i]

	if c == ' ' || c == '\t' || c == '\r' {
		j := i + 1
		for j < n && (line[j] == ' ' || line[j] == '\t' || line[j] == '\r') {
			j++
		}
		out.add(j, editor.TokenText)
		return j, cmakeModeCode, 0, atLineStart
	}

	if c == '#' {
		if openEnd, eq, ok := matchCMakeBracketOpen(line, i+1); ok {
			closeEnd, closed := findCMakeBracketClose(line, openEnd, eq)
			out.add(closeEnd, editor.TokenComment)
			if !closed {
				return closeEnd, cmakeModeBracketComment, eq, false
			}
			return closeEnd, cmakeModeCode, 0, false
		}
		out.add(n, editor.TokenComment)
		return n, cmakeModeCode, 0, false
	}

	if c == '"' {
		out.add(i+1, editor.TokenString)
		return i + 1, cmakeModeQuotedString, 0, false
	}

	if c == '[' && (i == 0 || isCMakeArgDelimiter(line[i-1])) {
		if openEnd, eq, ok := matchCMakeBracketOpen(line, i); ok {
			closeEnd, closed := findCMakeBracketClose(line, openEnd, eq)
			out.add(closeEnd, editor.TokenString)
			if !closed {
				return closeEnd, cmakeModeBracketArg, eq, false
			}
			return closeEnd, cmakeModeCode, 0, false
		}
	}

	if c == '$' {
		if varEnd, ok := scanCMakeVarRef(line, i, false); ok {
			out.add(varEnd, editor.TokenVariable)
			return varEnd, cmakeModeCode, 0, false
		}
		if genEnd, ok := scanCMakeGenExpr(line, i, false); ok {
			emitCMakeGenExpr(out, line, i, genEnd, false)
			return genEnd, cmakeModeCode, 0, false
		}
	}

	if c == '\\' && i+1 < n {
		_, size := utf8.DecodeRuneInString(line[i+1:])
		out.add(i+1+size, editor.TokenEscape)
		return i + 1 + size, cmakeModeCode, 0, false
	}

	if c == '(' || c == ')' || c == ';' {
		out.add(i+1, editor.TokenPunctuation)
		return i + 1, cmakeModeCode, 0, false
	}

	if c >= '0' && c <= '9' {
		if numEnd, ok := scanCMakeNumber(line, i); ok {
			out.add(numEnd, editor.TokenNumber)
			return numEnd, cmakeModeCode, 0, false
		}
	}

	if isCMakeIdentStart(c) {
		j := i + 1
		for j < n && isCMakeIdentPart(line[j]) {
			j++
		}
		word := line[i:j]
		boundBefore := i == 0 || isCMakeArgDelimiter(line[i-1])
		boundAfter := j == n || isCMakeArgDelimiter(line[j])
		kind := editor.TokenVariable
		if boundBefore && boundAfter {
			switch {
			case cmakeControlKeywords[strings.ToLower(word)]:
				kind = editor.TokenKeyword
			case atLineStart && isCMakeCallAhead(line, j):
				kind = editor.TokenFunction
			case cmakeConstants[word]:
				kind = editor.TokenConstant
			case cmakeKeywordArgs[word]:
				kind = editor.TokenKeyword
			}
		}
		out.add(j, kind)
		return j, cmakeModeCode, 0, false
	}

	_, size := utf8.DecodeRuneInString(line[i:])
	out.add(i+size, editor.TokenText)
	return i + size, cmakeModeCode, 0, false
}

func matchCMakeBracketOpen(line string, i int) (end int, eqCount int, ok bool) {
	if i >= len(line) || line[i] != '[' {
		return 0, 0, false
	}
	j := i + 1
	for j < len(line) && line[j] == '=' {
		j++
	}
	if j < len(line) && line[j] == '[' {
		return j + 1, j - (i + 1), true
	}
	return 0, 0, false
}

func findCMakeBracketClose(line string, i int, eqCount int) (int, bool) {
	n := len(line)
	need := eqCount + 2
	for j := i; j+need <= n; j++ {
		if line[j] != ']' {
			continue
		}
		matched := true
		for k := 1; k <= eqCount; k++ {
			if line[j+k] != '=' {
				matched = false
				break
			}
		}
		if matched && line[j+eqCount+1] == ']' {
			return j + need, true
		}
	}
	return n, false
}

func scanCMakeVarRef(line string, i int, stopQuote bool) (int, bool) {
	if i+1 >= len(line) || line[i] != '$' {
		return 0, false
	}
	var openBrace int
	switch {
	case line[i+1] == '{':
		openBrace = i + 1
	case strings.HasPrefix(line[i+1:], "ENV{"):
		openBrace = i + 4
	case strings.HasPrefix(line[i+1:], "CACHE{"):
		openBrace = i + 6
	default:
		return 0, false
	}
	depth := 1
	for j := openBrace + 1; j < len(line); {
		c := line[j]
		if stopQuote {
			if c == '\\' {
				if j+1 < len(line) {
					_, size := utf8.DecodeRuneInString(line[j+1:])
					j += 1 + size
					continue
				}
				return 0, false
			}
			if c == '"' {
				return 0, false
			}
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return j + 1, true
			}
		}
		j++
	}
	return 0, false
}

func scanCMakeGenExpr(line string, i int, stopQuote bool) (int, bool) {
	if !strings.HasPrefix(line[i:], "$<") {
		return 0, false
	}
	depth := 1
	for j := i + 2; j < len(line); {
		c := line[j]
		if stopQuote {
			if c == '\\' {
				if j+1 < len(line) {
					_, size := utf8.DecodeRuneInString(line[j+1:])
					j += 1 + size
					continue
				}
				return 0, false
			}
			if c == '"' {
				return 0, false
			}
		}
		if strings.HasPrefix(line[j:], "$<") {
			depth++
			j += 2
			continue
		}
		if c == '>' {
			depth--
			if depth == 0 {
				return j + 1, true
			}
		}
		j++
	}
	return 0, false
}

func emitCMakeGenExpr(out *cmakeTokenOut, line string, start, end int, stopQuote bool) {
	segStart := start
	for j := start; j < end; {
		if line[j] == '$' {
			if varEnd, ok := scanCMakeVarRef(line, j, stopQuote); ok && varEnd <= end {
				if j > segStart {
					out.add(j, editor.TokenType)
				}
				out.add(varEnd, editor.TokenVariable)
				j = varEnd
				segStart = j
				continue
			}
		}
		j++
	}
	if end > segStart {
		out.add(end, editor.TokenType)
	}
}

func scanCMakeNumber(line string, i int) (int, bool) {
	if i > 0 && !isCMakeArgDelimiter(line[i-1]) {
		return 0, false
	}
	n := len(line)
	j := i
	if line[j] == '0' && j+1 < n && (line[j+1] == 'x' || line[j+1] == 'X') {
		j += 2
		digits := 0
		for j < n && isHexDigit(line[j]) {
			j++
			digits++
		}
		if digits == 0 || (j < n && !isCMakeArgDelimiter(line[j])) {
			return 0, false
		}
		return j, true
	}
	for j < n && line[j] >= '0' && line[j] <= '9' {
		j++
	}
	for j+1 < n && line[j] == '.' && line[j+1] >= '0' && line[j+1] <= '9' {
		j++
		for j < n && line[j] >= '0' && line[j] <= '9' {
			j++
		}
	}
	if j < n && !isCMakeArgDelimiter(line[j]) {
		return 0, false
	}
	return j, true
}

func isCMakeCallAhead(line string, i int) bool {
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return i < len(line) && line[i] == '('
}

func isCMakeArgDelimiter(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '(', ')', ';', '#', '"':
		return true
	default:
		return false
	}
}

func isCMakeIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isCMakeIdentPart(b byte) bool {
	return isCMakeIdentStart(b) || (b >= '0' && b <= '9')
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
