package wallpaper

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testGIFFrame is one frame of a hand-built GIF: its graphic-control delay in
// centiseconds (zero for one the file gives none) and its image rectangle.
type testGIFFrame struct {
	delay  int
	width  int
	height int
}

// testGIF builds a GIF whose block structure a pre-scan can walk. The LZW
// payload is one byte: the import scan never decodes it, so the frames only
// need their descriptors and delays.
func testGIF(width, height int, frames []testGIFFrame) []byte {
	var b bytes.Buffer
	b.WriteString("GIF89a")
	_ = binary.Write(&b, binary.LittleEndian, uint16(width))
	_ = binary.Write(&b, binary.LittleEndian, uint16(height))
	b.Write([]byte{0x00, 0x00, 0x00}) // no global color table, background, aspect
	for _, frame := range frames {
		// Graphic control extension: packed, delay, transparent index, end.
		b.Write([]byte{0x21, 0xF9, 0x04, 0x00})
		_ = binary.Write(&b, binary.LittleEndian, uint16(frame.delay))
		b.Write([]byte{0x00, 0x00})
		// Image descriptor: left, top, width, height, no local color table.
		b.WriteByte(0x2C)
		_ = binary.Write(&b, binary.LittleEndian, uint16(0))
		_ = binary.Write(&b, binary.LittleEndian, uint16(0))
		_ = binary.Write(&b, binary.LittleEndian, uint16(frame.width))
		_ = binary.Write(&b, binary.LittleEndian, uint16(frame.height))
		b.WriteByte(0x00)
		// LZW minimum code size, one data sub-block, end of image data.
		b.Write([]byte{0x02, 0x01, 0x00, 0x00})
	}
	b.WriteByte(0x3B)
	return b.Bytes()
}

// testAPNGFrame is one fcTL of a hand-built APNG: its canvas and delay
// numerator and denominator in seconds.
type testAPNGFrame struct {
	width, height      int
	delayNum, delayDen uint16
}

// testAPNG builds an APNG with the chunk structure the pre-scan walks. The
// pixel data is empty; the scan never decodes it.
func testAPNG(width, height, declared int, frames []testAPNGFrame) []byte {
	var b bytes.Buffer
	b.Write(pngSignature)
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(height))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	writeTestChunk(&b, "IHDR", ihdr)

	actl := make([]byte, 8)
	binary.BigEndian.PutUint32(actl, uint32(declared))
	writeTestChunk(&b, "acTL", actl)

	sequence := uint32(0)
	for i, frame := range frames {
		fcTL := make([]byte, 26)
		binary.BigEndian.PutUint32(fcTL, sequence)
		sequence++
		binary.BigEndian.PutUint32(fcTL[4:], uint32(frame.width))
		binary.BigEndian.PutUint32(fcTL[8:], uint32(frame.height))
		binary.BigEndian.PutUint16(fcTL[20:], frame.delayNum)
		binary.BigEndian.PutUint16(fcTL[22:], frame.delayDen)
		writeTestChunk(&b, "fcTL", fcTL)
		if i == 0 {
			writeTestChunk(&b, "IDAT", nil)
			continue
		}
		fdat := make([]byte, 4)
		binary.BigEndian.PutUint32(fdat, sequence)
		sequence++
		writeTestChunk(&b, "fdAT", fdat)
	}
	writeTestChunk(&b, "IEND", nil)
	return b.Bytes()
}

// writeTestChunk writes one PNG chunk with a valid header and a placeholder
// CRC; the pre-scan reads lengths and never checks it.
func writeTestChunk(b *bytes.Buffer, kind string, data []byte) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(data)))
	b.WriteString(kind)
	b.Write(data)
	b.Write([]byte{0, 0, 0, 0})
}

// writeAnimatedSource writes data to a temporary source file.
func writeAnimatedSource(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportDescribesAnimatedGIF(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	data := testGIF(4, 3, []testGIFFrame{
		{delay: 4, width: 4, height: 3},
		{delay: 7, width: 4, height: 3},
		{delay: 11, width: 4, height: 3},
	})
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := MediaInfo{
		Kind: MediaAnimated, Width: 4, Height: 3, Frames: 3,
		Duration: 220 * time.Millisecond, Pixels: 3 * 4 * 3,
	}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
	if result.Name != contentName(data, "gif") {
		t.Fatalf("name = %q, want the GIF content name", result.Name)
	}
	described, problem, err := svc.Describe(result.Name)
	if err != nil || problem != ProblemNone || described != want {
		t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, want)
	}
	assertNoTemps(t, dir)
}

// A GIF frame with no graphic control, a zero delay, or a one-centisecond
// delay shows for 100 ms, as browsers and the MyGo decoder show it.
func TestGIFDelaysFallBackToOneHundredMilliseconds(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	data := testGIF(2, 2, []testGIFFrame{
		{delay: 0, width: 2, height: 2},
		{delay: 1, width: 2, height: 2},
		{delay: 25, width: 2, height: 2},
	})
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	if want := 100*time.Millisecond + 100*time.Millisecond + 250*time.Millisecond; result.Info.Duration != want {
		t.Fatalf("duration = %v, want %v", result.Info.Duration, want)
	}
}

// A one-frame GIF is still animated media: it plays as a clip of one frame,
// and the pre-scan charges that frame.
func TestSingleFrameGIFIsAnimated(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	result, problem, err := svc.Import(writeAnimatedSource(t, testGIF(3, 2, []testGIFFrame{{delay: 4, width: 3, height: 2}})))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := MediaInfo{
		Kind: MediaAnimated, Width: 3, Height: 2, Frames: 1,
		Duration: 40 * time.Millisecond, Pixels: 6,
	}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
}

func TestImportDescribesAnimatedAPNG(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	data := testAPNG(5, 4, 3, []testAPNGFrame{
		{width: 5, height: 4, delayNum: 4, delayDen: 100},
		{width: 5, height: 4, delayNum: 7, delayDen: 100},
		// A denominator of zero means hundredths of a second.
		{width: 5, height: 4, delayNum: 11, delayDen: 0},
	})
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := MediaInfo{
		Kind: MediaAnimated, Width: 5, Height: 4, Frames: 3,
		Duration: 220 * time.Millisecond, Pixels: 3 * 5 * 4,
	}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
	if result.Name != contentName(data, "apng") {
		t.Fatalf("name = %q, want the APNG content name", result.Name)
	}
	described, problem, err := svc.Describe(result.Name)
	if err != nil || problem != ProblemNone || described != want {
		t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, want)
	}
}

// The acTL frame count is authoritative (a default image may have no fcTL),
// but the scan counts fcTL chunks too: a file whose header under-reports its
// frames is charged the larger count.
func TestAPNGFrameCountIsTheLargerOfTheHeaderAndFrameControls(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), Limits{})
	data := testAPNG(2, 2, 1, []testAPNGFrame{
		{width: 2, height: 2, delayNum: 4, delayDen: 100},
		{width: 2, height: 2, delayNum: 4, delayDen: 100},
		{width: 2, height: 2, delayNum: 4, delayDen: 100},
	})
	result, problem, err := svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	if result.Info.Frames != 3 {
		t.Fatalf("frames = %d, want the 3 frame controls", result.Info.Frames)
	}
	if result.Info.Pixels != 3*4 {
		t.Fatalf("pixels = %d, want 3 frames charged", result.Info.Pixels)
	}

	// The header count is authoritative when it over-reports.
	data = testAPNG(2, 2, 3, []testAPNGFrame{
		{width: 2, height: 2, delayNum: 4, delayDen: 100},
		{width: 2, height: 2, delayNum: 4, delayDen: 100},
	})
	result, problem, err = svc.Import(writeAnimatedSource(t, data))
	if err != nil || problem != ProblemNone {
		t.Fatalf("header-heavy Import = %+v, %q, %v", result, problem, err)
	}
	if result.Info.Frames != 3 {
		t.Fatalf("header-heavy frames = %d, want the 3 declared", result.Info.Frames)
	}
}

func TestAnimatedImportEnforcesSideCaps(t *testing.T) {
	cases := []struct {
		name   string
		limits Limits
		data   []byte
		ok     bool
		width  int
	}{
		{"desktop exact", Limits{}, testGIF(2048, 8, []testGIFFrame{{delay: 4, width: 2048, height: 8}}), true, 2048},
		{"desktop over", Limits{}, testGIF(2049, 8, []testGIFFrame{{delay: 4, width: 2049, height: 8}}), false, 0},
		{"desktop apng over", Limits{}, testAPNG(2049, 8, 1, []testAPNGFrame{{width: 2049, height: 8, delayNum: 4, delayDen: 100}}), false, 0},
		{"phone exact", Limits{Phone: true}, testGIF(1080, 8, []testGIFFrame{{delay: 4, width: 1080, height: 8}}), true, 1080},
		{"phone over", Limits{Phone: true}, testGIF(1081, 8, []testGIFFrame{{delay: 4, width: 1081, height: 8}}), false, 0},
		{"phone apng over", Limits{Phone: true}, testAPNG(1081, 8, 1, []testAPNGFrame{{width: 1081, height: 8, delayNum: 4, delayDen: 100}}), false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), c.limits)
			result, problem, err := svc.Import(writeAnimatedSource(t, c.data))
			if c.ok {
				if err != nil || problem != ProblemNone {
					t.Fatalf("Import = %+v, %q, %v", result, problem, err)
				}
				if result.Info.Width != c.width {
					t.Fatalf("width = %d, want %d", result.Info.Width, c.width)
				}
				return
			}
			if err != nil || problem != ProblemDimension {
				t.Fatalf("Import = %q, %v, want %q", problem, err, ProblemDimension)
			}
		})
	}
}

// The frame budget is frames × canvas: the exact budget imports, one more GIF
// frame or one more APNG fcTL does not, and an over-reporting acTL is refused
// before the copy.
func TestAnimatedImportEnforcesFrameBudgetBoundaries(t *testing.T) {
	desktopCanvas := 2048 * 1024
	desktopMax := int(MaxDesktopAnimatedPixels) / desktopCanvas // 128
	phoneCanvas := 1080 * 1024
	phoneMax := int(MaxPhoneAnimatedPixels) / phoneCanvas // 57

	gifFrames := func(count int) []testGIFFrame {
		frames := make([]testGIFFrame, count)
		for i := range frames {
			frames[i] = testGIFFrame{delay: 4, width: 1, height: 1}
		}
		return frames
	}
	apngFrames := func(count int) []testAPNGFrame {
		frames := make([]testAPNGFrame, count)
		for i := range frames {
			frames[i] = testAPNGFrame{width: 1, height: 1, delayNum: 4, delayDen: 100}
		}
		return frames
	}
	cases := []struct {
		name   string
		limits Limits
		data   []byte
		ok     bool
		frames int
	}{
		{
			name: "desktop gif exact", limits: Limits{},
			data: testGIF(2048, 1024, gifFrames(desktopMax)), ok: true, frames: desktopMax,
		},
		{
			name: "desktop gif over", limits: Limits{},
			data: testGIF(2048, 1024, gifFrames(desktopMax+1)),
		},
		{
			name: "desktop apng exact", limits: Limits{},
			data: testAPNG(2048, 1024, desktopMax, apngFrames(desktopMax)), ok: true, frames: desktopMax,
		},
		{
			name: "desktop apng over", limits: Limits{},
			data: testAPNG(2048, 1024, desktopMax+1, apngFrames(1)),
		},
		{
			name: "desktop apng under-reported", limits: Limits{},
			data: testAPNG(2048, 1024, 1, apngFrames(desktopMax+1)),
		},
		{
			name: "phone gif exact", limits: Limits{Phone: true},
			data: testGIF(1080, 1024, gifFrames(phoneMax)), ok: true, frames: phoneMax,
		},
		{
			name: "phone gif over", limits: Limits{Phone: true},
			data: testGIF(1080, 1024, gifFrames(phoneMax+1)),
		},
		{
			name: "phone apng exact", limits: Limits{Phone: true},
			data: testAPNG(1080, 1024, phoneMax, apngFrames(phoneMax)), ok: true, frames: phoneMax,
		},
		{
			name: "phone apng over", limits: Limits{Phone: true},
			data: testAPNG(1080, 1024, phoneMax+1, apngFrames(1)),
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
}

// An animated source is refused by its stat size before the copy; a file at
// exactly the cap still imports. The GIF trailer precedes the padding, so the
// pre-scan never walks it.
func TestAnimatedImportEnforcesFileSizeCaps(t *testing.T) {
	smallGIF := testGIF(2, 2, []testGIFFrame{{delay: 4, width: 2, height: 2}})
	cases := []struct {
		name   string
		limits Limits
		cap    int64
	}{
		{"desktop", Limits{}, MaxDesktopAnimatedFileBytes},
		{"phone", Limits{Phone: true}, MaxPhoneAnimatedFileBytes},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			exact := writeAnimatedSource(t, smallGIF)
			if err := os.Truncate(exact, c.cap); err != nil {
				t.Fatal(err)
			}
			svc := NewService(filepath.Join(t.TempDir(), "wallpapers"), c.limits)
			result, problem, err := svc.Import(exact)
			if err != nil || problem != ProblemNone {
				t.Fatalf("Import at the cap = %+v, %q, %v", result, problem, err)
			}
			if result.Info.Frames != 1 || result.Info.Kind != MediaAnimated {
				t.Fatalf("info = %+v, want one animated frame", result.Info)
			}

			over := writeAnimatedSource(t, smallGIF)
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

func TestAnimatedImportRejectsCorruptStructures(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"gif without frames", testGIF(2, 2, nil)},
		{"gif truncated", testGIF(2, 2, []testGIFFrame{{delay: 4, width: 2, height: 2}})[:20]},
		{"gif bad block", append(testGIF(2, 2, []testGIFFrame{{delay: 4, width: 2, height: 2}})[:13], 0x6C)},
		{"apng without frame controls", testAPNG(2, 2, 1, nil)},
		{"apng truncated", testAPNG(2, 2, 1, []testAPNGFrame{{width: 2, height: 2, delayNum: 4, delayDen: 100}})[:60]},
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
