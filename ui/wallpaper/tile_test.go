package wallpaper

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// The nine anchors do not appear in a tile key, and neither does opacity: they
// are draw-time. The device size, display scale, file, and flips are the whole
// cache key.
func TestTileKeyIsDeviceSizeScaleFileAndFlips(t *testing.T) {
	win := ui.Rect{X: 0, Y: 0, W: 100, H: 50}
	block := domainpreferences.Wallpaper{File: "a.webp", Anchor: domainpreferences.WallpaperAnchorTopLeft}
	key := tileKeyFor(win, 1, block)
	if key != (tileKey{deviceW: 100, deviceH: 50, scale: 1, file: "a.webp"}) {
		t.Fatalf("key = %+v", key)
	}

	changedAnchor := block
	changedAnchor.Anchor = domainpreferences.WallpaperAnchorBottomRight
	changedAnchor.Opacity = 1
	if other := tileKeyFor(win, 1, changedAnchor); other != key {
		t.Fatalf("anchor or opacity changed the key: %+v vs %+v", other, key)
	}

	if other := tileKeyFor(win, 2, block); other.deviceW != 200 || other.deviceH != 100 || other.scale != 2 {
		t.Fatalf("scale 2 key = %+v", other)
	}
	// The same device size at another scale tiles differently, so the scale
	// itself is part of the key.
	if tileKeyFor(ui.Rect{W: 200, H: 100}, 1, block) == tileKeyFor(ui.Rect{W: 100, H: 50}, 2, block) {
		t.Fatal("a scale change with the same device size reused the key")
	}
	rounded := tileKeyFor(ui.Rect{W: 99.6, H: 50.4}, 1, block)
	if rounded.deviceW != 100 || rounded.deviceH != 50 {
		t.Fatalf("rounded key = %+v", rounded)
	}
	flipped := block
	flipped.FlipH = true
	if other := tileKeyFor(win, 1, flipped); other == key || !other.flipH {
		t.Fatalf("flip H key = %+v", other)
	}
	flipped.FlipV = true
	if other := tileKeyFor(win, 1, flipped); !other.flipV {
		t.Fatalf("flip V key = %+v", other)
	}
}

// TestComposeTilePatternAt1xAnd2x checks the precomposed pixels: one source
// pixel per DIP, repeated from the window origin, with flips baked in.
func TestComposeTilePatternAt1xAnd2x(t *testing.T) {
	red := color.RGBA{R: 220, G: 30, B: 30, A: 255}
	green := color.RGBA{R: 30, G: 220, B: 30, A: 255}
	blue := color.RGBA{R: 30, G: 30, B: 220, A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	source := image.NewRGBA(image.Rect(0, 0, 2, 2))
	source.SetRGBA(0, 0, red)
	source.SetRGBA(1, 0, green)
	source.SetRGBA(0, 1, blue)
	source.SetRGBA(1, 1, white)

	tests := []struct {
		name     string
		scale    float32
		flipH    bool
		flipV    bool
		expected [4][4]color.RGBA
	}{
		{
			name:  "1x",
			scale: 1,
			expected: [4][4]color.RGBA{
				{red, green, red, green},
				{blue, white, blue, white},
				{red, green, red, green},
				{blue, white, blue, white},
			},
		},
		{
			name:  "2x",
			scale: 2,
			expected: [4][4]color.RGBA{
				{red, red, green, green},
				{red, red, green, green},
				{blue, blue, white, white},
				{blue, blue, white, white},
			},
		},
		{
			name:  "2x flip H",
			scale: 2,
			flipH: true,
			expected: [4][4]color.RGBA{
				{green, green, red, red},
				{green, green, red, red},
				{white, white, blue, blue},
				{white, white, blue, blue},
			},
		},
		{
			name:  "2x flip V",
			scale: 2,
			flipV: true,
			expected: [4][4]color.RGBA{
				{blue, blue, white, white},
				{blue, blue, white, white},
				{red, red, green, green},
				{red, red, green, green},
			},
		},
		{
			name:  "2x both flips",
			scale: 2,
			flipH: true,
			flipV: true,
			expected: [4][4]color.RGBA{
				{white, white, blue, blue},
				{white, white, blue, blue},
				{green, green, red, red},
				{green, green, red, red},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			key := tileKey{deviceW: 4, deviceH: 4, scale: test.scale, file: "a.png", flipH: test.flipH, flipV: test.flipV}
			tile := composeTile(source, key)
			if tile.Rect.Dx() != 4 || tile.Rect.Dy() != 4 {
				t.Fatalf("tile size = %v", tile.Rect)
			}
			for y := 0; y < 4; y++ {
				for x := 0; x < 4; x++ {
					if got := tile.RGBAAt(x, y); got != test.expected[y][x] {
						t.Fatalf("%s pixel (%d,%d) = %v, want %v", test.name, x, y, got, test.expected[y][x])
					}
				}
			}
		})
	}
}

// A source with a non-zero origin (an image.SubImage) still tiles from its own
// top-left pixel.
func TestComposeTileSamplesTheSourceOrigin(t *testing.T) {
	full := image.NewRGBA(image.Rect(0, 0, 4, 4))
	full.SetRGBA(1, 1, color.RGBA{R: 10, G: 200, B: 30, A: 255})
	sub := full.SubImage(image.Rect(1, 1, 3, 3))
	tile := composeTile(sub, tileKey{deviceW: 2, deviceH: 2, scale: 1, file: "b.png"})
	if got := tile.RGBAAt(0, 0); got != (color.RGBA{R: 10, G: 200, B: 30, A: 255}) {
		t.Fatalf("first tile pixel = %v", got)
	}
}
