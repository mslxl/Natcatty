package wallpaper

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/gen2brain/webp"
)

// solidFrame returns an opaque frame filled with one color.
func solidFrame(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// requirePureGoWebP fails when the gen2brain decoder would load a system
// libwebp. The merge gate builds with -tags=nodynamic, which always selects
// the transpiled decoder.
func requirePureGoWebP(t *testing.T) {
	t.Helper()
	if err := webp.Dynamic(); err == nil {
		t.Fatal("the dynamic libwebp decoder is active; run the wallpaper tests with -tags=nodynamic")
	}
}

// assertFrame requires got to have want's bounds and, at every pixel, a color
// within tolerance of want's. Lossless PNG gives an exact copy.
func assertFrame(t *testing.T, got image.Image, want *image.NRGBA, tolerance int) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("bounds = %v, want %v", got.Bounds(), want.Bounds())
	}
	diff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	for y := want.Bounds().Min.Y; y < want.Bounds().Max.Y; y++ {
		for x := want.Bounds().Min.X; x < want.Bounds().Max.X; x++ {
			w := want.NRGBAAt(x, y)
			g := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA)
			if diff(g.R, w.R) > tolerance || diff(g.G, w.G) > tolerance || diff(g.B, w.B) > tolerance || diff(g.A, w.A) > 0 {
				t.Fatalf("pixel (%d,%d) = %v, want %v (tolerance %d)", x, y, g, w, tolerance)
			}
		}
	}
}

// TestDecodeStill covers every still format the Wallpaper import accepts. The
// WebP case is the one the merge gate tags nodynamic: it fails if the decoder
// would load a system libwebp instead of the pure-Go one.
func TestDecodeStill(t *testing.T) {
	src := solidFrame(8, 6, color.NRGBA{R: 0x33, G: 0x88, B: 0xcc, A: 0xff})
	cases := []struct {
		name      string
		encode    func(*bytes.Buffer, image.Image) error
		tolerance int
		pureGo    bool
	}{
		{"PNG", func(b *bytes.Buffer, m image.Image) error {
			return png.Encode(b, m)
		}, 0, false},
		{"JPEG", func(b *bytes.Buffer, m image.Image) error {
			return jpeg.Encode(b, m, &jpeg.Options{Quality: 100})
		}, 8, false},
		// The still decoder emits YUVA, so even a lossless file's RGB values
		// survive only within the YUV conversion's rounding.
		{"WebP", func(b *bytes.Buffer, m image.Image) error {
			return webp.Encode(b, m, webp.Options{Lossless: true, Exact: true})
		}, 16, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.pureGo {
				requirePureGoWebP(t)
			}

			var encoded bytes.Buffer
			if err := tc.encode(&encoded, src); err != nil {
				t.Fatalf("encode %s: %v", tc.name, err)
			}
			got, err := DecodeStill(encoded.Bytes())
			if err != nil {
				t.Fatalf("DecodeStill: %v", err)
			}
			assertFrame(t, got, src, tc.tolerance)
		})
	}
}

// TestDecodeAnimatedWebP encodes an animation in the test and decodes it
// through the same adapter ticket 20 will use: every frame must arrive at full
// canvas size with its own pixels and its own delay.
func TestDecodeAnimatedWebP(t *testing.T) {
	requirePureGoWebP(t)

	wantFrames := []image.Image{
		solidFrame(6, 4, color.NRGBA{R: 0xff, A: 0xff}),
		solidFrame(6, 4, color.NRGBA{G: 0xff, A: 0xff}),
		solidFrame(6, 4, color.NRGBA{B: 0xff, A: 0xff}),
	}
	wantDelays := []int{40, 70, 110}

	var encoded bytes.Buffer
	anim := &webp.WEBP{Image: wantFrames, Delay: wantDelays}
	if err := webp.EncodeAll(&encoded, anim, webp.Options{Lossless: true, Exact: true}); err != nil {
		t.Fatalf("encode animated WebP: %v", err)
	}

	got, err := DecodeAnimatedWebP(encoded.Bytes())
	if err != nil {
		t.Fatalf("DecodeAnimatedWebP: %v", err)
	}
	if len(got.Frames) != len(wantFrames) {
		t.Fatalf("frames = %d, want %d", len(got.Frames), len(wantFrames))
	}
	if len(got.Delays) != len(wantDelays) {
		t.Fatalf("delays = %d, want %d", len(got.Delays), len(wantDelays))
	}
	for i, want := range wantFrames {
		assertFrame(t, got.Frames[i], want.(*image.NRGBA), 0)
		if wantDelay := time.Duration(wantDelays[i]) * time.Millisecond; got.Delays[i] != wantDelay {
			t.Errorf("frame %d delay = %v, want %v", i, got.Delays[i], wantDelay)
		}
	}
}
