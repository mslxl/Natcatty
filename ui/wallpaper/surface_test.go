package wallpaper

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestMutedSuppressesSurfaceButMaskStillPaints proves the motion-copy split:
// inside Muted every Surface returns its plain base with no painter, while
// Mask ignores the scope and still returns the stationary image's draw.
func TestMutedSuppressesSurfaceButMaskStillPaints(t *testing.T) {
	solid := color.RGBA{R: 20, G: 160, B: 90, A: 255}
	source, block := solidSurfaceFixture(t, 4, 4, solid)
	manager := NewManager(source, Options{})
	base := ui.RGB(9, 9, 9)
	basePixel := color.RGBA{R: 9, G: 9, B: 9, A: 255}

	render := func(id string, build func(*ui.Context)) *ui.Tester {
		t.Helper()
		window := manager.Window(id, WindowOptions{})
		tester := ui.NewTester(window.Frame(build), 20, 20)
		tester.Frame()
		return tester
	}

	source.set(block)
	// The first paint requests the decode; later windows adopt the committed
	// bitmap in begin, so their first frame already paints it.
	warm := render("surface", func(c *ui.Context) {
		bg, draw := Surface(c, base)
		box := ui.Column(c).Fill().Background(bg)
		if draw != nil {
			box.Draw(draw)
		}
	})
	settleFrames(t, warm, "the still to decode", func() bool {
		return warm.Image().RGBAAt(10, 10) == solid
	})

	var activeInMute, activeOutside bool
	muted := render("muted", func(c *ui.Context) {
		activeOutside = Active()
		wallpaperMuted := false
		Muted(func() {
			wallpaperMuted = Active()
			bg, draw := Surface(c, base)
			box := ui.Column(c).Fill().Background(bg)
			if draw != nil {
				box.Draw(draw)
			}
		})
		activeInMute = wallpaperMuted
	})
	if got := muted.Image().RGBAAt(10, 10); got != basePixel {
		t.Fatalf("a muted Surface painted %v, want its plain base %v", got, basePixel)
	}

	masked := render("masked", func(c *ui.Context) {
		Muted(func() {
			bg, draw := Mask(c, base)
			box := ui.Column(c).Fill().Background(bg)
			if draw != nil {
				box.Draw(draw)
			}
		})
	})
	if got := masked.Image().RGBAAt(10, 10); got != solid {
		t.Fatalf("a masked copy inside Muted painted %v, want the image %v", got, solid)
	}
	if !activeOutside || !activeInMute {
		t.Fatalf("Active() = %v outside and %v inside Muted, want true in both",
			activeOutside, activeInMute)
	}
}

// TestSurfaceWithoutAWindowLeavesTheBaseAlone keeps the no-Wallpaper path
// inert: with no bound window, Surface and Mask return the base and no draw.
func TestSurfaceWithoutAWindowLeavesTheBaseAlone(t *testing.T) {
	base := ui.RGB(12, 34, 56)
	basePixel := color.RGBA{R: 12, G: 34, B: 56, A: 255}
	tester := ui.NewTester(func(c *ui.Context) {
		for _, seam := range []func(*ui.Context, ui.Color) (ui.Color, func(*ui.Painter, ui.Rect)){
			Surface, Mask,
		} {
			bg, draw := seam(c, base)
			if bg != base || draw != nil {
				t.Fatalf("an unbound seam returned (%v, %v), want the base alone", bg, draw != nil)
			}
			ui.Column(c).Fill().Background(bg)
		}
	}, 20, 20)
	tester.Frame()
	if got := tester.Image().RGBAAt(10, 10); got != basePixel {
		t.Fatalf("the unbound surface painted %v, want the base %v", got, basePixel)
	}
}
