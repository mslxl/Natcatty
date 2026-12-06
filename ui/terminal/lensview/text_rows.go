package lensview

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/ui/terminal/seltext"
	"github.com/mslxl/natcatty/ui/terminal/surface"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// strongWeight is the weight a table header's text takes, as the Markdown
// view's own header cells set it.
const strongWeight = 600

// TextRows registers a projection's own text nodes as rows of the Pane's one
// transcript selection, in the order the view draws them. A Markdown block's
// text — a paragraph, a heading, a paragraph of a quote, a list item or a
// footnote definition, a table cell, or a fenced code block — is one row: Col
// is a rune offset in its seltext model, the element paints the selection
// behind its glyphs, and Copy reads the source between the two offsets. Owner
// is the block whose projection the rows belong to.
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

// nativeText draws a lens view's own text node as one row of the Pane's
// transcript selection: a drag selects the runes the element draws, the
// selection is painted as span backgrounds before the glyphs, and Copy returns
// the text the node shows. A lens node carries no Markdown source, so there is
// no mapping to keep: the model is the rendered text itself.
//
// font is the font the element draws in and the hit test shapes it in: the
// caller passes the one the element really has rather than leaving it to
// inheritance, so a pointer names the rune the view drew. width is the room a
// node the view cuts short has on one line (a table cell, a key of a
// key-value pair, a tree row): the run is cut to it with the ellipsis MyGo
// appends, so the model holds exactly what is shown. Zero leaves the run
// whole.
//
// It returns the plain element when the view has no selection sink, when the
// run holds a link (which keeps its click target), or when it has no text.
func (rs *renderState) nativeText(c *ui.Context, spans []lens.Span, font ui.Font, width float32) ui.Element {
	tr := rs.rows()
	if tr == nil || hasLink(spans) || plain(spans) == "" {
		return applyFont(text(c, spans), font)
	}
	us := make([]ui.Span, 0, len(spans))
	for _, s := range spans {
		us = append(us, span(c, s))
	}
	dir := c.Direction()
	if width > 0 {
		us = fitLine(c, us, font, dir, width)
	}
	shown := spanText(us)
	key := tr.key()
	painted := us
	if from, to, ok := tr.Selection.NativeRange(key); ok {
		color := tr.Color
		if color.A == 0 {
			color = c.Theme().Selection
		}
		painted = seltext.Paint(us, from, to+1, color)
	}
	el := applyFont(ui.RichText(c, painted...), font)
	tr.Selection.AddNative(key, transcript.NativeText{
		Model: seltext.Plain(shown), Spans: painted, Font: font, Dir: dir,
	}, el)
	return el.Draw(func(_ *ui.Painter, r ui.Rect) { tr.Selection.SetNativeRect(key, r) })
}

// nativeString is nativeText for a label that is one plain string.
func (rs *renderState) nativeString(c *ui.Context, s string, font ui.Font, width float32) ui.Element {
	return rs.nativeText(c, []lens.Span{{Text: s}}, font, width)
}

// rows is the view's text-row sink, or nil when the caller asked for no
// selection.
func (rs *renderState) rows() *TextRows {
	if rs == nil || rs.bands == nil {
		return nil
	}
	return rs.bands.Text
}

// applyFont dresses el in the font its row's hit test shapes it in.
func applyFont(el ui.Element, font ui.Font) ui.Element {
	if font.Family != "" {
		el = el.Font(font.Family)
	}
	if font.Size > 0 {
		el = el.FontSize(font.Size)
	}
	if font.Weight > 0 {
		el = el.FontWeight(font.Weight)
	}
	if font.Italic {
		el = el.Italic()
	}
	if font.Features != "" {
		el = el.FontFeatures(font.Features)
	}
	return el
}

// hasLink reports whether any span of a run is a link: a link keeps its own
// click target, so the run stays a plain element and is not a text row.
func hasLink(spans []lens.Span) bool {
	for _, s := range spans {
		if s.Href != "" {
			return true
		}
	}
	return false
}

// paragraph draws block i of d as a RichText whose spans carry the selection
// as their background, and registers it as a row. It reports false when the
// block has no text to select, or when seltext cannot draw it as MyGo does
// (see seltext.Faithful), so MyGo's renderer keeps the block and its canonical
// bands. A paragraph inside a footnote definition takes the body style too:
// its source slice starts after the definition's [^label]: marker, and MyGo's
// smaller footnote base is not applied, as at HEAD.
func (t *TextRows) paragraph(c *ui.Context, d *parser.Document, i int, md *markdown.Theme) bool {
	if t == nil || t.Selection == nil || !seltext.Faithful(d, i) {
		return false
	}
	style := textBlockStyle{font: blockTextFont(c, md), strongColor: true}
	if color, set := quoteTextColor(d, i, md); set {
		style.color = color
		style.strongColor = false
	}
	_, ok := t.text(c, d, i, md, style)
	return ok
}

// heading draws heading i of d as a RichText whose spans carry the heading's
// own size, weight and colour, and registers it as a row. It reports false
// when the heading is not faithful, so MyGo draws it as before. The size is on
// the spans, as MyGo puts it, so the element keeps the body's line height:
// only the glyphs grow, and the line box grows with their ascent as MyGo's
// does.
func (t *TextRows) heading(c *ui.Context, d *parser.Document, i int, md *markdown.Theme) bool {
	if t == nil || t.Selection == nil || !seltext.Faithful(d, i) {
		return false
	}
	b := d.Block(i)
	font := blockTextFont(c, md)
	size, weight := font.Size, 0
	color := c.Theme().Text
	rule := false
	if md != nil && b.Level >= 1 && b.Level <= len(md.Headings) {
		h := md.Headings[b.Level-1]
		if md.FontSize > 0 && h.Size > 0 {
			size = md.FontSize * h.Size
		}
		weight = h.Weight
		if h.Color.A > 0 {
			color = h.Color
		}
		rule = h.Rule
	}
	el, ok := t.text(c, d, i, md, textBlockStyle{
		font: font, textSize: size, textWeight: weight,
		color: color, strongColor: color.A == 0,
	})
	if !ok {
		return false
	}
	el = el.Role(ui.RoleHeading).Level(b.Level)
	if rule && md != nil {
		el = el.BorderWidth(0, 0, 1, 0).BorderColor(md.Rule).Padding(0, 0, md.FontSize*0.3, 0)
	}
	return true
}

// tableCell draws table cell i through the native row path, or reports false
// so the caller keeps the cell's own span drawing (a link, an image and the
// rest of what seltext leaves to the view). A header cell takes the small,
// strong, muted look the Markdown table gives it. Code in a cell keeps the
// table's own tint and the cell's size, not the Markdown view's code theme.
func (t *TextRows) tableCell(c *ui.Context, d *parser.Document, i int, md *markdown.Theme, s style, header bool) (ui.Element, bool) {
	if t == nil || t.Selection == nil {
		return ui.Element{}, false
	}
	font := blockTextFont(c, md)
	style := textBlockStyle{font: font, strongColor: !header, table: true, surface: c.Theme().Surface}
	if header {
		font.Size = s.SmallSize
		font.Weight = strongWeight
		style.font = font
		style.color = c.Theme().TextMuted
	}
	return t.text(c, d, i, md, style)
}

// textBlockStyle is how a block's text looks beyond its inline runs: the font
// the element and the hit test shape it in, the size and weight its glyphs
// take when a run names none (zero inherits the element's), the colour it
// inherits when set, whether strong text may take the theme's strong colour,
// and whether the block is a table cell, which draws code the table's way.
type textBlockStyle struct {
	font        ui.Font
	textSize    float32
	textWeight  int
	color       ui.Color
	strongColor bool
	table       bool
	surface     ui.Color
}

// fallback records the element a table drew itself for a cell it could not
// draw as native text, so the canonical band of the cell's row stays for a
// press on it.
func (t *TextRows) fallback(e ui.Element) {
	if t != nil && t.Selection != nil {
		t.Selection.AddFallback(e)
	}
}

// codeBlock draws a fenced code block as native text: its code, without the
// fences, is one text node whose runes map to the block's own text, so a drag
// selects the code and Copy returns it. The editor's tokens keep the colours
// the Markdown view gives them, and the selection is a span background before
// the glyphs. The block's chrome — the language head and the copy button — is
// MyGo's. It reports false when the block has no code to select or no theme to
// highlight it, so MyGo draws the block and its canonical rows as before.
func (t *TextRows) codeBlock(c *ui.Context, b *markdown.CodeBlockView, md *markdown.Theme) bool {
	if t == nil || t.Selection == nil || b == nil || md == nil {
		return false
	}
	code := strings.TrimSuffix(b.Code(), "\n")
	if code == "" {
		return false
	}
	m := seltext.Plain(code)
	key := t.key()
	color := t.Color
	if color.A == 0 {
		color = c.Theme().Selection
	}
	spans := codeSpans(code, b.Language, md, c.Theme())
	start, end := 0, 0 // an empty selection leaves the spans whole
	if from, to, ok := t.Selection.NativeRange(key); ok {
		start, end = from, to+1
	}
	spans = seltext.Paint(spans, start, end, color)
	font := ui.Font{
		Family:     md.CodeFont,
		Size:       md.FontSize * md.CodeSize,
		LineHeight: md.CodeLineHeight,
	}
	box := ui.Column(c).Direction(ui.LeftToRight).
		Background(md.CodeBlockBackground).Border(1, md.CodeBlockBorder).
		Radius(md.CodeBlockRadius).AlignSelf(ui.Stretch).Clip()
	box.Role(ui.RoleGroup).Label(codeBlockLabel(b.Language))
	box.Children(func() {
		head := ui.Row(c).AlignItems(ui.Center).Padding(
			md.FontSize*0.35, md.FontSize*0.4, 0, md.FontSize*md.CodeBlockPadding)
		head.Children(func() {
			ui.Text(c, b.Language).FontSize(md.FontSize * 0.8).
				TextColor(md.Muted).Unselectable()
			ui.Spacer(c)
			b.CopyButton(c)
		})
		pad := md.FontSize * md.CodeBlockPadding
		ui.Column(c).Direction(ui.LeftToRight).AlignSelf(ui.Stretch).
			Font(md.CodeFont).FontSize(md.FontSize * md.CodeSize).LineHeight(md.CodeLineHeight).
			Children(func() {
				ui.Column(c).Padding(md.FontSize*0.25, pad, pad, pad).Children(func() {
					el := ui.RichText(c, spans...)
					t.Selection.AddNative(key, transcript.NativeText{
						Model: m, Spans: spans, Font: font, Dir: ui.LeftToRight,
					}, el)
					el.Draw(func(p *ui.Painter, r ui.Rect) { t.Selection.SetNativeRect(key, r) })
				})
			})
	})
	t.Selection.AddCovered(box)
	return true
}

// codeBlockLabel is the accessible name MyGo gives a code block.
func codeBlockLabel(lang string) string {
	if lang == "" {
		return "Code"
	}
	return "Code, " + lang
}

// codeSpans highlights code the way the Markdown view does: the block's
// language tokenizer colours each token from the Markdown theme's code theme,
// and the text between tokens takes the theme's code text colour. The spans
// hold the code text exactly, so their runes line up with a seltext model of
// the same text.
func codeSpans(code, lang string, md *markdown.Theme, th *ui.Theme) []ui.Span {
	ct := md.CodeColors
	if ct == nil {
		ct = editor.DefaultTheme(th)
	}
	var tok editor.Tokenizer
	if lang != "" {
		if l := editor.LanguageNamed(lang); l != nil {
			tok = l.Tokenizer
		}
	}
	lines := strings.Split(code, "\n")
	spans := make([]ui.Span, 0, len(lines)*4)
	state := uint64(0)
	for k, line := range lines {
		if k > 0 {
			spans = append(spans, ui.Span{Text: "\n"})
		}
		if tok == nil {
			if line != "" {
				spans = append(spans, ui.Span{Text: line, Color: ct.Text})
			}
			continue
		}
		toks, next := tok.Tokenize(line, state, nil)
		state = next
		start := 0
		for _, tk := range toks {
			end := min(tk.End, len(line))
			if end > start {
				sp := ui.Span{Text: line[start:end], Color: ct.TokenColor(tk.Kind)}
				if style := ct.Tokens[tk.Kind]; style.Bold {
					sp.Weight = 600
				} else if style.Italic {
					sp.Italic = true
				}
				spans = append(spans, sp)
			}
			start = max(start, end)
		}
		if start < len(line) {
			spans = append(spans, ui.Span{Text: line[start:], Color: ct.Text})
		}
	}
	if len(spans) == 0 {
		spans = append(spans, ui.Span{Text: " "})
	}
	return spans
}

// text renders block i as a RichText whose spans carry the selection as their
// background, registers it as a native row, and returns the element. It
// reports false when the block has no text to select, or when seltext cannot
// draw it as MyGo does (see seltext.Faithful).
func (t *TextRows) text(c *ui.Context, d *parser.Document, i int, md *markdown.Theme, style textBlockStyle) (ui.Element, bool) {
	if t == nil || t.Selection == nil || !seltext.Faithful(d, i) {
		return ui.Element{}, false
	}
	m := seltext.FromMarkdown(d, i)
	if m == nil || len(m.Runes) == 0 {
		return ui.Element{}, false
	}
	key := t.key()
	color := t.Color
	if color.A == 0 {
		color = c.Theme().Selection
	}
	// Render reads the code tint when it builds a code run's background.
	if style.table && style.surface.A > 0 {
		seltext.CodeBackground = style.surface
	} else if md != nil {
		seltext.CodeBackground = md.CodeBackground
	}
	start, end := 0, 0 // an empty selection leaves the runs whole
	if from, to, ok := t.Selection.NativeRange(key); ok {
		start, end = from, to+1
	}
	spans := blockSpans(seltext.Render(m, start, end, color), md, style)
	el := ui.RichText(c, spans...)
	if style.font.Size > 0 {
		el = el.FontSize(style.font.Size)
	}
	if style.font.Weight > 0 {
		el = el.FontWeight(style.font.Weight)
	}
	if style.color.A > 0 {
		el = el.TextColor(style.color)
	}
	t.Selection.AddNative(key, transcript.NativeText{Model: m, Spans: spans, Font: style.font, Dir: c.Direction()}, el)
	el = el.Draw(func(p *ui.Painter, r ui.Rect) { t.Selection.SetNativeRect(key, r) })
	return el, true
}

// blockSpans gives a rendered block the size, weight and code and strong
// styles its view sets beyond seltext's runs. A heading puts its size and
// weight on the spans, as MyGo does, so its element keeps the body's line
// height. Code within a heading is sized from the heading, as MyGo sizes it,
// and strong text takes the theme's strong colour only where the block has no
// colour of its own, as MyGo leaves it. Code in a table cell is drawn as the
// table draws it: the cell's size on the surface tint, not the Markdown view's
// code theme.
func blockSpans(spans []ui.Span, md *markdown.Theme, style textBlockStyle) []ui.Span {
	size := style.textSize
	if size <= 0 {
		size = style.font.Size
	}
	if size <= 0 && md != nil {
		size = md.FontSize
	}
	for i := range spans {
		sp := &spans[i]
		// Strong is seltext's own weight; the view may weigh it otherwise.
		// It is taken before the block's text weight, which a heading may
		// share with strong text.
		if sp.Weight == seltext.StrongWeight {
			if md != nil && md.StrongWeight > 0 {
				sp.Weight = md.StrongWeight
			}
			if md != nil && style.strongColor && sp.Color.A == 0 && md.Strong.A > 0 && md.Strong != md.Text {
				sp.Color = md.Strong
			}
		}
		if style.textSize > 0 && sp.Size == 0 {
			sp.Size = style.textSize
		}
		if style.textWeight > 0 && sp.Weight == 0 {
			sp.Weight = style.textWeight
		}
		if sp.Font == seltext.CodeFont {
			if style.table {
				sp.Font = monoFamily()
				sp.Size = 0 // the cell's size, as the table draws code
				sp.Background = style.surface
				sp.Radius = seltext.CodeRadius
				continue
			}
			if md == nil {
				continue
			}
			if size > 0 && md.CodeSize > 0 {
				sp.Size = size * md.CodeSize
				sp.Radius = max(seltext.CodeRadius, sp.Size/4)
			}
			if sp.Color.A == 0 && md.Code.A > 0 {
				sp.Color = md.Code
			}
			if style.color.A > 0 {
				// MyGo colours a code span with the block's own colour where
				// the block has one, as a heading's last level does.
				sp.Color = style.color
			}
			continue
		}
	}
	return spans
}

// quoteTextColor returns the colour a block inherits from the quote around
// it, or false. A quote that is an alert keeps the body style, as its title
// carries the alert's colour.
func quoteTextColor(d *parser.Document, i int, md *markdown.Theme) (ui.Color, bool) {
	if md == nil {
		return ui.Color{}, false
	}
	for p := d.Block(i).Parent; p > 0; p = d.Block(p).Parent {
		b := d.Block(p)
		if b.Kind == parser.Quote && b.Alert == parser.NoAlert {
			return md.QuoteText, true
		}
	}
	return ui.Color{}, false
}

// blockTextFont is the font a Markdown block inherits from its view: the
// Markdown theme's family when it names one, else the terminal's own, and the
// theme's body size and line height.
func blockTextFont(c *ui.Context, md *markdown.Theme) ui.Font {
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
	return ui.Font{Family: family, Size: size, LineHeight: line}
}
