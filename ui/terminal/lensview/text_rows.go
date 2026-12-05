package lensview

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/mslxl/natcatty/ui/terminal/seltext"
	"github.com/mslxl/natcatty/ui/terminal/surface"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// TextRows registers a projection's own text nodes as rows of the Pane's one
// transcript selection, in the order the view draws them. A Markdown paragraph
// is one row: Col is a rune offset in its seltext model, the element paints
// the selection behind its glyphs, and Copy reads the visible runes between
// the two offsets. Owner is the block whose projection the rows belong to.
type TextRows struct {
	Selection *transcript.Selection
	Owner     int
	Color     ui.Color // zero takes the window theme's selection colour
	next      int
}

// key names the next text node in document order.
func (t *TextRows) key() transcript.Key {
	k := transcript.Key{Kind: transcript.Native, Owner: t.Owner, Index: t.next}
	t.next++
	return k
}

// paragraph draws block i of d as a RichText whose spans carry the selection
// as their background, and registers it as a row. It reports false when the
// block has no text to select, or when seltext cannot draw it as MyGo does
// (see seltext.Faithful), so MyGo's renderer keeps the block and its canonical
// bands.
func (t *TextRows) paragraph(c *ui.Context, d *parser.Document, i int, md *markdown.Theme) bool {
	if t == nil || t.Selection == nil || !seltext.Faithful(d, i) {
		return false
	}
	m := seltext.FromMarkdown(d, i)
	if m == nil || len(m.Runes) == 0 {
		return false
	}
	key := t.key()
	color := t.Color
	if color.A == 0 {
		color = c.Theme().Selection
	}
	// Render reads the code tint when it builds a code run's background.
	if md != nil {
		seltext.CodeBackground = md.CodeBackground
	}
	start, end := 0, 0 // an empty selection leaves the runs whole
	if from, to, ok := t.Selection.NativeRange(key); ok {
		start, end = from, to+1
	}
	spans := paragraphSpans(seltext.Render(m, start, end, color), md)
	font, dir := paragraphTextStyle(c, md)
	el := ui.RichText(c, spans...)
	t.Selection.AddNative(key, transcript.NativeText{Model: m, Spans: spans, Font: font, Dir: dir}, el)
	el.Draw(func(p *ui.Painter, r ui.Rect) { t.Selection.SetNativeRect(key, r) })
	return true
}

// paragraphSpans gives a rendered paragraph the Markdown theme's code and
// strong styles, which seltext leaves to the view.
func paragraphSpans(spans []ui.Span, md *markdown.Theme) []ui.Span {
	if md == nil {
		return spans
	}
	for i := range spans {
		sp := &spans[i]
		if sp.Font == seltext.CodeFont {
			if md.FontSize > 0 && md.CodeSize > 0 {
				sp.Size = md.FontSize * md.CodeSize
				sp.Radius = max(seltext.CodeRadius, sp.Size/4)
			}
			if sp.Color.A == 0 && md.Code.A > 0 {
				sp.Color = md.Code
			}
			continue
		}
		if sp.Weight == seltext.StrongWeight {
			if md.StrongWeight > 0 {
				sp.Weight = md.StrongWeight
			}
			if sp.Color.A == 0 && md.Strong.A > 0 && md.Strong != md.Text {
				sp.Color = md.Strong
			}
		}
	}
	return spans
}

// paragraphTextStyle is the font and direction a Markdown paragraph inherits
// from its view: the Markdown theme's family when it names one, else the
// terminal's own, and the theme's body size and line height.
func paragraphTextStyle(c *ui.Context, md *markdown.Theme) (ui.Font, ui.Direction) {
	family, size, line := "", float32(0), float32(0)
	if md != nil {
		family, size, line = md.Font, md.FontSize, md.LineHeight
	}
	if family == "" {
		if configured, _ := surface.TerminalFont(); configured != "" {
			family = configured
		} else {
			family = "monospace"
		}
	}
	if size <= 0 {
		size = c.Theme().FontSize
	}
	if size <= 0 {
		size = 13
	}
	if line <= 0 {
		line = 1.5
	}
	return ui.Font{Family: family, Size: size, LineHeight: line}, c.Direction()
}
