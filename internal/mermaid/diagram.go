package mermaid

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	mermaidlib "github.com/zkrebbekx/go-mermaid"
)

// Style 是一张图的颜色与字体，颜色使用 CSS 颜色字符串。
type Style struct {
	Background                     string // 卡片和边标签的遮挡底色，图本身保持透明
	Text, TextMuted                string
	NodeFill, NodeStroke, Edge     string
	Accent                         string
	GroupFill, GroupStroke         string
	NoteFill, NoteStroke, NoteText string
	Series                         []string
	OnSeries                       string
	FontFamily                     string
	FontSize                       float64
}

// ErrorKind 是渲染失败的类别。
type ErrorKind uint8

const (
	ErrSyntax      ErrorKind = iota + 1 // 语法错误
	ErrUnsupported                      // 不支持的图类型
	ErrTooLarge                         // 超出源码或输出限额
	ErrFailed                           // 布局、渲染失败或超时
)

// Error 描述渲染失败，Line 和 Col 从 1 起，0 表示未知。
type Error struct {
	Kind      ErrorKind
	Line, Col int
	Msg       string
}

func (e *Error) Error() string {
	if e.Line > 0 && e.Col > 0 {
		return fmt.Sprintf("line %d col %d: %s", e.Line, e.Col, e.Msg)
	}
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return e.Msg
}

const (
	maxSourceBytes = 32 << 10
	maxSourceLines = 1000
	maxSVGBytes    = 4 << 20
)

func checkSource(src string) *Error {
	if strings.TrimSpace(src) == "" {
		return &Error{Kind: ErrSyntax, Msg: "empty Mermaid source"}
	}
	if len(src) > maxSourceBytes || strings.Count(strings.TrimSuffix(src, "\n"), "\n") >= maxSourceLines {
		return &Error{Kind: ErrTooLarge, Msg: "Mermaid source exceeds 32 KiB or 1000 lines"}
	}
	return nil
}

func diagramError(err error) *Error {
	var syntax *mermaidlib.ParseError
	switch {
	case errors.As(err, &syntax):
		return &Error{Kind: ErrSyntax, Line: syntax.Line, Col: syntax.Col, Msg: syntax.Msg}
	case errors.Is(err, mermaidlib.ErrParse):
		return &Error{Kind: ErrSyntax, Msg: err.Error()}
	case errors.Is(err, mermaidlib.ErrUnsupported):
		return &Error{Kind: ErrUnsupported, Msg: err.Error()}
	default:
		return &Error{Kind: ErrFailed, Msg: err.Error()}
	}
}

func styleHash(st Style) [sha256.Size]byte {
	fields := [...]string{
		st.Background, st.Text, st.TextMuted, st.NodeFill, st.NodeStroke, st.Edge,
		st.Accent, st.GroupFill, st.GroupStroke, st.NoteFill, st.NoteStroke,
		st.NoteText, st.OnSeries, st.FontFamily,
	}
	data := binary.LittleEndian.AppendUint64(nil, math.Float64bits(st.FontSize))
	for _, field := range fields {
		data = appendHashField(data, field)
	}
	for _, color := range st.Series {
		data = appendHashField(data, color)
	}
	return sha256.Sum256(data)
}

func appendHashField(data []byte, value string) []byte {
	data = binary.AppendUvarint(data, uint64(len(value)))
	return append(data, value...)
}

func renderDiagram(src string, st Style) ([]byte, error) {
	face, size := st.FontFamily, st.FontSize
	// WithFont replaces both defaults.
	if face == "" {
		face = "sans-serif"
	}
	if size == 0 {
		size = 14
	}
	return mermaidlib.Render(src,
		mermaidlib.WithPalette(mermaidlib.Palette{
			Background: st.Background, Text: st.Text, TextMuted: st.TextMuted,
			NodeFill: st.NodeFill, NodeStroke: st.NodeStroke, Edge: st.Edge,
			Accent: st.Accent, GroupFill: st.GroupFill, GroupStroke: st.GroupStroke,
			NoteFill: st.NoteFill, NoteStroke: st.NoteStroke, NoteText: st.NoteText,
			Series: st.Series, OnSeries: st.OnSeries,
		}),
		mermaidlib.WithFont(face, size),
		mermaidlib.WithTransparentBackground())
}
