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
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.LightTheme())
		from, to := 0, 0
		if selected {
			to = len(m.Runes)
		}
		ui.Column(c).Padding(12, 12, 12, 12).Children(func() {
			ui.RichText(c, Render(m, from, to, ui.RGBA(255, 0, 0, 1))...).TextColor(ui.RGB(0, 0, 0)).Label("probe")
		})
	}, 560, 100)
	tester.Frame()
	rect, ok := tester.Find("probe")
	if !ok {
		t.Fatalf("the text is not drawn: %q", tester.Texts())
	}
	before := cloneImage(tester.Image())
	selected = true
	tester.Frame()
	after := tester.Image()

	box := image.Rect(int(rect.X), int(rect.Y), int(rect.X+rect.W+0.5), int(rect.Y+rect.H+0.5)).Intersect(after.Bounds())
	if box.Empty() {
		t.Fatalf("the text's box %v is outside the window %v", rect, after.Bounds())
	}
	// A glyph's edge is antialiased: the fringe is the glyph blended with
	// whatever stands behind it, so it must change when that background does.
	// A pixel the glyph covers completely stands on nothing of the background
	// and must keep the text's colour exactly. With black text, those are the
	// pixels near black.
	var core, moved, background int
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			br, bg, bb := rgbAt(before, x, y)
			ar, ag, ab := rgbAt(after, x, y)
			if br <= 8 && bg <= 8 && bb <= 8 {
				core++
				if ar > 8 || ag > 8 || ab > 8 {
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
