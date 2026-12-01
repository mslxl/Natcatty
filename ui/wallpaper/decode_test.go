package wallpaper

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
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

// encodeTestGIF encodes full-canvas solid frames with the given centisecond
// delays through the standard library encoder.
func encodeTestGIF(t *testing.T, width, height int, colors []color.RGBA, delayCS []int) []byte {
	t.Helper()
	palette := make(color.Palette, len(colors))
	frames := make([]*image.Paletted, len(colors))
	for i, c := range colors {
		palette[i] = c
		frame := image.NewPaletted(image.Rect(0, 0, width, height), palette)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				frame.SetColorIndex(x, y, uint8(i))
			}
		}
		frames[i] = frame
	}
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, &gif.GIF{Image: frames, Delay: delayCS}); err != nil {
		t.Fatalf("encode GIF: %v", err)
	}
	return encoded.Bytes()
}

// TestDecodeAnimatedGIF decodes real GIF frames into independent canvases:
// every frame keeps its own pixels after the whole decode, and each delay
// arrives with it.
func TestDecodeAnimatedGIF(t *testing.T) {
	wantFrames := []image.Image{
		solidFrame(6, 4, color.NRGBA{R: 0xff, A: 0xff}),
		solidFrame(6, 4, color.NRGBA{G: 0xff, A: 0xff}),
		solidFrame(6, 4, color.NRGBA{B: 0xff, A: 0xff}),
	}
	encoded := encodeTestGIF(t, 6, 4,
		[]color.RGBA{{R: 0xff, A: 0xff}, {G: 0xff, A: 0xff}, {B: 0xff, A: 0xff}},
		[]int{4, 7, 11})
	got, err := DecodeAnimatedGIF(encoded)
	if err != nil {
		t.Fatalf("DecodeAnimatedGIF: %v", err)
	}
	if len(got.Frames) != len(wantFrames) {
		t.Fatalf("frames = %d, want %d", len(got.Frames), len(wantFrames))
	}
	for i, want := range wantFrames {
		// The decoder composites every frame over one shared canvas; the
		// adapter must have copied each one, or the first two would now show
		// the last frame's blue.
		assertFrame(t, got.Frames[i], want.(*image.NRGBA), 0)
		wantDelay := time.Duration([]int{40, 70, 110}[i]) * time.Millisecond
		if got.Delays[i] != wantDelay {
			t.Errorf("frame %d delay = %v, want %v", i, got.Delays[i], wantDelay)
		}
	}
}

// writeAPNGChunk writes one PNG chunk with the valid CRC the MyGo decoder
// reads.
func writeAPNGChunk(b *bytes.Buffer, kind string, data []byte) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data)))
	b.Write(length[:])
	b.WriteString(kind)
	b.Write(data)
	crc := crc32.NewIEEE()
	crc.Write([]byte(kind))
	crc.Write(data)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	b.Write(sum[:])
}

// encodeTestAPNG writes a valid RGBA APNG: an fcTL and its pixel data per
// frame, the first frame in IDAT and the rest in fdAT.
func encodeTestAPNG(t *testing.T, frames []*image.NRGBA, delays [][2]uint16) []byte {
	t.Helper()
	bounds := frames[0].Bounds()
	var b bytes.Buffer
	b.Write([]byte("\x89PNG\r\n\x1a\n"))
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, uint32(bounds.Dx()))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(bounds.Dy()))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	writeAPNGChunk(&b, "IHDR", ihdr)
	actl := make([]byte, 8)
	binary.BigEndian.PutUint32(actl, uint32(len(frames)))
	writeAPNGChunk(&b, "acTL", actl)

	sequence := uint32(0)
	for i, frame := range frames {
		control := make([]byte, 26)
		binary.BigEndian.PutUint32(control, sequence)
		sequence++
		binary.BigEndian.PutUint32(control[4:], uint32(bounds.Dx()))
		binary.BigEndian.PutUint32(control[8:], uint32(bounds.Dy()))
		binary.BigEndian.PutUint16(control[20:], delays[i][0])
		binary.BigEndian.PutUint16(control[22:], delays[i][1])
		writeAPNGChunk(&b, "fcTL", control)

		var raw bytes.Buffer
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			raw.WriteByte(0) // filter: none
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				c := frame.NRGBAAt(x, y)
				raw.Write([]byte{c.R, c.G, c.B, c.A})
			}
		}
		var compressed bytes.Buffer
		writer := zlib.NewWriter(&compressed)
		if _, err := writer.Write(raw.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			writeAPNGChunk(&b, "IDAT", compressed.Bytes())
			continue
		}
		payload := make([]byte, 4)
		binary.BigEndian.PutUint32(payload, sequence)
		sequence++
		payload = append(payload, compressed.Bytes()...)
		writeAPNGChunk(&b, "fdAT", payload)
	}
	writeAPNGChunk(&b, "IEND", nil)
	return b.Bytes()
}

// TestDecodeAnimatedAPNG decodes real APNG frames into independent canvases
// with their own delays; a zero denominator means hundredths of a second and a
// zero delay gets the 100 ms floor.
func TestDecodeAnimatedAPNG(t *testing.T) {
	wantFrames := []*image.NRGBA{
		solidFrame(5, 4, color.NRGBA{R: 0xff, A: 0xff}),
		solidFrame(5, 4, color.NRGBA{G: 0xff, A: 0xff}),
		solidFrame(5, 4, color.NRGBA{B: 0xff, A: 0xff}),
	}
	encoded := encodeTestAPNG(t, wantFrames, [][2]uint16{
		{4, 100},
		{7, 100},
		{0, 0},
	})
	got, err := DecodeAnimatedAPNG(encoded)
	if err != nil {
		t.Fatalf("DecodeAnimatedAPNG: %v", err)
	}
	if len(got.Frames) != len(wantFrames) {
		t.Fatalf("frames = %d, want %d", len(got.Frames), len(wantFrames))
	}
	wantDelays := []time.Duration{40 * time.Millisecond, 70 * time.Millisecond, 100 * time.Millisecond}
	for i, want := range wantFrames {
		assertFrame(t, got.Frames[i], want, 0)
		if got.Delays[i] != wantDelays[i] {
			t.Errorf("frame %d delay = %v, want %v", i, got.Delays[i], wantDelays[i])
		}
	}

	// A truncated file is an error, never a partial animation. The cut lands
	// inside the last fdAT, whose declared length then runs past the data.
	if _, err := DecodeAnimatedAPNG(encoded[:len(encoded)-20]); err == nil {
		t.Fatal("a truncated APNG decoded")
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
