package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// rawOutputBlocks draws each command as a block switched to Raw, with the lens
// view it can switch back to: the output lines are native text rows of the
// transcript selection, as a raw view draws them.
func rawOutputBlocks(t *testing.T, theme *ui.Theme, outs ...string) (*ui.Tester, *transcript.Selection, []model.Block, *model.Store) {
	t.Helper()
	store := model.NewStore(nil)
	for _, out := range outs {
		id := store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
		store.SetNative(id, "test", nil, lens.Text{Spans: []lens.Span{{Text: "native"}}}, nil)
		store.SetMode(id, model.ViewRaw)
	}
	blocks := store.Snapshot()
	if theme == nil {
		theme = ui.LightTheme()
		theme.FontSize = testFontSize
	}
	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		c.SetTheme(theme)
		sel.Reset(1)
		ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
			for i := range blocks {
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil,
					&Selection{Transcript: sel, Color: theme.Selection})
			}
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()
	return tester, sel, blocks, store
}

// outputRow is the window box of one canonical output line of a block.
func outputRow(t *testing.T, sel *transcript.Selection, b model.Block, i int) ui.Rect {
	t.Helper()
	rect, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: i})
	if !ok {
		t.Fatalf("block %d's output row %d is not registered", b.ID, i)
	}
	return rect
}

// A drag over raw rows copies the canonical lines: an inner blank line stays
// an empty line, and the blank cells past a line's text are trimmed.
func TestRawRowsCopyCanonicalLines(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want string
	}{
		{name: "inner blank line stays empty", out: "\nalpha\r\n\r\nbeta\r\n\r\n", want: "alpha\n\nbeta"},
		{name: "trailing cells are trimmed", out: "\nalpha   \r\nbeta\r\n", want: "alpha\nbeta"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tester, sel, blocks, store := rawOutputBlocks(t, nil, tc.out)
			b := blocks[0]
			lines := store.RawLines(b.ID)
			first := outputRow(t, sel, b, 0)
			last := outputRow(t, sel, b, len(lines)-1)
			// A blank line draws one space, so it keeps a terminal row's
			// height like a line with text.
			for i, line := range lines {
				if line == "" {
					blank := outputRow(t, sel, b, i)
					if blank.H <= 0 || blank.H < first.H-0.5 || blank.H > first.H+0.5 {
						t.Fatalf("blank row %d is %v tall, want a text row's %v", i, blank.H, first.H)
					}
				}
			}

			tester.Press(first.X+2, first.Y+first.H/2)
			tester.Move(last.X+last.W-1, last.Y+last.H/2)
			tester.Release(last.X+last.W-1, last.Y+last.H/2)

			if got := sel.Text(); got != tc.want {
				t.Fatalf("raw selection copied %q, want the canonical lines %q", got, tc.want)
			}
		})
	}
}

// A raw row paints its selection behind its glyphs: with an opaque red
// selection the background turns red while the glyph cores keep their ink.
func TestRawRowSelectionPaintsBehindGlyphs(t *testing.T) {
	const text = "alpha beta gamma"
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	tester, sel, _, _ := rawOutputBlocks(t, th, "\n"+text+"\n")

	box, ok := tester.Find(text)
	if !ok {
		t.Fatalf("the raw row is not drawn: %q", tester.Texts())
	}
	font := ui.Font{Family: "monospace", Size: testFontSize}
	p := &nativeParagraph{tester: tester, box: box, text: text,
		layout: ui.ShapeRichText([]ui.Span{{Text: text}}, font, box.W)}

	before := tester.Image()
	p.drag(6, 9) // beta
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag over a raw row copied %q, want %q", got, want)
	}
	after := tester.Image()

	x0 := p.box.X + p.layout.Caret(6).X
	x1 := p.box.X + p.layout.Caret(10).X
	line := p.layout.Lines()[0]
	y0 := p.box.Y + line.Rect.Y
	y1 := y0 + line.Rect.H

	bgx, bgy := int(x0+(x1-x0)/2), int(y1-1)
	r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
	if r0>>8 < 240 || g0>>8 < 240 || b0>>8 < 240 {
		t.Fatalf("the pixel below the glyphs was not the page: %d %d %d", r0>>8, g0>>8, b0>>8)
	}
	r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
	if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
		t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red", r1>>8, g1>>8, b1>>8)
	}

	cores := 0
	for y := int(y0); y < int(y1); y++ {
		for x := int(x0); x < int(x1); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			// A glyph's opaque core; the antialiased edges blend with the
			// background on purpose, so they are not the proof.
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

// A raw row's selection paints the line's text and stops there. The terminal
// padded the line with blank cells, but the raw view draws it as a native text
// row, so the selection is the span background over the line's own runes: the
// blank cells past its text stay the page. The cell-painted row this replaced
// filled every cell of the capture width, highlighting padding that holds no
// text and that Copy drops.
func TestRawRowSelectionPaintsOnlyItsText(t *testing.T) {
	const text = "alpha"
	const line = text + "   "
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	tester, sel, blocks, _ := rawOutputBlocks(t, th, "\n"+line+"\n")
	box := outputRow(t, sel, blocks[0], 0)
	font := ui.Font{Family: "monospace", Size: testFontSize}
	layout := ui.ShapeRichText([]ui.Span{{Text: line}}, font, box.W)
	lineBox := layout.Lines()[0].Rect

	// A drag from the first glyph to the row's end selects the whole line.
	y := box.Y + lineBox.Y + lineBox.H/2
	tester.Press(box.X+0.5, y)
	tester.Move(box.X+box.W-1, y)
	tester.Release(box.X+box.W-1, y)
	if got, want := sel.Text(), text; got != want {
		t.Fatalf("the drag over the raw line copied %q, want %q", got, want)
	}

	after := tester.Image()
	red := func(x0, x1, y0, y1 int) int {
		n := 0
		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				r, g, b, _ := after.At(px, py).RGBA()
				if r>>8 > 200 && g>>8 < 60 && b>>8 < 60 {
					n++
				}
			}
		}
		return n
	}
	y0, y1 := int(box.Y+lineBox.Y), int(box.Y+lineBox.Y+lineBox.H)
	textX0 := int(box.X + layout.Caret(0).X)
	blankX0 := int(box.X+layout.Caret(len([]rune(text))).X) + 1
	blankX1 := int(box.X + layout.Caret(len([]rune(line))).X)
	if n := red(textX0, blankX0, y0, y1); n == 0 {
		t.Fatalf("the selection paints no red under %q", text)
	}
	if n := red(blankX0, blankX1, y0, y1); n != 0 {
		t.Fatalf("the selection paints %d red pixels in the blank cells after %q: the highlight runs past the line's text", n, text)
	}
}

// A raw row is hit through its own shaping, and a native row's Point.Col is a
// rune offset: a press in the right half of a wide rune names that rune, and
// the drag takes it whole, as Copy never splits a wide rune. The cell-painted
// row this replaced read the press as the cell after the rune, which is the
// next rune's start, so it dropped the rune the pointer was on.
func TestRawRowDragTakesTheWideRuneUnderThePointer(t *testing.T) {
	const text = "日本語"
	tester, sel, blocks, _ := rawOutputBlocks(t, nil, "\n"+text+"\n")
	box := outputRow(t, sel, blocks[0], 0)
	font := ui.Font{Family: "monospace", Size: testFontSize}
	layout := ui.ShapeRichText([]ui.Span{{Text: text}}, font, box.W)
	lineBox := layout.Lines()[0].Rect

	// 75% through a rune's advance is unambiguously its right half, away from
	// the caret boundaries a font's hinting can move by a pixel.
	at := func(i int, frac float32) float32 {
		c0, c1 := layout.Caret(i).X, layout.Caret(i+1).X
		return box.X + c0 + frac*(c1-c0)
	}
	y := box.Y + lineBox.Y + lineBox.H/2
	tester.Press(at(1, 0.75), y) // the right half of 本
	tester.Move(at(2, 0.75), y)  // the right half of 語
	tester.Release(at(2, 0.75), y)
	if got, want := sel.Text(), "本語"; got != want {
		t.Fatalf("a drag starting in the right half of 本 copied %q, want %q", got, want)
	}
}

// One selection crosses commands in Raw mode: a drag that starts in one raw
// row and ends in a later command's raw row copies both commands' canonical
// lines in document order.
func TestRawSelectionCrossesCommands(t *testing.T) {
	tester, sel, blocks, store := rawOutputBlocks(t, nil,
		"\nalpha1\nalpha2\n", "\nbeta1\n")
	first := outputRow(t, sel, blocks[0], 0)
	lastLines := store.RawLines(blocks[1].ID)
	last := outputRow(t, sel, blocks[1], len(lastLines)-1)

	tester.Press(first.X+2, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const want = "alpha1\nalpha2\nbeta1"
	if got := sel.Text(); got != want {
		t.Fatalf("cross-command raw selection copied %q, want %q", got, want)
	}
}
