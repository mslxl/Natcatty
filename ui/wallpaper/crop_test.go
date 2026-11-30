package wallpaper

import (
	"testing"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

func TestCropScaleCoversTheWindowAndCropsTheOverflow(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 1000, H: 800}
	// 400x300 scaled by 800/300 covers the window; the 66.7 DIP overflow is
	// split by the center anchor, so the visible part is the middle 375
	// source pixels.
	src, dst, opts, ok := crop(win, win, 400, 300,
		domainpreferences.WallpaperFillScale, domainpreferences.WallpaperAnchorCenter, false, false)
	if !ok {
		t.Fatal("crop reported no intersection")
	}
	assertRect(t, "src", src, ui.Rect{X: 12.5, Y: 0, W: 375, H: 300})
	assertRect(t, "dst", dst, ui.Rect{X: 0, Y: 0, W: 1000, H: 800})
	if opts.FlipX || opts.FlipY {
		t.Fatalf("unexpected flips: %+v", opts)
	}
}

func TestCropPlainAnchorsTheNaturalSizeImage(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 1000, H: 800}
	box := ui.Rect{X: 200, Y: 200, W: 600, H: 400}
	// The 400x300 image at Center starts at (300,250), so this pane shows the
	// whole image and no source scaling.
	src, dst, _, ok := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorCenter, false, false)
	if !ok {
		t.Fatal("crop reported no intersection")
	}
	assertRect(t, "src", src, ui.Rect{X: 0, Y: 0, W: 400, H: 300})
	assertRect(t, "dst", dst, ui.Rect{X: 300, Y: 250, W: 400, H: 300})

	// A pane overlapping a corner samples the matching corner pixels.
	corner := ui.Rect{X: 0, Y: 0, W: 100, H: 100}
	src, dst, _, ok = crop(win, corner, 400, 300,
		domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorTopLeft, false, false)
	if !ok {
		t.Fatal("corner crop reported no intersection")
	}
	assertRect(t, "corner src", src, ui.Rect{X: 0, Y: 0, W: 100, H: 100})
	assertRect(t, "corner dst", dst, ui.Rect{X: 0, Y: 0, W: 100, H: 100})

	// Bottom-right places the image at (600,500); a top-left pane misses it.
	if _, _, _, ok := crop(win, corner, 400, 300,
		domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorBottomRight, false, false); ok {
		t.Fatal("a box outside the image reported an intersection")
	}
}

func TestCropFlipsSampleTheMirroredPart(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 1000, H: 800}
	// A top-left pane at Natural size samples 10..110 by 20..70; the mirrored
	// part is 290..390 by 230..280.
	box := ui.Rect{X: 10, Y: 20, W: 100, H: 50}
	src, dst, opts, ok := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorTopLeft, true, true)
	if !ok {
		t.Fatal("flip crop reported no intersection")
	}
	assertRect(t, "flipped src", src, ui.Rect{X: 290, Y: 230, W: 100, H: 50})
	assertRect(t, "flipped dst", dst, ui.Rect{X: 10, Y: 20, W: 100, H: 50})
	if !opts.FlipX || !opts.FlipY {
		t.Fatalf("both-flip options = %+v", opts)
	}
}

func TestCropUnknownAnchorAndTileFallBack(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 1000, H: 800}
	box := ui.Rect{X: 200, Y: 200, W: 600, H: 400}
	centerSrc, centerDst, _, centerOK := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorCenter, false, false)
	unknownSrc, unknownDst, _, unknownOK := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillPlain, 99, false, false)
	if centerOK != unknownOK || centerSrc != unknownSrc || centerDst != unknownDst {
		t.Fatalf("an unknown anchor did not fall back to center: %+v/%+v vs %+v/%+v",
			unknownSrc, unknownDst, centerSrc, centerDst)
	}

	// Tile renders as Scale until the tile draw path lands.
	scaleSrc, scaleDst, _, scaleOK := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillScale, domainpreferences.WallpaperAnchorCenter, false, false)
	tileSrc, tileDst, _, tileOK := crop(win, box, 400, 300,
		domainpreferences.WallpaperFillTile, domainpreferences.WallpaperAnchorCenter, false, false)
	if scaleOK != tileOK || scaleSrc != tileSrc || scaleDst != tileDst {
		t.Fatalf("Tile did not render as Scale: %+v/%+v vs %+v/%+v",
			tileSrc, tileDst, scaleSrc, scaleDst)
	}
}

func TestCropRejectsDegenerateGeometry(t *testing.T) {
	if _, _, _, ok := crop(ui.Rect{}, ui.Rect{X: 0, Y: 0, W: 10, H: 10}, 10, 10,
		domainpreferences.WallpaperFillScale, domainpreferences.WallpaperAnchorCenter, false, false); ok {
		t.Fatal("an empty window reported an intersection")
	}
	if _, _, _, ok := crop(ui.Rect{X: 0, Y: 0, W: 10, H: 10}, ui.Rect{X: 0, Y: 0, W: 10, H: 10}, 0, 10,
		domainpreferences.WallpaperFillScale, domainpreferences.WallpaperAnchorCenter, false, false); ok {
		t.Fatal("an empty image reported an intersection")
	}
}

func assertRect(t *testing.T, name string, got, want ui.Rect) {
	t.Helper()
	const epsilon = 0.01
	close := func(a, b float32) bool {
		d := a - b
		return d <= epsilon && d >= -epsilon
	}
	if !close(got.X, want.X) || !close(got.Y, want.Y) ||
		!close(got.W, want.W) || !close(got.H, want.H) {
		t.Fatalf("%s = {%.2f %.2f %.2f %.2f}, want {%.2f %.2f %.2f %.2f}",
			name, got.X, got.Y, got.W, got.H, want.X, want.Y, want.W, want.H)
	}
}
