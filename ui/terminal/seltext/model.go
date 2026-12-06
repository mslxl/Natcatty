// Package seltext builds a Markdown block's text as it renders, keeps where
// each rune came from in the source, and paints a selection inside the text
// itself: Render splits the spans at the selection's ends and gives the
// selected pieces a background, which MyGo paints before the glyphs. A
// selection therefore sits behind the text, never over it, and no overlay is
// added to the view.
//
// Rendered text is not the source: an emphasis's markers, a code span's
// backticks, an escape and an entity take source bytes but paint no glyphs.
// Marks record that mapping, and SourceAt answers what a selection needs — the
// source offset of a rune from its start or from its end — so a selection
// copies the source between its two offsets, markers and escapes included.
package seltext

import (
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// StrongWeight is the weight of strong text, as ui.Bold uses.
const StrongWeight = 700

// Mark maps rendered runes to the source: the runes from Rune up to the next
// mark's Rune are the bytes [Src, End), which are exactly those runes when
// Exact, or a written form of them otherwise, as an escape or an entity. A
// mark that is not Exact covers its written form as a whole; SourceAt returns
// its End for a rune inside it.
type Mark struct {
	Rune  int
	Src   int
	End   int
	Exact bool
}

// Style is what a run of text needs beyond its text and colour, which the
// element showing it decides: strong text weighs more, emphasis is italic, and
// code is in the monospaced face on a background.
type Style struct {
	Weight int
	Italic bool
	Code   bool
}

// Run is a style over the rendered runes [From, To).
type Run struct {
	From, To int
	Style
}

// Model is a block's rendered text, the source it came from, and how the two
// line up.
type Model struct {
	// Runes is the block's text as it renders: a soft line break is the space
	// the view shows, a hard break is "\n", code is its text, and escapes and
	// entities are resolved.
	Runes []rune
	// Marks maps runs of Runes back to the source, in order.
	Marks []Mark
	// Runs is the text in styled runs, which Render turns into spans.
	Runs []Run

	// src is the document's source, which Src and End index.
	src string
	// prefix is where a selection starting at rune 0 begins: the block's own
	// start, or the marker of a list item whose first block this is.
	prefix int
	// suffix is where a selection ending after the last rune ends: the end of
	// the block's last inline, its closing markers included.
	suffix int
}

// Faithful reports whether block i is a paragraph, a heading or a table cell
// whose rendering seltext reproduces as the Markdown view draws it. A link, an
// image, inline HTML and a strikethrough each need something the view's own
// renderer adds — an accent-coloured link with a click target, an image
// placeholder, the tag's formatting, the strike rule — a formula is drawn in
// the view's code face, a footnote reference is drawn as its number, and a
// soft line break would copy the space the view shows where MyGo's canonical
// band copies the source's line ending. A block with any of them is left to
// MyGo, which renders it exactly as it did before native text selected by
// rune.
func Faithful(d *parser.Document, i int) bool {
	if d == nil || i < 0 || i >= d.Len() {
		return false
	}
	switch d.Block(i).Kind {
	case parser.Paragraph, parser.Heading, parser.TableCell:
	default:
		return false
	}
	for _, n := range d.Inlines(i) {
		switch n.Kind {
		case parser.Link, parser.Image, parser.HTML, parser.Strikethrough, parser.SoftBreak,
			parser.Math, parser.FootnoteRef:
			return false
		}
	}
	return true
}

// Plain builds the model of text that is its own source, as a code block's
// lines are: every rune maps to the same byte, the whole text is one exact
// mark, and the text is one unstyled run. A selection over it copies the code
// itself, with no Markdown syntax the view would not show.
func Plain(text string) *Model {
	m := &Model{src: text, suffix: len(text)}
	if text == "" {
		return m
	}
	m.Runes = []rune(text)
	m.Marks = []Mark{{Rune: 0, Src: 0, End: len(text), Exact: true}}
	m.Runs = []Run{{From: 0, To: len(m.Runes)}}
	return m
}

// FromMarkdown builds the model of block i of d. Block i may be a paragraph, a
// heading or a table cell; for another block, as the root, a list, a quote or
// a table, the first block of its subtree that holds inline text is used, in
// document order. It returns nil when the block holds none, as a code fence or
// a rule does.
//
// A selection that starts at the block's text takes the block's syntax: a
// heading's #s are in its start, and a list item's marker is in the start of
// the first block of the item (Tern copies a list item's text with its
// marker).
func FromMarkdown(d *parser.Document, i int) *Model {
	if d == nil || i < 0 || i >= d.Len() {
		return nil
	}
	j := inlineBlock(d, i)
	if j < 0 {
		return nil
	}
	m := &Model{src: d.Source(), prefix: blockPrefix(d, j), suffix: blockEnd(d, j)}
	b := &builder{d: d, block: j, m: m}
	b.inlines(0, len(d.Inlines(j)), Style{})
	return m
}

// inlineBlock returns i when its block holds inline text, or the first block
// of its subtree that does in document order, or -1. Blocks are flat and in
// document order, so every index between i and its Next is a descendant.
func inlineBlock(d *parser.Document, i int) int {
	switch d.Block(i).Kind {
	case parser.Paragraph, parser.Heading, parser.TableCell:
		return i
	}
	for j := i + 1; j < d.Block(i).Next; j++ {
		switch d.Block(j).Kind {
		case parser.Paragraph, parser.Heading, parser.TableCell:
			return j
		}
	}
	return -1
}

// blockPrefix returns where a selection that starts at block i's first rune
// begins in the source. It is the block's own start, which holds a heading's
// #s, and the start of a list item whose first block leads to i, which holds
// the item's marker. Only the first chain of children counts: a second
// paragraph of an item starts after the marker.
func blockPrefix(d *parser.Document, i int) int {
	start := d.Block(i).Start
	for child := i; ; {
		parent := d.Block(child).Parent
		if parent <= 0 {
			break
		}
		if child == parent+1 && d.Block(parent).Kind == parser.Item {
			start = min(start, d.Block(parent).Start)
		}
		child = parent
	}
	return start
}

// blockEnd returns the source end of block i's text: the end of its last
// inline, closing markers included. The block's own end is not used because it
// also holds the trailing spaces that paint no glyphs.
func blockEnd(d *parser.Document, i int) int {
	in := d.Inlines(i)
	if len(in) == 0 {
		return d.Block(i).End
	}
	last := in[0]
	for k := 0; k < len(in); k = in[k].Next {
		last = in[k]
	}
	return last.End
}

// SourceAt returns the source offset of rendered rune r. For the end of a
// selection (end) it is the offset after the text before r, so that what
// follows — an emphasis's opening marker, a code span's backtick — stays out.
// r is clamped to the model's runes: its start is the block's syntax and its
// end is the end of the block's last inline, so a selection of the whole line
// keeps the markers that open and close it.
func (m *Model) SourceAt(r int, end bool) int {
	if m == nil {
		return 0
	}
	if r <= 0 {
		return m.prefix
	}
	if r >= len(m.Runes) {
		return m.suffix
	}
	lo, hi := 0, len(m.Marks)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if m.Marks[mid].Rune <= r {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	k := max(lo-1, 0)
	mk := m.Marks[k]
	if r <= mk.Rune {
		if end && k > 0 {
			return m.Marks[k-1].End
		}
		return mk.Src
	}
	if !mk.Exact {
		return mk.End
	}
	off := mk.Src
	for n := mk.Rune; n < r && off < mk.End; n++ {
		_, w := utf8.DecodeRuneInString(m.src[off:])
		off += w
	}
	return off
}

// Slice returns the source between rendered runes from and to, in either
// order, as a selection between them copies it.
func (m *Model) Slice(from, to int) string {
	if m == nil {
		return ""
	}
	if from > to {
		from, to = to, from
	}
	a, b := m.SourceAt(from, false), m.SourceAt(to, true)
	if a > b {
		a = b
	}
	return m.src[a:b]
}

// builder walks a block's inlines in document order and fills a model.
type builder struct {
	d     *parser.Document
	block int
	m     *Model
}

func (b *builder) inlines(from, to int, st Style) {
	in := b.d.Inlines(b.block)
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Text, parser.Mention, parser.Reference:
			b.addText(n, st)
		case parser.SoftBreak:
			// A line ending inside a paragraph is the space the view shows.
			b.add(" ", n.Start, n.End, false, st)
		case parser.LineBreak:
			b.add("\n", n.Start, n.End, false, st)
		case parser.Code:
			b.addCode(n, st)
		case parser.Emphasis:
			cs := st
			cs.Italic = true
			b.inlines(k+1, n.Next, cs)
		case parser.Strong:
			cs := st
			cs.Weight = StrongWeight
			b.inlines(k+1, n.Next, cs)
		case parser.Strikethrough, parser.Link, parser.Image:
			b.inlines(k+1, n.Next, st)
		case parser.HTML:
			b.add(n.Text, n.Start, n.End, true, st)
		case parser.Math:
			// The TeX is drawn, its delimiters are not; the mark covers them
			// with the math, so copying keeps them.
			b.add(n.Text, n.Start, n.End, false, st)
		}
	}
}

// addText adds the text of inline n, exact when it is its source's bytes and
// aligned with them otherwise, as an escape or an entity is.
func (b *builder) addText(n *parser.Inline, st Style) {
	src := b.m.src
	if n.End-n.Start == len(n.Text) && src[n.Start:n.End] == n.Text {
		b.add(n.Text, n.Start, n.End, true, st)
		return
	}
	b.addAligned(n.Text, n.Start, n.End, st)
}

// addCode adds the text of a code span, whose source is between its backticks,
// with one space stripped at each end when the source has them.
func (b *builder) addCode(n *parser.Inline, st Style) {
	cs := st
	cs.Code = true
	src := b.m.src
	a := n.Start
	for a < n.End && src[a] == '`' {
		a++
	}
	z := n.End - (a - n.Start)
	if z-a == len(n.Text)+2 && a < z && src[a] == ' ' {
		a++
	}
	b.add(n.Text, a, min(a+len(n.Text), z), z-a == len(n.Text), cs)
}

// add adds text, which comes from the source's [src, end), exact when it is
// those bytes.
func (b *builder) add(text string, src, end int, exact bool, st Style) {
	if text == "" {
		return
	}
	exact = exact && end-src == len(text) && b.m.src[src:end] == text
	from := len(b.m.Runes)
	b.m.Runes = append(b.m.Runes, []rune(text)...)
	b.m.Marks = append(b.m.Marks, Mark{Rune: from, Src: src, End: end, Exact: exact})
	b.m.Runs = append(b.m.Runs, Run{From: from, To: len(b.m.Runes), Style: st})
}

// addAligned adds text that comes from the source's [src, end) written with
// escapes or entities: runs of the same bytes stay exact, and each escape or
// entity gets a mark of its own that is not exact, so that its runes map to
// the bytes that wrote it.
func (b *builder) addAligned(text string, src, end int, st Style) {
	source := b.m.src[src:end]
	i, j := 0, 0 // in the source and in the text
	run := 0     // where the run of the same bytes started, in the text
	flush := func() {
		if j > run {
			b.add(text[run:j], src+i-(j-run), src+i, true, st)
		}
	}
	for i < len(source) && j < len(text) {
		switch {
		case source[i] == '\\' && i+1 < len(source) && isEscapable(source[i+1]) && source[i+1] == text[j]:
			flush()
			b.add(text[j:j+1], src+i, src+i+2, false, st)
			i, j = i+2, j+1
		case source[i] == '&' && entityAt(source, i, text[j:]) > 0:
			n, lit := parser.Entity(source[i:])
			flush()
			b.add(lit, src+i, src+i+n, false, st)
			i, j = i+n, j+len(lit)
		case source[i] == text[j]:
			i++
			j++
			continue
		default:
			goto rest
		}
		run = j
	}
	flush()
	run = j
rest:
	if j < len(text) {
		if j > run {
			flush()
		}
		b.add(text[j:], src+i, end, false, st)
	}
}

// isEscapable reports whether a backslash escapes c in Markdown.
func isEscapable(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

// entityAt returns the length of the entity at i of source that text starts
// with, decoded, or 0.
func entityAt(source string, i int, text string) int {
	n, lit := parser.Entity(source[i:])
	if n == 0 || len(text) < len(lit) || text[:len(lit)] != lit {
		return 0
	}
	return n
}
