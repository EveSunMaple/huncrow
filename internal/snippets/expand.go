package snippets

import (
	"crypto/rand"
	"strconv"
	"strings"
	"time"
)

type expansion struct {
	vars       Vars
	parts      []snippetPart
	used       map[int]bool
	defaults   map[int]int    // first declaration of each numbered default
	topDefault map[int]bool   // a declaration has its own tab stop in the output
	direct     map[int]string // defaults flattened without following other references
	resolved   map[int]string // each variable occurrence is evaluated once
	emitted    map[int]bool
	unknown    map[string]int
	next       int
}

// Expand converts VS Code snippet syntax to MyGo's numbered tab-stop subset.
func Expand(body string, v Vars) string {
	if v.Now.IsZero() {
		v.Now = time.Now()
	}
	if v.Rand == nil {
		v.Rand = rand.Reader
	}
	e := expansion{
		vars: v, parts: parseSnippet(body).parts, next: 1,
		used: map[int]bool{}, defaults: map[int]int{}, topDefault: map[int]bool{},
		direct: map[int]string{}, resolved: map[int]string{}, emitted: map[int]bool{}, unknown: map[string]int{},
	}
	e.recordNumbers()
	return normalizeText(e.render())
}

var lineBreaksToLF = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizeText(value string) string {
	return strings.ToValidUTF8(lineBreaksToLF.Replace(value), "\uFFFD")
}

func (e *expansion) recordNumbers() {
	nestedEnd := 0
	for i, part := range e.parts {
		top := i >= nestedEnd
		if top && part.kind == partDefault {
			nestedEnd = part.end
		}
		if part.kind == partText || part.name != "" {
			continue
		}
		e.used[part.id] = true
		if part.kind == partDefault || part.kind == partChoice {
			if _, exists := e.defaults[part.id]; !exists {
				e.defaults[part.id] = i
			}
			if top {
				e.topDefault[part.id] = true
			}
		}
	}
}

func (e *expansion) render() string {
	var out snippetOutput
	for i := 0; i < len(e.parts); {
		part := e.parts[i]
		switch {
		case part.kind == partText:
			out.text(part.text)
		case part.name == "":
			e.writeNumber(&out, part)
		default:
			value, known := e.variable(i)
			if !known {
				e.writeUnknown(&out, part.name)
			} else if value == "" && part.kind == partDefault {
				out.text(e.plainText(i+1, part.end, -1))
			} else {
				out.text(value)
			}
		}
		if part.kind == partDefault {
			i = part.end
		} else {
			i++
		}
	}
	out.flush(false)
	return out.result.String()
}

func (e *expansion) writeNumber(out *snippetOutput, part snippetPart) {
	index, hasDefault := e.defaults[part.id]
	declaration := part.kind == partDefault || part.kind == partChoice
	if hasDefault && !e.emitted[part.id] && part.kind != partTransform && (declaration || !e.topDefault[part.id]) {
		value := e.parts[index].text
		if e.parts[index].kind == partDefault {
			value = e.plainText(index+1, e.parts[index].end, part.id)
		}
		e.emitted[part.id] = true
		out.placeholder(part.id, value)
		return
	}
	out.stop(part.id)
}

func (e *expansion) variable(index int) (string, bool) {
	if value, resolved := e.resolved[index]; resolved {
		return value, true
	}
	part := e.parts[index]
	resolve, known := variableValue[part.name]
	if !known {
		return part.name, false
	}
	value := resolve(e.vars)
	if part.transform != nil {
		value = part.transform.apply(normalizeText(value))
	}
	e.resolved[index] = value
	return value, true
}

func (e *expansion) writeUnknown(out *snippetOutput, name string) {
	if id, ok := e.unknown[name]; ok {
		out.stop(id)
		return
	}
	for e.next < 1<<31-1 && e.used[e.next] {
		e.next++
	}
	if e.used[e.next] {
		out.text(name) // Every representable positive tab stop is occupied.
		return
	}
	e.used[e.next] = true
	e.unknown[name] = e.next
	out.placeholder(e.next, name)
}

type plainFrame struct {
	id          int
	next        int
	end         int
	outputStart int
	direct      bool // true inside a copied default to avoid recursive expansion
	remember    bool // cache the root of a copied default
}

// plainText flattens a default without emitting tab stops. Bare numbered
// references can reuse a declaration's direct text without following chains
// of references, which could amplify a short snippet exponentially.
func (e *expansion) plainText(start, end, id int) string {
	stack := []plainFrame{{id: id, next: start, end: end}}
	active := map[int]bool{id: true}
	var text []byte
	for len(stack) > 0 {
		i := len(stack) - 1
		frame := &stack[i]
		if frame.next == frame.end {
			if frame.remember {
				e.direct[frame.id] = string(text[frame.outputStart:])
			}
			if !frame.direct {
				delete(active, frame.id)
			}
			stack = stack[:i]
			continue
		}
		index := frame.next
		part := e.parts[index]
		frame.next++
		switch {
		case part.kind == partText:
			text = append(text, part.text...)
		case part.name != "":
			value, _ := e.variable(index)
			if value != "" || part.kind != partDefault {
				text = append(text, value...)
				if part.kind == partDefault {
					frame.next = part.end
				}
			}
		default:
			if part.kind == partDefault {
				frame.next = part.end
			}
			if frame.direct || !active[part.id] {
				value, next := e.plainReference(part.id, index, frame.direct)
				text = append(text, value...)
				if next.end == 0 {
					continue
				}
				if !next.direct {
					active[part.id] = true
				}
				next.outputStart = len(text)
				stack = append(stack, next)
			}
		}
	}
	return string(text)
}

func (e *expansion) plainReference(id, index int, direct bool) (string, plainFrame) {
	definition, ok := e.defaults[id]
	if !ok || direct && definition != index {
		return "", plainFrame{}
	}
	part := e.parts[definition]
	if part.kind == partChoice {
		return part.text, plainFrame{}
	}
	copying := definition != index
	if value, ok := e.direct[id]; copying && ok {
		return value, plainFrame{}
	}
	return "", plainFrame{
		id: id, next: definition + 1, end: part.end,
		direct: direct || copying, remember: copying,
	}
}

var escapeText = strings.NewReplacer(`\`, `\\`, `$`, `\$`, `}`, `\}`)

type snippetOutput struct {
	result  strings.Builder
	pending string // a bare stop needs braces when followed by a literal digit
}

func (out *snippetOutput) flush(braced bool) {
	if out.pending == "" {
		return
	}
	out.result.WriteByte('$')
	if braced {
		out.result.WriteByte('{')
	}
	out.result.WriteString(out.pending)
	if braced {
		out.result.WriteByte('}')
	}
	out.pending = ""
}

func (out *snippetOutput) text(value string) {
	if value != "" {
		out.flush(digit(value[0]))
		escapeText.WriteString(&out.result, value)
	}
}

func (out *snippetOutput) stop(id int) {
	out.flush(false)
	out.pending = strconv.Itoa(id)
}

func (out *snippetOutput) placeholder(id int, value string) {
	out.flush(false)
	out.result.WriteString("${")
	out.result.WriteString(strconv.Itoa(id))
	out.result.WriteByte(':')
	escapeText.WriteString(&out.result, value)
	out.result.WriteByte('}')
}

// Reindent prefixes nonempty lines after the first with lineIndent and
// converts those lines' leading tabs to size spaces when useTabs is false.
func Reindent(body, lineIndent string, useTabs bool, size int) string {
	lines := strings.Split(body, "\n")
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			continue
		}
		if !useTabs {
			text := strings.TrimLeft(line, "\t")
			line = strings.Repeat(" ", (len(line)-len(text))*max(size, 0)) + text
		}
		lines[i] = lineIndent + line
	}
	return strings.Join(lines, "\n")
}
