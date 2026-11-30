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

// TestCropNineAnchorsAtNaturalSize is the anchor table: a 40x20 image in a
// 200x100 window lands at the nine expected origins and samples all of itself.
func TestCropNineAnchorsAtNaturalSize(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	offsets := [9][2]float32{
		{0, 0}, {80, 0}, {160, 0},
		{0, 40}, {80, 40}, {160, 40},
		{0, 80}, {80, 80}, {160, 80},
	}
	for anchor, offset := range offsets {
		src, dst, opts, ok := crop(win, win, 40, 20,
			domainpreferences.WallpaperFillPlain, anchor, false, false)
		if !ok {
			t.Fatalf("anchor %d reported no intersection", anchor)
		}
		assertRect(t, "src", src, ui.Rect{X: 0, Y: 0, W: 40, H: 20})
		assertRect(t, "dst", dst, ui.Rect{X: offset[0], Y: offset[1], W: 40, H: 20})
		if opts.FlipX || opts.FlipY {
			t.Fatalf("anchor %d unexpected flips: %+v", anchor, opts)
		}
	}
}

// TestCropScaleCropsEachAxis proves Scale covers the window: the overflow is
// split by the anchor and the source samples only the visible part.
func TestCropScaleCropsEachAxis(t *testing.T) {
	// Wider than the window: the left, center, and right anchors sample
	// 0..200, 50..250, and 100..300 of a 300-wide source.
	wide := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	for anchor, sampleX := range map[int]float32{
		domainpreferences.WallpaperAnchorLeft:   0,
		domainpreferences.WallpaperAnchorCenter: 50,
		domainpreferences.WallpaperAnchorRight:  100,
	} {
		src, dst, _, ok := crop(wide, wide, 300, 100,
			domainpreferences.WallpaperFillScale, anchor, false, false)
		if !ok {
			t.Fatalf("anchor %d reported no intersection", anchor)
		}
		assertRect(t, "wide src", src, ui.Rect{X: sampleX, Y: 0, W: 200, H: 100})
		assertRect(t, "wide dst", dst, ui.Rect{X: 0, Y: 0, W: 200, H: 100})
	}

	// Taller than the window: the top, center, and bottom anchors sample
	// 0..200, 50..250, and 100..300 of a 300-high source.
	tall := ui.Rect{X: 0, Y: 0, W: 100, H: 200}
	for anchor, sampleY := range map[int]float32{
		domainpreferences.WallpaperAnchorTop:    0,
		domainpreferences.WallpaperAnchorCenter: 50,
		domainpreferences.WallpaperAnchorBottom: 100,
	} {
		src, dst, _, ok := crop(tall, tall, 100, 300,
			domainpreferences.WallpaperFillScale, anchor, false, false)
		if !ok {
			t.Fatalf("anchor %d reported no intersection", anchor)
		}
		assertRect(t, "tall src", src, ui.Rect{X: 0, Y: sampleY, W: 100, H: 200})
		assertRect(t, "tall dst", dst, ui.Rect{X: 0, Y: 0, W: 100, H: 200})
	}

	// A square image covers a wider window with a vertical overflow, so a box
	// at the top shows the top half at 2x.
	win := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	box := ui.Rect{X: 0, Y: 0, W: 50, H: 40}
	src, dst, _, ok := crop(win, box, 100, 100,
		domainpreferences.WallpaperFillScale, domainpreferences.WallpaperAnchorCenter, false, false)
	if !ok {
		t.Fatal("square cover reported no intersection")
	}
	assertRect(t, "cover src", src, ui.Rect{X: 0, Y: 25, W: 25, H: 20})
	assertRect(t, "cover dst", dst, ui.Rect{X: 0, Y: 0, W: 50, H: 40})
}

// TestCropFlipTable covers no flip, each axis, and both at once.
func TestCropFlipTable(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	box := ui.Rect{X: 10, Y: 10, W: 30, H: 20}
	tests := []struct {
		name         string
		flipH, flipV bool
		src          ui.Rect
		optX, optY   bool
	}{
		{"none", false, false, ui.Rect{X: 10, Y: 10, W: 30, H: 20}, false, false},
		{"horizontal", true, false, ui.Rect{X: 60, Y: 10, W: 30, H: 20}, true, false},
		{"vertical", false, true, ui.Rect{X: 10, Y: 20, W: 30, H: 20}, false, true},
		{"both", true, true, ui.Rect{X: 60, Y: 20, W: 30, H: 20}, true, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			src, dst, opts, ok := crop(win, box, 100, 50,
				domainpreferences.WallpaperFillPlain, domainpreferences.WallpaperAnchorTopLeft,
				test.flipH, test.flipV)
			if !ok {
				t.Fatal("flip crop reported no intersection")
			}
			assertRect(t, "src", src, test.src)
			assertRect(t, "dst", dst, ui.Rect{X: 10, Y: 10, W: 30, H: 20})
			if opts.FlipX != test.optX || opts.FlipY != test.optY {
				t.Fatalf("options = %+v", opts)
			}
		})
	}
}

// TestCropEmptyIntersections checks both a box beside and a box above the
// image.
func TestCropEmptyIntersections(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	tests := []struct {
		name   string
		box    ui.Rect
		anchor int
	}{
		{"beside", ui.Rect{X: 0, Y: 0, W: 50, H: 40}, domainpreferences.WallpaperAnchorRight},
		{"below", ui.Rect{X: 0, Y: 0, W: 50, H: 40}, domainpreferences.WallpaperAnchorBottom},
		{"outside the window", ui.Rect{X: 300, Y: 0, W: 50, H: 40}, domainpreferences.WallpaperAnchorTopLeft},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, _, _, ok := crop(win, test.box, 40, 20,
				domainpreferences.WallpaperFillPlain, test.anchor, false, false); ok {
				t.Fatal("an empty intersection reported a crop")
			}
		})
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
