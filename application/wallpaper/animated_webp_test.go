package wallpaper

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testWebPContainer builds an animated WebP container without pixel data: a
// VP8X with the animation flag, an ANIM chunk, and one ANMF per delay. The
// pre-scan walks exactly these chunks, so this fixture proves the frame count
// and canvas are read before any decode: the pixels are not there to decode.
func testWebPContainer(width, height int, delays []int) []byte {
	var body bytes.Buffer

	vp8x := make([]byte, 10)
	vp8x[0] = 0x02 // animation
	put24(vp8x[4:], width-1)
	put24(vp8x[7:], height-1)
	writeTestWebPChunk(&body, "VP8X", vp8x)

	// Background color and loop count; the scan never reads them.
	writeTestWebPChunk(&body, "ANIM", make([]byte, 6))

	for _, delay := range delays {
		frame := make([]byte, 16)
		put24(frame[6:], 0) // frame width - 1
		put24(frame[9:], 0) // frame height - 1
		put24(frame[12:], delay)
		writeTestWebPChunk(&body, "ANMF", frame)
	}

	return testWebPRiff(body.Bytes())
}

// testWebPRiff wraps chunks in a RIFF/WEBP container with the declared size.
func testWebPRiff(chunks []byte) []byte {
	data := []byte("RIFF")
	data = binary.LittleEndian.AppendUint32(data, uint32(4+len(chunks)))
	data = append(data, "WEBP"...)
	return append(data, chunks...)
}

// writeTestWebPChunk writes one RIFF chunk, padded to an even size as the
// format requires.
func writeTestWebPChunk(b *bytes.Buffer, kind string, data []byte) {
	b.WriteString(kind)
	_ = binary.Write(b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	if len(data)%2 != 0 {
		b.WriteByte(0)
	}
}

// A still WebP is described from its header and stays still media; a
// non-animated VP8X header is not an animation.
func TestImportDescribesStillWebP(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	data := webPVP8XBytes(7, 5)
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := MediaInfo{Kind: MediaStill, Width: 7, Height: 5, Frames: 1, Pixels: 35}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
	if result.Name != contentName(data, "webp") {
		t.Fatalf("name = %q, want the WebP content name", result.Name)
	}
	described, problem, err := svc.Describe(result.Name)
	if err != nil || problem != ProblemNone || described != want {
		t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, want)
	}
}

// An animated WebP is detected from the VP8X animation flag; its canvas comes
// from VP8X and its frames from the ANMF chunks, all before any decode.
func TestImportDescribesAnimatedWebP(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	data := testWebPContainer(6, 4, []int{40, 70, 110})
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := MediaInfo{
		Kind: MediaAnimated, Width: 6, Height: 4, Frames: 3,
		Duration: 220 * time.Millisecond, Pixels: 3 * 6 * 4,
	}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
	if result.Name != contentName(data, "webp") {
		t.Fatalf("name = %q, want the WebP content name", result.Name)
	}
	described, problem, err := svc.Describe(result.Name)
	if err != nil || problem != ProblemNone || described != want {
		t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, want)
	}
	assertNoTemps(t, dir)
}

// The VP8X animation flag alone classifies the file as animated media: the
// canvas comes from VP8X and the frame count is left to the post-copy scan.
func TestWebPAnimationFlagDetectsAnimatedMedia(t *testing.T) {
	var body bytes.Buffer
	vp8x := make([]byte, 10)
	vp8x[0] = 0x02 // animation
	put24(vp8x[4:], 5)
	put24(vp8x[7:], 3)
	writeTestWebPChunk(&body, "VP8X", vp8x)

	format, problem := sniffMedia(testWebPRiff(body.Bytes()))
	if problem != ProblemNone {
		t.Fatalf("sniff = %q, want a valid header", problem)
	}
	want := mediaFormat{ext: "webp", kind: MediaAnimated, width: 6, height: 4}
	if format != want {
		t.Fatalf("format = %+v, want %+v", format, want)
	}
}

// A zero duration shows for the player's 100 ms fallback, as a GIF's does, so
// the pre-scan's duration matches playback.
func TestWebPZeroDelayFallsBackToOneHundredMilliseconds(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	result, problem, err := svc.Import(writeAnimatedSource(t, testWebPContainer(2, 2, []int{0, 25})))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	if want := 125 * time.Millisecond; result.Info.Duration != want {
		t.Fatalf("duration = %v, want %v", result.Info.Duration, want)
	}
}

// The animated-WebP caps are format-specific: they are smaller than the GIF
// and APNG caps on the same platform, so a container that a GIF admits is
// refused as a WebP.
func TestAnimatedWebPPixelBudgetBoundaries(t *testing.T) {
	delays := func(count int) []int {
		list := make([]int, count)
		for i := range list {
			list[i] = 40
		}
		return list
	}
	desktopCanvas := 2048 * 1024
	desktopMax := int(MaxDesktopAnimatedWebPPixels) / desktopCanvas // 16
	phoneCanvas := 1080 * 1024
	phoneMax := int(MaxPhoneAnimatedWebPPixels) / phoneCanvas // 11

	cases := []struct {
		name   string
		limits Limits
		data   []byte
		ok     bool
		frames int
	}{
		{
			name: "desktop exact", limits: Limits{},
			data: testWebPContainer(2048, 1024, delays(desktopMax)), ok: true, frames: desktopMax,
		},
		{
			name: "desktop over", limits: Limits{},
			data: testWebPContainer(2048, 1024, delays(desktopMax+1)),
		},
		{
			name: "phone exact", limits: Limits{Phone: true},
			data: testWebPContainer(1080, 1024, delays(phoneMax)), ok: true, frames: phoneMax,
		},
		{
			name: "phone over", limits: Limits{Phone: true},
			data: testWebPContainer(1080, 1024, delays(phoneMax+1)),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc := NewService(dir, c.limits)
			result, problem, err := svc.Import(writeAnimatedSource(t, c.data))
			if c.ok {
				if err != nil || problem != ProblemNone {
					t.Fatalf("Import = %+v, %q, %v", result, problem, err)
				}
				if result.Info.Frames != c.frames {
					t.Fatalf("frames = %d, want %d", result.Info.Frames, c.frames)
				}
				wantPixels := int64(c.frames) * int64(result.Info.Width) * int64(result.Info.Height)
				if result.Info.Pixels != wantPixels {
					t.Fatalf("pixels = %d, want %d", result.Info.Pixels, wantPixels)
				}
				return
			}
			if err != nil || problem != ProblemAnimationBudget {
				t.Fatalf("Import = %q, %v, want %q", problem, err, ProblemAnimationBudget)
			}
			if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) != 0 {
				t.Fatalf("a rejected import left files: %v", entryNames(entries))
			}
		})
	}

	// The same desktop canvas and one more frame than the WebP budget imports
	// as a GIF: the difference is the media kind, not a copy-pasted rule.
	gifFrames := make([]testGIFFrame, desktopMax+1)
	for i := range gifFrames {
		gifFrames[i] = testGIFFrame{delay: 4, width: 1, height: 1}
	}
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	result, problem, err := svc.Import(writeAnimatedSource(t, testGIF(2048, 1024, gifFrames)))
	if err != nil || problem != ProblemNone {
		t.Fatalf("the same frame count as a GIF: %+v, %q, %v", result, problem, err)
	}
	if result.Info.Frames != desktopMax+1 {
		t.Fatalf("gif frames = %d, want %d", result.Info.Frames, desktopMax+1)
	}
}

func TestAnimatedWebPSideCaps(t *testing.T) {
	cases := []struct {
		name   string
		limits Limits
		data   []byte
		ok     bool
		width  int
	}{
		{"desktop exact", Limits{}, testWebPContainer(2048, 8, []int{40, 70}), true, 2048},
		{"desktop over", Limits{}, testWebPContainer(2049, 8, []int{40, 70}), false, 0},
		{"phone exact", Limits{Phone: true}, testWebPContainer(1080, 8, []int{40, 70}), true, 1080},
		{"phone over", Limits{Phone: true}, testWebPContainer(1081, 8, []int{40, 70}), false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc := NewService(dir, c.limits)
			result, problem, err := svc.Import(writeAnimatedSource(t, c.data))
			if c.ok {
				if err != nil || problem != ProblemNone {
					t.Fatalf("Import = %+v, %q, %v", result, problem, err)
				}
				if result.Info.Width != c.width || result.Info.Kind != MediaAnimated {
					t.Fatalf("info = %+v, want an animated %d px WebP", result.Info, c.width)
				}
				return
			}
			if err != nil || problem != ProblemDimension {
				t.Fatalf("Import = %q, %v, want %q", problem, err, ProblemDimension)
			}
		})
	}

	// A still WebP may be wider: its static cap is 8192 px, not the animated
	// WebP cap. This proves the animated caps are selected by media kind.
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	result, problem, err := svc.Import(writeAnimatedSource(t, webPVP8XBytes(3000, 8)))
	if err != nil || problem != ProblemNone {
		t.Fatalf("a wide still WebP: %+v, %q, %v", result, problem, err)
	}
	if result.Info.Kind != MediaStill || result.Info.Width != 3000 {
		t.Fatalf("still info = %+v, want a 3000 px still", result.Info)
	}
}

// An animated WebP is refused by its stat size before the copy; a file at
// exactly the cap still imports. The trailing zeros past the RIFF size are not
// walked, so the pre-scan sees only the real chunks.
func TestAnimatedWebPFileSizeCaps(t *testing.T) {
	small := testWebPContainer(2, 2, []int{40, 70})
	cases := []struct {
		name   string
		limits Limits
		cap    int64
	}{
		{"desktop", Limits{}, MaxDesktopAnimatedWebPFileBytes},
		{"phone", Limits{Phone: true}, MaxPhoneAnimatedWebPFileBytes},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			exact := writeAnimatedSource(t, small)
			if err := os.Truncate(exact, c.cap); err != nil {
				t.Fatal(err)
			}
			svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), c.limits)
			result, problem, err := svc.Import(exact)
			if err != nil || problem != ProblemNone {
				t.Fatalf("Import at the cap = %+v, %q, %v", result, problem, err)
			}
			if result.Info.Frames != 2 || result.Info.Kind != MediaAnimated {
				t.Fatalf("info = %+v, want two animated frames", result.Info)
			}

			over := writeAnimatedSource(t, small)
			if err := os.Truncate(over, c.cap+1); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc = NewService(dir, c.limits)
			if _, problem, err := svc.Import(over); err != nil || problem != ProblemTooLarge {
				t.Fatalf("Import over the cap = %q, %v, want %q", problem, err, ProblemTooLarge)
			}
			if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) != 0 {
				t.Fatalf("an oversized import left files: %v", entryNames(entries))
			}
		})
	}
}

func TestAnimatedWebPImportRejectsCorruptStructures(t *testing.T) {
	valid := testWebPContainer(4, 4, []int{40, 70})
	shortANMF := testWebPContainer(4, 4, []int{40})
	if i := bytes.Index(shortANMF, []byte("ANMF")); i >= 0 {
		binary.LittleEndian.PutUint32(shortANMF[i+4:], 8) // payload shorter than a frame header
	}
	cases := []struct {
		name string
		data []byte
	}{
		{"no frames", testWebPContainer(4, 4, nil)},
		{"truncated header", valid[:20]},
		{"truncated frame data", valid[:len(valid)-10]},
		{"short frame header", shortANMF},
		{"ANIM without VP8X", testWebPRiff(func() []byte {
			var b bytes.Buffer
			writeTestWebPChunk(&b, "ANIM", make([]byte, 6))
			return b.Bytes()
		}())},
		{"ANIM under a clear flag", testWebPRiff(func() []byte {
			var b bytes.Buffer
			vp8x := make([]byte, 10) // the animation flag is clear
			put24(vp8x[4:], 3)
			put24(vp8x[7:], 1)
			writeTestWebPChunk(&b, "VP8X", vp8x)
			writeTestWebPChunk(&b, "ANIM", make([]byte, 6))
			return b.Bytes()
		}())},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc := NewService(dir, Limits{})
			if _, problem, err := svc.Import(writeAnimatedSource(t, c.data)); err != nil || problem != ProblemCorrupt {
				t.Fatalf("Import = %q, %v, want %q", problem, err, ProblemCorrupt)
			}
			if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) != 0 {
				t.Fatalf("a corrupt import left files: %v", entryNames(entries))
			}
		})
	}
}
