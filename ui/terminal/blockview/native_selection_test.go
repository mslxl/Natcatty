package blockview

import (
	"bytes"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// testFontSize is the body size the fixture sets: the size the paragraph is
// shaped at in the hit test, not the platform's default.
const testFontSize = 14

// nativeParagraph is one Markdown paragraph drawn natively, with the selection
// and the window it is drawn in.
type nativeParagraph struct {
	tester *ui.Tester
	box    ui.Rect
	text   string
	layout *ui.TextLayout
}

// nativeMarkdown draws one block per Markdown source in a natively rendered
// view, as the Pane does, and returns the tester and the transcript. The
// block's canonical output is the source, as a lens showing a file's Markdown
// has it: its paragraphs and fenced code blocks are native text nodes.
func nativeMarkdown(t *testing.T, theme *ui.Theme, sources ...string) (*ui.Tester, *transcript.Selection) {
	t.Helper()
	tester, sel, _ := nativeMarkdownBlocks(t, theme, sources...)
	return tester, sel
}

// nativeMarkdownBlocks is nativeMarkdown, also returning the blocks it drew so
// a test can name their rows.
func nativeMarkdownBlocks(t *testing.T, theme *ui.Theme, sources ...string) (*ui.Tester, *transcript.Selection, []model.Block) {
	t.Helper()
	store := model.NewStore(nil)
	for _, source := range sources {
		store.Begin(model.Cmd{Line: "cat", Typed: "cat"})
		store.Append([]byte(source))
		store.End(0)
	}
	blocks := store.Snapshot()
	for i := range sources {
		blocks[i].LensID = "test"
		blocks[i].Native = lens.Markdown{Text: sources[i]}
	}
	if theme == nil {
		theme = ui.LightTheme()
		theme.FontSize = testFontSize
	}
	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		c.SetTheme(theme)
		sel.Reset(1)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for i := range blocks {
				// Color is what the Pane passes: a non-zero selection colour is
				// what installs the native view's canonical-band overlay, which
				// a paragraph selection must not use.
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil,
					&Selection{Transcript: sel, Color: theme.Selection})
			}
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()
	return tester, sel, blocks
}

// mygoMarkdown draws one block per Markdown source with no selection sink, so
// MyGo's renderer keeps every block, as it drew them before native text
// selected by rune.
func mygoMarkdown(t *testing.T, theme *ui.Theme, sources ...string) *ui.Tester {
	t.Helper()
	store := model.NewStore(nil)
	for _, source := range sources {
		store.Begin(model.Cmd{Line: "cat", Typed: "cat"})
		store.Append([]byte(source))
		store.End(0)
	}
	blocks := store.Snapshot()
	for i := range sources {
		blocks[i].LensID = "test"
		blocks[i].Native = lens.Markdown{Text: sources[i]}
	}
	if theme == nil {
		theme = ui.LightTheme()
		theme.FontSize = testFontSize
	}
	render := func(c *ui.Context) {
		c.SetTheme(theme)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for i := range blocks {
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil, nil)
			}
		})
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()
	return tester
}

// sameFrame fails when the two frames differ, naming the first pixel that
// does.
func sameFrame(t *testing.T, got, want *ui.Tester, what string) {
	t.Helper()
	a, b := got.Image(), want.Image()
	if a.Bounds() != b.Bounds() {
		t.Fatalf("%s: frame bounds %v, want %v", what, a.Bounds(), b.Bounds())
	}
	if bytes.Equal(a.Pix, b.Pix) {
		return
	}
	diff := 0
	for i := 0; i < len(a.Pix); i += 4 {
		if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
			if diff == 0 {
				x := (i / 4) % a.Bounds().Dx()
				y := (i / 4) / a.Bounds().Dx()
				t.Logf("%s: first differing pixel (%d,%d): got %v, want %v",
					what, x, y, a.Pix[i:i+4], b.Pix[i:i+4])
			}
			diff++
		}
	}
	t.Fatalf("%s: %d pixels differ from MyGo's frame", what, diff)
}

// paragraphOf finds the paragraph text in the frame and shapes it the way the
// element does, so a test can name a rune's glyph.
func paragraphOf(t *testing.T, tester *ui.Tester, text string) *nativeParagraph {
	t.Helper()
	box, ok := tester.Find(text)
	if !ok {
		t.Fatalf("paragraph %q is not drawn: %q", text, tester.Texts())
	}
	font := ui.Font{Family: "monospace", Size: testFontSize, LineHeight: 1.5}
	layout := ui.ShapeRichText([]ui.Span{{Text: text}}, font, box.W)
	return &nativeParagraph{tester: tester, box: box, text: text, layout: layout}
}

// at returns the window point at the centre of the rune at index i.
func (p *nativeParagraph) at(i int) (float32, float32) {
	runes := []rune(p.text)
	u := 0
	for _, r := range runes[:i] {
		u += utf16.RuneLen(r)
	}
	c0 := p.layout.Caret(u)
	c1 := p.layout.Caret(u + utf16.RuneLen(runes[i]))
	return p.box.X + (c0.X+c1.X)/2, p.box.Y + c0.Y + c0.H/2
}

// drag selects runes from..to by dragging over their glyphs. The clock moves
// on so a drag that starts where the previous one did is not counted as the
// second press of a double click.
func (p *nativeParagraph) drag(from, to int) {
	p.tester.Advance(time.Second)
	x0, y0 := p.at(from)
	x1, y1 := p.at(to)
	p.tester.Press(x0, y0)
	p.tester.Move(x1, y1)
	p.tester.Release(x1, y1)
}

func TestNativeParagraphDragCopiesASubstring(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "alpha beta gamma")
	p := paragraphOf(t, tester, "alpha beta gamma")
	p.drag(6, 9) // beta
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag over a substring copied %q, want %q", got, want)
	}
}

func TestNativeParagraphSelectionPaintsBehindGlyphs(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	tester, sel := nativeMarkdown(t, th, "alpha beta gamma")
	p := paragraphOf(t, tester, "alpha beta gamma")
	p.drag(6, 9)
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag over a substring copied %q, want %q", got, want)
	}
	// Draw the same split with the page's own colour standing in for the
	// selection, so the glyphs are shaped and rasterized exactly as they are
	// under the selection. A difference between this frame and the selected
	// one then comes from the background alone, not from a selection that
	// split the paragraph's spans differently.
	th.Selection = th.Background
	tester.Frame()
	before := cloneFrame(tester.Image())
	th.Selection = ui.RGBA(255, 0, 0, 1)
	tester.Frame()
	after := tester.Image()

	runes := []rune(p.text)
	u := func(i int) int {
		n := 0
		for _, r := range runes[:i] {
			n += utf16.RuneLen(r)
		}
		return n
	}
	line := p.layout.Lines()[0]
	x0 := p.box.X + p.layout.Caret(u(6)).X
	x1 := p.box.X + p.layout.Caret(u(10)).X
	y0 := p.box.Y + line.Rect.Y
	y1 := y0 + line.Rect.H

	// Background inside the selection turned the theme's red.
	bgx, bgy := int(x0+(x1-x0)/2), int(y1-1)
	r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
	r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
	if r0>>8 < 240 || g0>>8 < 240 || b0>>8 < 240 {
		t.Fatalf("the pixel below the glyphs was not the page: %d %d %d", r0>>8, g0>>8, b0>>8)
	}
	if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
		t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red", r1>>8, g1>>8, b1>>8)
	}

	// Glyph cores inside the selection keep their ink: the background is
	// painted before the glyphs, not over them. A pixel that is merely dark
	// may still be an antialiased fringe whose subpixel coverage leaks some
	// of the background, as a Linux renderer with LCD antialiasing draws it.
	// The frames share their span split, so such a fringe leaks at most the
	// small distance that makes it dark rather than the selection colour; a
	// background painted over the glyphs would move every core much further.
	cores := 0
	const fringeSlack = 24
	for y := int(y0); y < int(y1); y++ {
		for x := int(x0); x < int(x1); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			if br>>8 > 40 || bg>>8 > 40 || bb>>8 > 40 {
				continue
			}
			cores++
			ar, ag, ab, _ := after.At(x, y).RGBA()
			if diff8(br>>8, ar>>8) > fringeSlack || diff8(bg>>8, ag>>8) > fringeSlack || diff8(bb>>8, ab>>8) > fringeSlack {
				t.Fatalf("glyph pixel (%d,%d) changed from RGB(%d,%d,%d) to RGB(%d,%d,%d): the selection covers the glyphs",
					x, y, br>>8, bg>>8, bb>>8, ar>>8, ag>>8, ab>>8)
			}
		}
	}
	if cores == 0 {
		t.Fatal("no glyph core inside the selection to compare")
	}
}

// diff8 is the distance between two 8-bit channel values.
func diff8(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

// cloneFrame copies a rendered frame, so a later frame cannot overwrite it.
func cloneFrame(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Bounds())
	copy(out.Pix, img.Pix)
	return out
}
func TestNativeParagraphDoubleClickSelectsAWord(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "hello,world foo_bar")
	p := paragraphOf(t, tester, "hello,world foo_bar")
	x, y := p.at(8) // "world"
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	if got, want := sel.Text(), "world"; got != want {
		t.Fatalf("double click selected %q, want %q", got, want)
	}
}

func TestNativeParagraphTripleClickSelectsTheSourceLine(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "first line  \nsecond line")
	p := paragraphOf(t, tester, "first line\nsecond line")
	x, y := p.at(12) // "second"
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	if got, want := sel.Text(), "second line"; got != want {
		t.Fatalf("triple click selected %q, want the source line %q", got, want)
	}
}

func TestNativeParagraphDragCrossesParagraphs(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "alpha one\n\nbeta two")
	first := paragraphOf(t, tester, "alpha one")
	second := paragraphOf(t, tester, "beta two")
	x0, y0 := first.at(0)
	x1, y1 := second.at(7)
	tester.Press(x0, y0)
	tester.Move(x1, y1)
	tester.Release(x1, y1)
	if got, want := sel.Text(), "alpha one\nbeta two"; got != want {
		t.Fatalf("a drag from one paragraph to the next copied %q, want %q", got, want)
	}
}

// A footnote definition is a native row at the body size HEAD drew, and its
// source slice starts after the [^1]: label: a drag inside it copies the
// definition's text, not the canonical line.
func TestNativeFootnoteDefinitionDragCopiesTheSourceSlice(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "see note[^1] here\n\n[^1]: the note text")
	p := paragraphOf(t, tester, "the note text")
	p.drag(4, 7) // note
	if got, want := sel.Text(), "note"; got != want {
		t.Fatalf("drag over the definition's substring copied %q, want %q", got, want)
	}
	p.drag(0, len([]rune(p.text))-1)
	if got, want := sel.Text(), "the note text"; got != want {
		t.Fatalf("drag over the whole definition copied %q, want %q", got, want)
	}

	short, shortSel := nativeMarkdown(t, nil, "see note[^1] here\n\n[^1]: note")
	q := paragraphOf(t, short, "note")
	q.drag(0, len([]rune(q.text))-1)
	if got, want := shortSel.Text(), "note"; got != want {
		t.Fatalf("drag over a short definition copied %q, want %q", got, want)
	}
}

// A Markdown view mixes paragraphs with blocks it does not take over. A drag
// over a fenced code line selects its runes and copies the code, fences
// excluded, while a drag over the plain paragraph selects the paragraph's
// text.
func TestNativeMarkdownSelectsParagraphAndCodeBlock(t *testing.T) {
	const src = "intro paragraph\n\n```\ncode line\n```"
	tester, sel := nativeMarkdown(t, nil, src)

	code := codeTextOf(t, tester, "code line")
	code.drag(0, len([]rune(code.text))-1)
	if got, want := sel.Text(), "code line"; got != want {
		t.Fatalf("a drag over the code line copied %q, want %q", got, want)
	}

	para := paragraphOf(t, tester, "intro paragraph")
	para.drag(0, len([]rune(para.text))-1)
	if got, want := sel.Text(), "intro paragraph"; got != want {
		t.Fatalf("a drag over the paragraph copied %q, want %q", got, want)
	}
	para.drag(0, 4) // "intro": a canonical band would take the whole line
	if got, want := sel.Text(), "intro"; got != want {
		t.Fatalf("a drag over the paragraph copied %q, want the runes it drew %q", got, want)
	}
}

// A fenced code block is one native text node: a drag over its lines selects
// the code's runes, and Copy returns the code, not the fences or the language
// head.
func TestNativeCodeBlockDragCopiesCodeWithoutFences(t *testing.T) {
	const code = "func main() {\n\tprintln(\"hi\")\n}"
	tester, sel := nativeMarkdown(t, nil, "```go\n"+code+"\n```")
	p := codeTextOf(t, tester, code)
	p.drag(0, len([]rune(code))-1)
	if got := sel.Text(); got != code {
		t.Fatalf("a drag over the code copied %q, want the code %q", got, code)
	}
	// A drag inside the second line takes only that run of runes.
	from := strings.Index(code, "println")
	p.drag(from, from+len("println")-1)
	if got, want := sel.Text(), "println"; got != want {
		t.Fatalf("a drag inside a code line copied %q, want %q", got, want)
	}
}

// The code block's selection is a span background painted before the glyphs:
// with an opaque red selection the background turns red while the glyph cores
// keep their ink.
func TestNativeCodeBlockSelectionPaintsBehindGlyphs(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	const code = "func main() {\n\tprintln(hi)\n}"
	tester, sel := nativeMarkdown(t, th, "```\n"+code+"\n```")
	p := codeTextOf(t, tester, code)
	before := tester.Image()
	p.drag(5, 8) // "main"
	if got, want := sel.Text(), "main"; got != want {
		t.Fatalf("drag over a substring copied %q, want %q", got, want)
	}
	after := tester.Image()

	runes := []rune(p.text)
	u := func(i int) int {
		n := 0
		for _, r := range runes[:i] {
			n += utf16.RuneLen(r)
		}
		return n
	}
	line := p.layout.Lines()[0]
	x0 := p.box.X + p.layout.Caret(u(5)).X
	x1 := p.box.X + p.layout.Caret(u(9)).X
	y0 := p.box.Y + line.Rect.Y
	y1 := y0 + line.Rect.H

	bgx, bgy := int(x0+(x1-x0)/2), int(y1-1)
	r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
	if r0>>8 > 240 && g0>>8 < 15 && b0>>8 < 15 {
		t.Fatalf("the pixel below the glyphs was already red: %d %d %d", r0>>8, g0>>8, b0>>8)
	}
	r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
	if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
		t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red", r1>>8, g1>>8, b1>>8)
	}

	cores := 0
	for y := int(y0); y < int(y1); y++ {
		for x := int(x0); x < int(x1); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			// A glyph's opaque core, the text's own colour (#18181b); the
			// antialiased edges blend with the background on purpose, so they
			// are not the proof.
			if br>>8 > 28 || bg>>8 > 28 || bb>>8 > 28 {
				continue
			}
			cores++
			ar, ag, ab, _ := after.At(x, y).RGBA()
			if diff8(br>>8, ar>>8) > 8 || diff8(bg>>8, ag>>8) > 8 || diff8(bb>>8, ab>>8) > 8 {
				t.Fatalf("glyph pixel (%d,%d) changed from RGB(%d,%d,%d) to RGB(%d,%d,%d): the selection covers the glyphs",
					x, y, br>>8, bg>>8, bb>>8, ar>>8, ag>>8, ab>>8)
			}
		}
	}
	if cores == 0 {
		t.Fatal("no glyph core inside the selection to compare")
	}
}

// Selecting part of a code block leaves every token outside the selected run
// with the colour it had: the selection changes backgrounds only.
func TestNativeCodeBlockSelectionKeepsSyntaxColours(t *testing.T) {
	const code = "func main() {\n\tprintln(\"hi\")\n}"
	tester, sel := nativeMarkdown(t, nil, "```go\n"+code+"\n```")
	p := codeTextOf(t, tester, code)
	before := tester.Image()
	p.drag(0, len("func")-1)
	if got, want := sel.Text(), "func"; got != want {
		t.Fatalf("drag over a keyword copied %q, want %q", got, want)
	}
	after := tester.Image()

	runes := []rune(p.text)
	u := func(i int) int {
		n := 0
		for _, r := range runes[:i] {
			n += utf16.RuneLen(r)
		}
		return n
	}
	line := p.layout.Lines()[0]
	skip := ui.Rect{
		X: p.box.X + p.layout.Caret(u(0)).X - 1,
		Y: p.box.Y + line.Rect.Y - 1,
		W: p.layout.Caret(u(4)).X - p.layout.Caret(u(0)).X + 2,
		H: line.Rect.H + 2,
	}
	a, b := before, after
	diff := 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			fx, fy := float32(x), float32(y)
			if fx >= skip.X && fx < skip.X+skip.W && fy >= skip.Y && fy < skip.Y+skip.H {
				continue
			}
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				if diff == 0 {
					t.Logf("first pixel changed outside the selection: (%d,%d) %v -> %v",
						x, y, a.RGBAAt(x, y), b.RGBAAt(x, y))
				}
				diff++
			}
		}
	}
	if diff != 0 {
		t.Fatalf("%d pixels outside the selected run changed when it was selected", diff)
	}
}

// A triple click selects the code's source line, as it selects a paragraph's.
func TestNativeCodeBlockTripleClickSelectsTheCodeLine(t *testing.T) {
	const code = "alpha\nbeta\ngamma"
	tester, sel := nativeMarkdown(t, nil, "```\n"+code+"\n```")
	p := codeTextOf(t, tester, code)
	x, y := p.at(strings.Index(code, "beta") + 1)
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("triple click selected %q, want the code line %q", got, want)
	}
}

// A code line wraps visually but is one source line: selecting all of it
// copies it once, with no newline inserted at the wrap.
func TestNativeCodeBlockWrappedLineCopiesWithoutBreaks(t *testing.T) {
	line := strings.Repeat("word ", 60)
	tester, sel := nativeMarkdown(t, nil, "```\n"+line+"\n```")
	p := codeTextOf(t, tester, line)
	if len(p.layout.Lines()) < 2 {
		t.Fatalf("the long line did not wrap: %d visual lines", len(p.layout.Lines()))
	}
	p.drag(0, len([]rune(line))-1)
	if got := sel.Text(); got != line {
		t.Fatalf("a wrapped line copied %q, want the line itself", got)
	}
}

// A code block taken over as native text draws exactly as MyGo's own code
// block does: the same chrome, padding, font, line height, wrapping and token
// colours. Only the selection is new.
func TestNativeCodeBlockMatchesMyGoFrame(t *testing.T) {
	if runtime.GOOS == "windows" {
		// sameFrame compares pixels exactly; Windows renders ClearType
		// subpixel fringes that neither frame can be normalized to.
		t.Skip("frame comparison is exact and Windows antialiasing differs")
	}
	for _, src := range []string{
		"```\ncode line\n```",
		"```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```",
		"```python\nprint(\"hi\")\n```",
		"```\n" + strings.Repeat("long line ", 40) + "\n```",
		"```\n" + strings.Repeat("line\n", 40) + "```",
		"    indented code\n    more code",
		"```\n\n```",
	} {
		native, _ := nativeMarkdown(t, nil, src)
		ref := mygoMarkdown(t, nil, src)
		sameFrame(t, native, ref, src)
	}
}

// A mixed Markdown document selects in document order: the code block's text
// falls where it is drawn relative to the paragraphs, not where the rows were
// registered. The HEAD values recorded by ticket 03 are shown beside each
// case; the fences are gone by this ticket's copy rule, the order is HEAD's.
func TestNativeMarkdownMixedDocumentOrder(t *testing.T) {
	t.Run("code first", func(t *testing.T) {
		// HEAD code -> paragraph: "```\n\nintro paragraph".
		tester, sel := nativeMarkdown(t, nil, "```\ncode line\n```\n\nintro paragraph")
		p := codeTextOf(t, tester, "code line")
		q := paragraphOf(t, tester, "intro paragraph")
		x0, y0 := p.at(0)
		x1, y1 := q.at(len([]rune(q.text)) - 1)
		tester.Press(x0, y0)
		tester.Move(x1, y1)
		tester.Release(x1, y1)
		if got, want := sel.Text(), "code line\nintro paragraph"; got != want {
			t.Fatalf("a drag from the code into the paragraph copied %q, want %q", got, want)
		}
	})

	t.Run("between paragraphs", func(t *testing.T) {
		// HEAD alpha -> beta: "alpha\n\n```\ncode\n```\n\nbeta".
		tester, sel := nativeMarkdown(t, nil, "alpha\n\n```\ncode\n```\n\nbeta")
		a := paragraphOf(t, tester, "alpha")
		b := paragraphOf(t, tester, "beta")
		x0, y0 := a.at(0)
		x1, y1 := b.at(len([]rune(b.text)) - 1)
		tester.Press(x0, y0)
		tester.Move(x1, y1)
		tester.Release(x1, y1)
		if got, want := sel.Text(), "alpha\ncode\nbeta"; got != want {
			t.Fatalf("a drag from alpha to beta copied %q, want %q", got, want)
		}
	})

	t.Run("paragraph before code", func(t *testing.T) {
		// HEAD paragraph -> code: "intro paragraph\n\n```\ncode line".
		tester, sel := nativeMarkdown(t, nil, "intro paragraph\n\n```\ncode line\n```")
		q := paragraphOf(t, tester, "intro paragraph")
		p := codeTextOf(t, tester, "code line")
		x0, y0 := q.at(0)
		x1, y1 := p.at(len([]rune(p.text)) - 1)
		tester.Press(x0, y0)
		tester.Move(x1, y1)
		tester.Release(x1, y1)
		if got, want := sel.Text(), "intro paragraph\ncode line"; got != want {
			t.Fatalf("a drag from the paragraph into the code copied %q, want %q", got, want)
		}
	})
}

// A rich paragraph MyGo still draws is one whole row of the selection, and
// the paragraph after it is another. The view registers the rich paragraph's
// row as it builds, before the paragraph below it, so a drag from the rich
// paragraph to the text below keeps the paragraph first. HEAD copied
// "see [label](...)\n\ntail paragraph"; the empty line between them belongs to
// neither node, so the native document joins them with one newline.
func TestNativeMarkdownOrdersCanonicalRowsByDrawOrder(t *testing.T) {
	const src = "see [label](https://example.com) here\n\ntail paragraph"
	tester, sel := nativeMarkdown(t, nil, src)
	link, ok := tester.Find("see label here")
	if !ok {
		t.Fatalf("the link paragraph is not drawn: %q", tester.Texts())
	}
	tail := paragraphOf(t, tester, "tail paragraph")
	x0, y0 := link.X+link.W/2, link.Y+link.H/2
	x1, y1 := tail.at(len([]rune(tail.text)) - 1)
	tester.Press(x0, y0)
	tester.Move(x1, y1)
	tester.Release(x1, y1)
	if got, want := sel.Text(), "see [label](https://example.com) here\ntail paragraph"; got != want {
		t.Fatalf("a drag from the rich paragraph to the text below copied %q, want %q", got, want)
	}
}

// A paragraph with a link is not taken over: MyGo keeps its accent-coloured
// link and its click target, as it draws the paragraph at HEAD.
func TestNativeMarkdownKeepsLinkParagraphs(t *testing.T) {
	const src = "see [label](https://example.com) here"
	tester, sel := nativeMarkdown(t, nil, src)

	link, ok := tester.Find("label")
	if !ok {
		t.Fatalf("the link is not drawn as its own element: %q", tester.Texts())
	}
	img := tester.Image()
	accent := 0
	for y := int(link.Y); y < int(link.Y+link.H); y++ {
		for x := int(link.X); x < int(link.X+link.W); x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			r, g, b = r>>8, g>>8, b>>8
			if b > 150 && int(b)-int(r) > 50 && int(b)-int(g) > 50 {
				accent++
			}
		}
	}
	if accent == 0 {
		t.Fatalf("the link has no accent-coloured pixels: %q", tester.Texts())
	}
	if got := tester.OpenedURLs(); len(got) != 0 {
		t.Fatalf("a URL was opened before the click: %v", got)
	}
	tester.ClickAt(link.X+link.W/2, link.Y+link.H/2)
	if got := tester.OpenedURLs(); len(got) != 1 || got[0] != "https://example.com" {
		t.Fatalf("clicking the link opened %v, want https://example.com", got)
	}

	// The block still selects as one whole canonical row: a drag from the
	// text before the link to the text after it copies the source line.
	tester.Advance(time.Second)
	tester.Press(link.X-20, link.Y+link.H/2)
	tester.Move(link.X+link.W+20, link.Y+link.H/2)
	tester.Release(link.X+link.W+20, link.Y+link.H/2)
	if got := sel.Text(); got != src {
		t.Fatalf("a drag over the rich paragraph copied %q, want %q", got, src)
	}
}

// shapedTextOf finds text in the frame and shapes it in font, so a test can
// name a rune's glyph in a block whose font differs from the body's.
func shapedTextOf(t *testing.T, tester *ui.Tester, text string, font ui.Font) *nativeParagraph {
	t.Helper()
	box, ok := tester.Find(text)
	if !ok {
		t.Fatalf("%q is not drawn: %q", text, tester.Texts())
	}
	layout := ui.ShapeRichText([]ui.Span{{Text: text}}, font, box.W)
	return &nativeParagraph{tester: tester, box: box, text: text, layout: layout}
}

// headingFont is the font a level-one heading is drawn in: the Markdown
// theme's size and weight over the terminal's family.
func headingFont() ui.Font {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	h := markdown.DefaultTheme(th).Headings[0]
	return ui.Font{Family: "monospace", Size: testFontSize * h.Size, Weight: h.Weight, LineHeight: 1.5}
}

// codeFont is the font a Markdown code block's body is drawn in: the code
// theme's family, size and line height.
func codeFont() ui.Font {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	md := markdown.DefaultTheme(th)
	return ui.Font{Family: md.CodeFont, Size: md.FontSize * md.CodeSize, LineHeight: md.CodeLineHeight}
}

// codeTextOf finds a code block's text in the frame and shapes it in the code
// font, so a test can name a rune's glyph.
func codeTextOf(t *testing.T, tester *ui.Tester, text string) *nativeParagraph {
	t.Helper()
	return shapedTextOf(t, tester, text, codeFont())
}

func TestNativeHeadingDragCopiesTheSourceSlice(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "# alpha beta")
	h := shapedTextOf(t, tester, "alpha beta", headingFont())
	h.drag(6, 9) // beta
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag over a heading substring copied %q, want %q", got, want)
	}
	h.drag(0, len([]rune(h.text))-1)
	if got, want := sel.Text(), "# alpha beta"; got != want {
		t.Fatalf("drag over the whole heading copied %q, want the source slice %q", got, want)
	}
}

// A heading's size and weight are on its spans, as MyGo puts them, so its
// element keeps the body's line height and the frame matches HEAD's exactly:
// only the glyphs grow, and the line box grows with their ascent as MyGo's
// does.
func TestNativeHeadingMatchesMyGoFrame(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("frame comparison is exact and Windows antialiasing differs")
	}
	for level := 1; level <= 6; level++ {
		src := strings.Repeat("#", level) + " alpha beta"
		native, _ := nativeMarkdown(t, nil, src)
		ref := mygoMarkdown(t, nil, src)
		sameFrame(t, native, ref, src)
		got, ok := native.Find("alpha beta")
		if !ok {
			t.Fatalf("heading %d is not drawn: %q", level, native.Texts())
		}
		want, ok := ref.Find("alpha beta")
		if !ok {
			t.Fatalf("MyGo's heading %d is not drawn: %q", level, ref.Texts())
		}
		if got != want {
			t.Fatalf("heading %d box %+v, want MyGo's %+v", level, got, want)
		}
	}
}

// A table row with a rich cell keeps a whole canonical row: the cell renders
// through MyGo, but a press in it copies the row's source line, as HEAD did,
// rather than the word of the native cell on the same line.
func TestNativeFallbackTableCellPressCopiesItsRow(t *testing.T) {
	const src = "| <b>bold</b> | head two |\n| --- | --- |\n| alpha | beta |"
	const want = "| <b>bold</b> | head two |"
	tester, sel := nativeMarkdown(t, nil, src)
	cell, ok := tester.Find("<b>bold</b>")
	if !ok {
		t.Fatalf("the rich cell is not drawn: %q", tester.Texts())
	}
	x, y := cell.X+cell.W/2, cell.Y+cell.H/2
	tester.Press(x, y)
	tester.Move(x+1, y)
	tester.Release(x+1, y)
	if got := sel.Text(); got != want {
		t.Fatalf("a press in the rich cell copied %q, want the row's source %q", got, want)
	}

	// The native cell beside it still selects by rune.
	head := shapedTextOf(t, tester, "head two", ui.Font{Family: "monospace", Size: 11.5, Weight: 600, LineHeight: 1.5})
	head.drag(0, 3)
	if got, want := sel.Text(), "head"; got != want {
		t.Fatalf("a drag in the native cell copied %q, want %q", got, want)
	}
}

func TestNativeListItemDragKeepsItsMarker(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "- alpha bullet")
	p := paragraphOf(t, tester, "alpha bullet")
	p.drag(1, len([]rune(p.text))-1)
	if got, want := sel.Text(), "lpha bullet"; got != want {
		t.Fatalf("drag over a list item's substring copied %q, want %q", got, want)
	}
	p.drag(0, len([]rune(p.text))-1)
	if got, want := sel.Text(), "- alpha bullet"; got != want {
		t.Fatalf("drag from a list item's first glyph copied %q, want the source slice %q", got, want)
	}
}

func TestNativeQuoteParagraphDragCopiesTheSourceSlice(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "> quoted text")
	p := paragraphOf(t, tester, "quoted text")
	p.drag(0, 5) // quoted
	if got, want := sel.Text(), "quoted"; got != want {
		t.Fatalf("drag over a quote's substring copied %q, want %q", got, want)
	}
	p.drag(0, len([]rune(p.text))-1)
	if got, want := sel.Text(), "quoted text"; got != want {
		t.Fatalf("drag over the whole quote paragraph copied %q, want %q", got, want)
	}
}

func TestNativeTableCellDragStaysInItsCell(t *testing.T) {
	const src = "| head one | head two |\n| --- | --- |\n| alpha | beta |"
	tester, sel := nativeMarkdown(t, nil, src)
	alpha := paragraphOf(t, tester, "alpha")
	alpha.drag(1, 3)
	if got, want := sel.Text(), "lph"; got != want {
		t.Fatalf("drag over a table cell substring copied %q, want %q", got, want)
	}
	alpha.drag(0, len([]rune(alpha.text))-1)
	if got, want := sel.Text(), "alpha"; got != want {
		t.Fatalf("drag over a whole table cell copied %q, want %q", got, want)
	}
	beta := paragraphOf(t, tester, "beta")
	beta.drag(0, len([]rune(beta.text))-1)
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag over the next table cell copied %q, want %q", got, want)
	}
}

func TestNativeTableCellTripleClickSelectsItsSourceLine(t *testing.T) {
	const src = "| head one | head two |\n| --- | --- |\n| alpha | beta |"
	tester, sel := nativeMarkdown(t, nil, src)
	p := paragraphOf(t, tester, "beta")
	x, y := p.at(1)
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("triple click in a table cell selected %q, want the cell's source line %q", got, want)
	}
}

func TestNativeHeadingAndParagraphSelectInDocumentOrder(t *testing.T) {
	tester, sel := nativeMarkdown(t, nil, "# title\n\nbody text")
	h := shapedTextOf(t, tester, "title", headingFont())
	p := paragraphOf(t, tester, "body text")
	x0, y0 := h.at(0)
	x1, y1 := p.at(len([]rune(p.text)) - 1)
	tester.Press(x0, y0)
	tester.Move(x1, y1)
	tester.Release(x1, y1)
	if got, want := sel.Text(), "# title\nbody text"; got != want {
		t.Fatalf("drag from a heading into a paragraph copied %q, want %q", got, want)
	}
}

// A table cell with a link is not a native row: the link keeps its accent and
// its click target, as the table drew it before native cells selected by rune.
func TestNativeMarkdownKeepsRichTableCells(t *testing.T) {
	const src = "| head one | head two |\n| --- | --- |\n| [label](https://example.com) | plain |"
	tester, _ := nativeMarkdown(t, nil, src)
	link, ok := tester.Find("label")
	if !ok {
		t.Fatalf("the link in a table cell is not drawn: %q", tester.Texts())
	}
	if got := tester.OpenedURLs(); len(got) != 0 {
		t.Fatalf("a URL was opened before the click: %v", got)
	}
	tester.ClickAt(link.X+link.W/2, link.Y+link.H/2)
	if got := tester.OpenedURLs(); len(got) != 1 || got[0] != "https://example.com" {
		t.Fatalf("clicking the link opened %v, want https://example.com", got)
	}
}

// A heading with a link is not taken over either: MyGo keeps its heading
// styling and the link's own click target.
func TestNativeMarkdownKeepsLinkHeadings(t *testing.T) {
	const src = "# see [label](https://example.com)"
	tester, _ := nativeMarkdown(t, nil, src)
	link, ok := tester.Find("label")
	if !ok {
		t.Fatalf("the link in a heading is not drawn: %q", tester.Texts())
	}
	if got := tester.OpenedURLs(); len(got) != 0 {
		t.Fatalf("a URL was opened before the click: %v", got)
	}
	tester.ClickAt(link.X+link.W/2, link.Y+link.H/2)
	if got := tester.OpenedURLs(); len(got) != 1 || got[0] != "https://example.com" {
		t.Fatalf("clicking the link opened %v, want https://example.com", got)
	}
}

// A lens view's own text is selected by its element: with the pane's colour
// opaque red, the text's background turns that red and its glyph cores keep
// their ink, rather than the glyphs being tinted by a selection painted over
// the view.
func TestNativeLensTextPaintsItsOwnSelection(t *testing.T) {
	tests := map[string]lens.Node{
		"card": lens.Card{Head: []lens.Span{{Text: "Build"}}, Children: []lens.Node{
			lens.Text{Spans: []lens.Span{{Text: "alpha beta gamma"}}},
		}},
		"list row": lens.List{Items: []lens.Item{
			{Label: []lens.Span{{Text: "alpha beta gamma"}}},
		}},
	}
	for name, node := range tests {
		t.Run(name, func(t *testing.T) {
			th := ui.LightTheme()
			th.FontSize = testFontSize
			th.Selection = ui.RGBA(255, 0, 0, 1)
			store := model.NewStore(nil)
			store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
			store.Append([]byte("\nignored by the view\n"))
			store.End(0)
			blocks := store.Snapshot()
			b := &blocks[0]
			b.LensID = "test"
			b.Native = node

			sel := &transcript.Selection{}
			render := func(c *ui.Context) {
				c.SetTheme(th)
				sel.Reset(1)
				ui.Column(c).FillWidth().Children(func() {
					RenderCommandWithSelection(c, store, nil, b, ui.Rect{}, func(string) {}, nil,
						&Selection{Transcript: sel, Color: th.Selection})
				})
				sel.Commit()
			}
			tester := ui.NewTester(render, 600, 300)
			tester.Frame()
			tester.Frame()

			box, ok := tester.Find("alpha beta gamma")
			if !ok {
				t.Fatalf("the view's text is not drawn: %q", tester.Texts())
			}
			font := ui.Font{Family: "monospace", Size: testFontSize}
			p := &nativeParagraph{tester: tester, box: box, text: "alpha beta gamma",
				layout: ui.ShapeRichText([]ui.Span{{Text: "alpha beta gamma"}}, font, box.W)}
			before := tester.Image()
			// The press reaches the transcript as the Pane's own pointer poll
			// feeds it: a list row is clickable, so MyGo gives the press to the
			// row and the poll is what follows the pointer.
			x6, y6 := p.at(6)
			x9, y9 := p.at(9)
			sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x6, y6)
			sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x9, y9)
			sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x9, y9)
			if got, want := sel.Text(), "beta"; got != want {
				t.Fatalf("the drag copied %q, want %q", got, want)
			}
			tester.Frame()
			after := tester.Image()

			runes := []rune(p.text)
			u := func(i int) int {
				n := 0
				for _, r := range runes[:i] {
					n += utf16.RuneLen(r)
				}
				return n
			}
			line := p.layout.Lines()[0]
			x0 := p.box.X + p.layout.Caret(u(6)).X
			x1 := p.box.X + p.layout.Caret(u(10)).X
			y0 := p.box.Y + line.Rect.Y
			y1 := y0 + line.Rect.H

			bgx, bgy := int(x0+(x1-x0)/2), int(y1-1)
			r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
			if r0>>8 < 240 || g0>>8 < 240 || b0>>8 < 240 {
				t.Fatalf("the pixel below the glyphs was not the page: %d %d %d", r0>>8, g0>>8, b0>>8)
			}
			r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
			if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
				t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red with no overlay",
					r1>>8, g1>>8, b1>>8)
			}

			cores := 0
			for y := int(y0); y < int(y1); y++ {
				for x := int(x0); x < int(x1); x++ {
					br, bg, bb, _ := before.At(x, y).RGBA()
					if br>>8 > 28 || bg>>8 > 28 || bb>>8 > 28 {
						continue
					}
					cores++
					ar, ag, ab, _ := after.At(x, y).RGBA()
					if diff8(br>>8, ar>>8) > 8 || diff8(bg>>8, ag>>8) > 8 || diff8(bb>>8, ab>>8) > 8 {
						t.Fatalf("glyph pixel (%d,%d) changed from RGB(%d,%d,%d) to RGB(%d,%d,%d): something painted over it",
							x, y, br>>8, bg>>8, bb>>8, ar>>8, ag>>8, ab>>8)
					}
				}
			}
			if cores == 0 {
				t.Fatal("no glyph core inside the selection to compare")
			}
		})
	}
}
