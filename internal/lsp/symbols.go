package lsp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"unicode"
)

const (
	maxSymbolDepth = 64
	maxSymbolNodes = 10000
	maxSymbolName  = 200
)

type symbolDecoder struct {
	*jsontext.Decoder
	ctx      context.Context
	path     string
	text     string
	enc      PosEncoding
	parseURI func(string) (string, error)
	nodes    []symbolNode
}

type symbolNode struct {
	DocumentSymbol
	parent    int
	flatRange bool
}

type symbolRange struct {
	Start *Position `json:"start"`
	End   *Position `json:"end"`
}

func (r *symbolRange) offsets(text string, enc PosEncoding) (Range, bool) {
	if r == nil || r.Start == nil || r.End == nil {
		return Range{}, false
	}
	return protocolRange{Start: *r.Start, End: *r.End}.offsets(text, enc), true
}

type protocolSymbol struct {
	name, detail      string
	kind              SymbolKind
	extent, selection *symbolRange
	flat              bool
	location          struct {
		URI   string       `json:"uri"`
		Range *symbolRange `json:"range"`
	}
}

func decodeDocumentSymbols(ctx context.Context, raw json.RawMessage, path, text string, enc PosEncoding) ([]DocumentSymbol, error) {
	return decodeDocumentSymbolsWith(ctx, raw, path, text, enc, uriPath)
}

func decodeDocumentSymbolsWith(ctx context.Context, raw json.RawMessage, path, text string, enc PosEncoding, parseURI func(string) (string, error)) ([]DocumentSymbol, error) {
	d := symbolDecoder{
		Decoder: jsontext.NewDecoder(bytes.NewBuffer(raw), json.DefaultOptionsV1()),
		ctx:     ctx, path: path, text: text, enc: enc, parseURI: parseURI,
	}
	if err := d.readList(1, -1); err != nil {
		return nil, err
	}
	if _, err := d.ReadToken(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("lsp: unexpected data after document symbols")
	}
	if err := d.nestFlatSymbols(); err != nil {
		return nil, err
	}
	return d.tree()
}

func (d *symbolDecoder) readList(depth, parent int) error {
	if err := d.ctx.Err(); err != nil {
		return err
	}
	if depth > maxSymbolDepth || d.PeekKind() == 'n' {
		return d.skipValue()
	}
	if err := d.expect('['); err != nil {
		return err
	}
	for d.PeekKind() != ']' {
		index := len(d.nodes)
		if index >= maxSymbolNodes {
			if err := d.skipValue(); err != nil {
				return err
			}
			continue
		}
		d.nodes = append(d.nodes, symbolNode{parent: parent})
		if err := d.readSymbol(index, depth); err != nil {
			return err
		}
	}
	return d.expect(']')
}

func (d *symbolDecoder) readSymbol(index, depth int) error {
	if err := d.expect('{'); err != nil {
		return err
	}
	var item protocolSymbol
	for d.PeekKind() != '}' {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		key, err := d.ReadToken()
		if err != nil {
			return err
		}
		keyName := key.String()
		if err := d.readField(&item, keyName, index, depth); err != nil {
			return err
		}
	}
	d.setSymbol(index, item)
	return d.expect('}')
}

func (d *symbolDecoder) readField(item *protocolSymbol, field string, index, depth int) error {
	var value any
	switch field {
	case "name":
		value = &item.name
	case "detail":
		value = &item.detail
	case "kind":
		var err error
		item.kind, err = d.readKind()
		return err
	case "range":
		value = &item.extent
	case "selectionRange":
		value = &item.selection
	case "location":
		item.flat = true
		value = &item.location
	case "children":
		return d.readList(depth+1, index)
	default:
		return d.skipValue()
	}
	return jsonv2.UnmarshalDecode(d.Decoder, value)
}

func (d *symbolDecoder) readKind() (SymbolKind, error) {
	token, err := d.ReadToken()
	if err != nil || token.Kind() == 'n' {
		return 0, err
	}
	if token.Kind() != '0' {
		return 0, fmt.Errorf("lsp: expected integer symbol kind, got %s", token.Kind())
	}
	kind, err := token.Int()
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, err
	}
	if kind < 1 || kind > maxSymbolKind {
		return 0, nil
	}
	return SymbolKind(kind), nil
}

func (d *symbolDecoder) expect(want jsontext.Kind) error {
	token, err := d.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != want {
		return fmt.Errorf("lsp: expected %s in document symbols, got %s", want, token.Kind())
	}
	return nil
}

// Skip an ignored or truncated value without allocating a copy of its subtree,
// checking cancellation even when it contains many small values.
func (d *symbolDecoder) skipValue() error {
	level := d.StackDepth()
	for {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		if _, err := d.ReadToken(); err != nil {
			return err
		}
		if d.StackDepth() <= level {
			return nil
		}
	}
}

func (d *symbolDecoder) setSymbol(index int, item protocolSymbol) {
	node := &d.nodes[index]
	name := cleanSymbolName(item.name)
	if name == "" {
		return
	}
	symbol := DocumentSymbol{Name: name, Detail: item.detail, Kind: item.kind}
	if item.flat {
		target, err := d.parseURI(item.location.URI)
		if err != nil || target != d.path {
			return
		}
		var complete bool
		symbol.Range, complete = item.location.Range.offsets(d.text, d.enc)
		symbol.Selection = symbol.Range
		node.flatRange = complete && node.parent == -1 && item.location.Range.ordered()
	} else {
		span, hasSpan := item.extent.offsets(d.text, d.enc)
		selection, hasSelection := item.selection.offsets(d.text, d.enc)
		if !hasSelection {
			selection = Range{Start: span.Start, End: span.Start}
		}
		if !hasSpan {
			span = selection
		}
		symbol.Range = Range{Start: min(span.Start, selection.Start), End: max(span.End, selection.End)}
		symbol.Selection = selection
	}
	node.DocumentSymbol = symbol
}

func (r *symbolRange) ordered() bool {
	if r.Start.Line == r.End.Line {
		return r.Start.Character <= r.End.Character
	}
	return r.Start.Line < r.End.Line
}

func cleanSymbolName(name string) string {
	var runes [maxSymbolName]rune
	size, lastText := 0, 0
	lineStart := true
	for _, r := range name {
		switch r {
		case '\n', '\r', '\v', '\f', '\u0085', '\u2028', '\u2029':
			size, lineStart = lastText, true
			continue
		}
		if unicode.IsSpace(r) {
			if !lineStart && size < len(runes) {
				runes[size] = r
				size++
			}
			continue
		}
		if lineStart && size != 0 {
			runes[size] = ' '
			size++
		}
		if size == len(runes) {
			break
		}
		runes[size] = r
		size++
		lastText, lineStart = size, false
		if size == len(runes) {
			break
		}
	}
	return string(runes[:lastText])
}

func (d *symbolDecoder) nestFlatSymbols() error {
	var order []int
	for i, node := range d.nodes {
		if node.flatRange {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(a, b int) int {
		first, second := d.nodes[a].Range, d.nodes[b].Range
		return cmp.Or(cmp.Compare(first.Start, second.Start), cmp.Compare(second.End, first.End))
	})
	for i, index := range order {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		node := &d.nodes[index]
		node.parent = flatSymbolParent(d.nodes, order[:i], node.Range)
	}
	return nil
}

// The last strict container in range order starts latest. It is unambiguous
// only when it also ends earliest and occurs once among the containers.
// ponytail: the scan is quadratic with at most maxSymbolNodes entries.
func flatSymbolParent(nodes []symbolNode, preceding []int, span Range) int {
	parent := -1
	for _, index := range slices.Backward(preceding) {
		outer := nodes[index].Range
		if outer.End < span.End || outer == span {
			continue
		}
		if parent == -1 {
			parent = index
			continue
		}
		if outer.End < nodes[parent].Range.End || outer == nodes[parent].Range {
			return -1
		}
	}
	return parent
}

func (d *symbolDecoder) tree() ([]DocumentSymbol, error) {
	var roots []int
	children := make([][]int, len(d.nodes))
	for i := range d.nodes {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		node := &d.nodes[i]
		if node.parent >= 0 && d.nodes[node.parent].Name == "" {
			node.parent = d.nodes[node.parent].parent
		}
		if node.Name == "" {
			continue
		}
		if node.parent == -1 {
			roots = append(roots, i)
		} else {
			children[node.parent] = append(children[node.parent], i)
		}
	}
	return d.buildTree(roots, children, 1)
}

func (d *symbolDecoder) buildTree(indices []int, children [][]int, depth int) ([]DocumentSymbol, error) {
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	if len(indices) == 0 || depth > maxSymbolDepth {
		return nil, nil
	}
	symbols := make([]DocumentSymbol, len(indices))
	for i, index := range indices {
		symbol := d.nodes[index].DocumentSymbol
		var err error
		symbol.Children, err = d.buildTree(children[index], children, depth+1)
		if err != nil {
			return nil, err
		}
		symbols[i] = symbol
	}
	slices.SortStableFunc(symbols, func(a, b DocumentSymbol) int {
		return cmp.Compare(a.Selection.Start, b.Selection.Start)
	})
	return symbols, nil
}
