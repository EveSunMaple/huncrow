package theme

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/mermaid"
)

// MermaidStyle maps palette p and the Mermaid font tokens to a mermaid.Style
// with CSS hex color strings (#rrggbb when opaque, #rrggbbaa otherwise).
func MermaidStyle(p *Palette) mermaid.Style {
	if p == nil {
		p = For(false)
	}
	noteFill := p.WarnSoft
	if noteFill.A < 255 && p.Chrome.A > 0 {
		noteFill = noteFill.Over(p.Chrome)
	}
	series := make([]string, len(p.Graph))
	for i := range p.Graph {
		series[i] = mermaidColorHex(p.GraphColor(i))
	}
	return mermaid.Style{
		Background:  mermaidColorHex(p.Chrome),
		Text:        mermaidColorHex(p.Text),
		TextMuted:   mermaidColorHex(p.Text2),
		NodeFill:    mermaidColorHex(p.Elev),
		NodeStroke:  mermaidColorHex(p.Line),
		Edge:        mermaidColorHex(p.Text2),
		Accent:      mermaidColorHex(p.Accent),
		GroupFill:   mermaidColorHex(p.Base),
		GroupStroke: mermaidColorHex(p.Line),
		NoteFill:    mermaidColorHex(noteFill),
		NoteStroke:  mermaidColorHex(p.Warning),
		NoteText:    mermaidColorHex(p.Text),
		Series:      series,
		OnSeries:    mermaidColorHex(p.OnAccent),
		FontFamily:  "sans-serif",
		FontSize:    float64(MermaidFontSize),
	}
}

func mermaidColorHex(c ui.Color) string {
	c = c.SRGB()
	if c.A == 255 {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}
