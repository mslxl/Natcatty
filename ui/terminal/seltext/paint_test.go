package seltext

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSelectionPaintsBehindGlyphs is the proof that the text element paints the
// selection before its glyphs, not over them: with an opaque red selection,
// pixels that were dark glyph cores keep their colour while the background
// around them turns red. An overlay painted after the text would tint the
// glyphs themselves.
func TestSelectionPaintsBehindGlyphs(t *testing.T) {
	m := modelOf(t, "A **bold** word and `code` here.", 1)
	selected := false
	sel := ui.RGBA(255, 0, 0, 1)
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.LightTheme())
		from, to := 0, 0
		if selected {
			to = len(m.Runes)
		}
		ui.Column(c).Padding(12, 12, 12, 12).Children(func() {
			ui.RichText(c, Render(m, from, to, sel)...).TextColor(ui.RGB(0, 0, 0)).Label("probe")
		})
	}, 560, 100)
	tester.Frame()
	rect, ok := tester.Find("probe")
	if !ok {
		t.Fatalf("the text is not drawn: %q", tester.Texts())
	}
	// Draw the same span split with the page's colour standing in for the
	// selection, so the glyphs are shaped and rasterized exactly as they are
	// under the selection. A difference between this frame and the selected
	// one then comes from the background alone, not from a selection that
	// re-shaped the text into different spans.
	selected, sel = true, ui.RGB(255, 255, 255)
	tester.Frame()
	before := cloneImage(tester.Image())
	sel = ui.RGBA(255, 0, 0, 1)
	tester.Frame()
	after := tester.Image()

	box := image.Rect(int(rect.X), int(rect.Y), int(rect.X+rect.W+0.5), int(rect.Y+rect.H+0.5)).Intersect(after.Bounds())
	if box.Empty() {
		t.Fatalf("the text's box %v is outside the window %v", rect, after.Bounds())
	}
	// A glyph's edge is antialiased: the fringe is the glyph blended with
	// whatever stands behind it, so it must change when that background does.
	// A pixel the glyph covers completely stands on nothing of the background
	// and must keep the text's colour. The frames share their span split, so
	// the only thing that differs under a core is the background colour: a
	// fully covered pixel is identical, while a fringe pixel leaks a little
	// of the background, at most its own small distance from black.
	const inkMax = 8
	const fringeSlack = 16
	var core, moved, background int
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			br, bg, bb := rgbAt(before, x, y)
			ar, ag, ab := rgbAt(after, x, y)
			if br <= inkMax && bg <= inkMax && bb <= inkMax {
				core++
				if absDiff(ar, br) > fringeSlack || absDiff(ag, bg) > fringeSlack || absDiff(ab, bb) > fringeSlack {
					moved++
				}
			}
			if br > 200 && bg > 200 && bb > 200 && ar > 200 && ag < 80 && ab < 80 {
				background++
			}
		}
	}
	if core < 30 {
		t.Fatalf("found %d glyph-core pixels, want the text's dark cores", core)
	}
	if moved > 0 {
		t.Fatalf("%d of %d glyph-core pixels changed with the selection, so something painted over the glyphs", moved, core)
	}
	if background < 200 {
		t.Fatalf("only %d pixels turned red, want the selection's background", background)
	}
}

func cloneImage(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Bounds())
	copy(out.Pix, img.Pix)
	return out
}

func rgbAt(img *image.RGBA, x, y int) (uint8, uint8, uint8) {
	i := img.PixOffset(x, y)
	return img.Pix[i], img.Pix[i+1], img.Pix[i+2]
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
