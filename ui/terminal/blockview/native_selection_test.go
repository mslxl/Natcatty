package blockview

import (
	"testing"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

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
// has it: the code blocks in it keep canonical rows beside the paragraphs.
func nativeMarkdown(t *testing.T, theme *ui.Theme, sources ...string) (*ui.Tester, *transcript.Selection) {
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
	return tester, sel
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

// drag selects runes from..to by dragging over their glyphs.
func (p *nativeParagraph) drag(from, to int) {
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
	before := tester.Image()
	p.drag(6, 9)
	if got, want := sel.Text(), "beta"; got != want {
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
	// painted before the glyphs, not over them.
	cores := 0
	for y := int(y0); y < int(y1); y++ {
		for x := int(x0); x < int(x1); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			// A glyph's opaque core; the antialiased edges blend with the
			// background on purpose, so they are not the proof.
			if br>>8 > 40 || bg>>8 > 40 || bb>>8 > 40 {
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

func diff8(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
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

// A Markdown view mixes paragraphs with blocks it does not take over. A drag
// over a fenced code line must still select the canonical line there, while a
// drag over the plain paragraph selects the paragraph's text and not the
// canonical line a fallback band would name.
func TestNativeMarkdownSelectsParagraphAndCodeBlock(t *testing.T) {
	const src = "intro paragraph\n\n```\ncode line\n```"
	tester, sel := nativeMarkdown(t, nil, src)

	code, ok := tester.Find("code line")
	if !ok {
		t.Fatalf("the code line is not drawn: %q", tester.Texts())
	}
	x0 := code.X + code.W*0.1
	x1 := code.X + code.W*0.9
	y := code.Y + code.H/2
	tester.Press(x0, y)
	tester.Move(x1, y)
	tester.Release(x1, y)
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

// A paragraph with a link is not taken over: MyGo keeps its accent-coloured
// link and its click target, as it draws the paragraph at HEAD.
func TestNativeMarkdownKeepsLinkParagraphs(t *testing.T) {
	const src = "see [label](https://example.com) here"
	tester, _ := nativeMarkdown(t, nil, src)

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
}
