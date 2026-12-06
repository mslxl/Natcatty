package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// An ANSI view draws each screen row as its own element, inside a box with
// its own padding. The block registers each drawn row as one whole canonical
// line of the transcript selection, with the row's own box as its band, and
// its element paints the highlight behind the glyphs. A drag over it selects
// the canonical line the view projected.
func TestNativeANSIRowsUseTheRowsOwnBoxes(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
	// The store keeps the block's canonical text ANSI-stripped: the rows read
	// "red" and "plain" even though the program wrote colour.
	store.Append([]byte("\n\x1b[31mred\x1b[0m\nplain\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 2 || lines[0] != "red" || lines[1] != "plain" {
		t.Fatalf("raw lines = %q, want the stripped rows", lines)
	}
	b.LensID = "test"
	b.Native = lens.ANSI{Text: "\x1b[31mred\x1b[0m\nplain"}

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
	tester := ui.NewTester(render, 600, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	for i, want := range []string{"red", "plain"} {
		key := transcript.Key{Kind: transcript.Native, Owner: b.ID, Index: i}
		got, ok := sel.RowRect(key)
		if !ok {
			t.Fatalf("ANSI row %d not registered", i)
		}
		box, ok := tester.Find(want)
		if !ok {
			t.Fatalf("the ANSI row %q is not drawn", want)
		}
		if d := got.Y - box.Y; d < -0.5 || d > 0.5 {
			t.Fatalf("row %d band top %v is not the drawn row's top %v", i, got.Y, box.Y)
		}
		if d := got.H - box.H; d < -0.5 || d > 0.5 {
			t.Fatalf("row %d band height %v is not the drawn row's height %v", i, got.H, box.H)
		}
	}

	// One drag, one transcript selection: the ANSI row has no text surface of
	// its own, and the copied text is the canonical line. The drag stays left
	// of the block's hover toolbar, which floats over the row's end.
	box, _ := tester.Find("red")
	tester.Press(box.X+2, box.Y+box.H/2)
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Release(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	if got := sel.Text(); got != "red" {
		t.Fatalf("drag over the ANSI row selected %q, want %q", got, "red")
	}
}

// Each drawn ANSI row names its own band: dragging the second row copies the
// second canonical line, not the first one every time.
func TestNativeANSISecondRowCopiesItsOwnLine(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
	store.Append([]byte("\nred\nplain\ntail\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 3 || lines[2] != "tail" {
		t.Fatalf("raw lines = %q, want three stripped rows", lines)
	}
	b.LensID = "test"
	b.Native = lens.ANSI{Text: "\x1b[31mred\x1b[0m\nplain\ntail"}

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
	tester := ui.NewTester(render, 600, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	box, ok := tester.Find("tail")
	if !ok {
		t.Fatalf("the third ANSI row is not drawn: %q", tester.Texts())
	}
	tester.Press(box.X+2, box.Y+box.H/2)
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Release(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	if got := sel.Text(); got != "tail" {
		t.Fatalf("drag over the third ANSI row selected %q, want %q", got, "tail")
	}
}

// An ANSI row's element paints the selection behind its glyphs: with the
// selection colour opaque red, the row's background turns red and the glyph
// cores keep the ink they had.
func TestNativeANSIRowPaintsItsOwnSelection(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = testFontSize
	th.Selection = ui.RGBA(255, 0, 0, 1)
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
	store.Append([]byte("\nplain row\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	b.LensID = "test"
	b.Native = lens.ANSI{Text: "plain row"}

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
	tester := ui.NewTester(render, 600, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}
	box, ok := tester.Find("plain row")
	if !ok {
		t.Fatalf("the ANSI row is not drawn: %q", tester.Texts())
	}
	before := tester.Image()
	tester.Press(box.X+2, box.Y+box.H/2)
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Release(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	if got := sel.Text(); got != "plain row" {
		t.Fatalf("drag over the ANSI row selected %q, want %q", got, "plain row")
	}
	after := tester.Image()

	bgx, bgy := int(box.X+box.W/2), int(box.Y+box.H-1)
	r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
	r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
	t.Logf("row background at (%d,%d): before RGB(%d,%d,%d), after RGB(%d,%d,%d)",
		bgx, bgy, r0>>8, g0>>8, b0>>8, r1>>8, g1>>8, b1>>8)
	if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
		t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red", r1>>8, g1>>8, b1>>8)
	}

	cores := 0
	for y := int(box.Y); y < int(box.Y+box.H); y++ {
		for x := int(box.X); x < int(box.X+box.W); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			if br>>8 > 28 || bg>>8 > 28 || bb>>8 > 28 {
				continue
			}
			cores++
			ar, ag, ab, _ := after.At(x, y).RGBA()
			if diff8(br>>8, ar>>8) > 8 || diff8(bg>>8, ag>>8) > 8 || diff8(bb>>8, ab>>8) > 8 {
				t.Fatalf("glyph pixel (%d,%d) changed from RGB(%d,%d,%d) to RGB(%d,%d,%d): the fill covers the glyphs",
					x, y, br>>8, bg>>8, bb>>8, ar>>8, ag>>8, ab>>8)
			}
		}
	}
	if cores == 0 {
		t.Fatal("no glyph core in the row to compare")
	}
	t.Logf("%d glyph core pixels kept their ink", cores)
}
