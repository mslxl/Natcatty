package wallpaper

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The MP4 probe tests build ISO-BMFF files box by box. The builders keep each
// case readable and let a test omit or corrupt exactly one part of the header.

func u16(v uint16) []byte {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return b[:]
}

func u32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func u64(v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return b[:]
}

// mp4Box returns one 32-bit-sized box.
func testMP4Box(kind string, payload ...[]byte) []byte {
	body := concat(payload...)
	out := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(out, uint32(8+len(body)))
	copy(out[4:8], kind)
	copy(out[8:], body)
	return out
}

// mp4LargeBox returns one box whose size is the 64-bit largesize field.
func mp4LargeBox(kind string, payload ...[]byte) []byte {
	body := concat(payload...)
	out := make([]byte, 16+len(body))
	binary.BigEndian.PutUint32(out, 1)
	copy(out[4:8], kind)
	binary.BigEndian.PutUint64(out[8:16], uint64(16+len(body)))
	copy(out[16:], body)
	return out
}

// mp4FullBox is a box whose payload starts with version and flags.
func mp4FullBox(kind string, version byte, payload ...[]byte) []byte {
	return testMP4Box(kind, concat([]byte{version, 0, 0, 0}, concat(payload...)))
}

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func zeros(n int) []byte { return make([]byte, n) }

// probeFTYP is an ftyp payload with one major and one compatible brand.
func probeFTYP(brand string) []byte {
	return testMP4Box("ftyp", []byte(brand), u32(0x200), []byte(brand))
}

// probeMVHD is an mvhd version 0 with the timescale and duration the probe
// reads.
func probeMVHD(timescale, duration uint32) []byte {
	payload := concat(u32(0), u32(0), u32(timescale), u32(duration), zeros(80))
	return mp4FullBox("mvhd", 0, payload)
}

// probeMDHD is an mdhd version 0.
func probeMDHD(timescale, duration uint32) []byte {
	payload := concat(u32(0), u32(0), u32(timescale), u32(duration), zeros(4))
	return mp4FullBox("mdhd", 0, payload)
}

// probeHDLR is an hdlr with handler type h.
func probeHDLR(h string) []byte {
	return mp4FullBox("hdlr", 0, u32(0), []byte(h), zeros(12), []byte{0})
}

// probeSampleEntry is a video sample entry of codec kind, width, and height.
// The visual sample entry width and height sit at payload bytes 24 and 26.
func probeSampleEntry(codec string, width, height int) []byte {
	payload := zeros(28)
	binary.BigEndian.PutUint16(payload[24:], uint16(width))
	binary.BigEndian.PutUint16(payload[26:], uint16(height))
	return testMP4Box(codec, payload)
}

// probeSTSD holds one sample entry.
func probeSTSD(entry []byte) []byte {
	return mp4FullBox("stsd", 0, u32(1), entry)
}

// probeSTTS holds one time-to-sample entry.
func probeSTTS(samples, delta uint32) []byte {
	return mp4FullBox("stts", 0, u32(1), u32(samples), u32(delta))
}

// probeTrack builds trak/mdia with the given handler, timescale, and sample
// table.
func probeTrack(handler string, timescale, duration, samples, delta uint32,
	codec string, width, height int) []byte {
	stbl := testMP4Box("stbl", probeSTSD(probeSampleEntry(codec, width, height)), probeSTTS(samples, delta))
	minf := testMP4Box("minf", stbl)
	mdia := testMP4Box("mdia", probeMDHD(timescale, duration), probeHDLR(handler), minf)
	return testMP4Box("trak", mdia)
}

// probeMoov builds moov with mvhd and the given tracks.
func probeMoov(movieTimescale, movieDuration uint32, tracks ...[]byte) []byte {
	return testMP4Box("moov", append([][]byte{probeMVHD(movieTimescale, movieDuration)}, tracks...)...)
}

// probeVideoFile is a valid H.264 MP4: one video track of samples frames, each
// delta ticks of the media timescale.
func probeVideoFile(codec string, width, height int, movieTimescale, movieDuration,
	mediaTimescale, mediaDuration, samples, delta uint32) []byte {
	track := probeTrack("vide", mediaTimescale, mediaDuration, samples, delta, codec, width, height)
	return concat(probeFTYP("isom"), probeMoov(movieTimescale, movieDuration, track))
}

func writeProbeFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probe.mp4")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func scanProbeFile(t *testing.T, data []byte) (videoProbe, Problem) {
	t.Helper()
	return scanMP4(writeProbeFile(t, data))
}

// TestScanMP4ProbesRealFixtures checks the walker against small H.264 files
// ffmpeg wrote, including one with an AAC track the probe must ignore.
func TestScanMP4ProbesRealFixtures(t *testing.T) {
	tests := []struct {
		file     string
		width    int
		height   int
		fps      float64
		duration time.Duration
	}{
		{"testdata/tiny.mp4", 160, 90, 30, 2 * time.Second},
		{"testdata/tiny.mov", 160, 90, 24, time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			probe, problem := scanMP4(tc.file)
			if problem != ProblemNone {
				t.Fatalf("scanMP4 = %s", problem)
			}
			if probe.width != tc.width || probe.height != tc.height {
				t.Fatalf("size = %dx%d, want %dx%d", probe.width, probe.height, tc.width, tc.height)
			}
			if math.Abs(probe.fps-tc.fps) > 0.01 {
				t.Fatalf("fps = %v, want %v", probe.fps, tc.fps)
			}
			if probe.duration != tc.duration {
				t.Fatalf("duration = %v, want %v", probe.duration, tc.duration)
			}
		})
	}
}

// TestSniffMP4Brands recognizes an MP4 and a QuickTime file from the ftyp box,
// including a QuickTime brand among the compatible brands.
func TestSniffMP4Brands(t *testing.T) {
	for _, tc := range []struct {
		file string
		ext  string
	}{
		{"testdata/tiny.mp4", "mp4"},
		{"testdata/tiny.mov", "mov"},
	} {
		header, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if len(header) > headerBytes {
			header = header[:headerBytes]
		}
		format, problem := sniffMedia(header)
		if problem != ProblemNone {
			t.Fatalf("%s: sniffMedia = %s", tc.file, problem)
		}
		if format.kind != MediaVideo || format.ext != tc.ext {
			t.Fatalf("%s: sniffed %s kind %v, want video %s", tc.file, format.ext, format.kind, tc.ext)
		}
	}

	// A QuickTime compatible brand makes a file a mov even when the major
	// brand is isom.
	payload := concat([]byte("isom"), u32(0), []byte("isom"), []byte("qt  "))
	format, problem := sniffMedia(concat(testMP4Box("ftyp", payload), probeMoov(1000, 1000)))
	if problem != ProblemNone {
		t.Fatalf("qt compatible brand: %s", problem)
	}
	if format.ext != "mov" {
		t.Fatalf("qt compatible brand sniffed as %q, want mov", format.ext)
	}

	// A file without an ftyp first box is not a video this app recognizes.
	if _, problem := sniffMedia(probeMoov(1000, 1000)); problem != ProblemUnsupported {
		t.Fatalf("no ftyp sniffed as %q, want unsupported", problem)
	}
}

// TestScanMP4AcceptsAvcSampleEntries accepts both H.264 sample entry kinds.
func TestScanMP4AcceptsAvcSampleEntries(t *testing.T) {
	for _, codec := range []string{"avc1", "avc3"} {
		probe, problem := scanProbeFile(t, probeVideoFile(codec, 640, 360, 1000, 2000, 30000, 60000, 60, 1000))
		if problem != ProblemNone {
			t.Fatalf("%s: scanMP4 = %s", codec, problem)
		}
		if probe.width != 640 || probe.height != 360 || probe.frames != 60 {
			t.Fatalf("%s: probe = %+v", codec, probe)
		}
	}
}

// TestScanMP4RejectsOtherVideoCodecs accepts only H.264 video tracks.
func TestScanMP4RejectsOtherVideoCodecs(t *testing.T) {
	for _, codec := range []string{"hvc1", "hev1", "vp09", "av01", "mp4v"} {
		if _, problem := scanProbeFile(t, probeVideoFile(codec, 640, 360, 1000, 2000, 30000, 60000, 60, 1000)); problem != ProblemUnsupported {
			t.Fatalf("%s: scanMP4 = %s, want unsupported", codec, problem)
		}
	}
}

// TestScanMP4IgnoresAudioTracks ignores a non-video track and rejects a file
// with no video track at all.
func TestScanMP4IgnoresAudioTracks(t *testing.T) {
	video := probeTrack("vide", 30000, 60000, 60, 1000, "avc1", 640, 360)
	audio := probeTrack("soun", 44100, 88200, 100, 1024, "mp4a", 0, 0)
	file := concat(probeFTYP("isom"), probeMoov(1000, 2000, video, audio))
	probe, problem := scanProbeFile(t, file)
	if problem != ProblemNone {
		t.Fatalf("video plus audio: %s", problem)
	}
	if probe.width != 640 || probe.height != 360 {
		t.Fatalf("video plus audio: probe = %+v", probe)
	}

	audioOnly := concat(probeFTYP("isom"), probeMoov(1000, 2000, audio))
	if _, problem := scanProbeFile(t, audioOnly); problem != ProblemCorrupt {
		t.Fatalf("audio only: %s, want corrupt", problem)
	}
}

// TestScanMP4EnforcesVideoBudgets applies the fps, dimension, and duration
// caps the service turns into ProblemVideoBudget.
func TestScanMP4EnforcesVideoBudgets(t *testing.T) {
	// 31 samples over one second is over 30 fps; 30 is at the cap and passes.
	if _, problem := scanProbeFile(t, probeVideoFile("avc1", 640, 360, 1000, 1000, 31000, 31000, 31, 1000)); problem != ProblemVideoBudget {
		t.Fatalf("31 fps: %s, want video budget", problem)
	}
	if _, problem := scanProbeFile(t, probeVideoFile("avc1", 640, 360, 1000, 1000, 30000, 30000, 30, 1000)); problem != ProblemNone {
		t.Fatalf("30 fps: %s, want accepted", problem)
	}

	for _, tc := range []struct {
		name          string
		width, height int
	}{
		{"zero width", 0, 360},
		{"zero height", 640, 0},
		{"width over", MaxVideoWidth + 1, 360},
		{"height over", 640, MaxVideoHeight + 1},
	} {
		if _, problem := scanProbeFile(t, probeVideoFile("avc1", tc.width, tc.height, 1000, 1000, 30000, 30000, 30, 1000)); problem != ProblemVideoBudget {
			t.Fatalf("%s: %s, want video budget", tc.name, problem)
		}
	}

	// The duration limit is the movie duration: 61 s is over, 60 s passes.
	if _, problem := scanProbeFile(t, probeVideoFile("avc1", 640, 360, 1000, 61000, 30000, 1830000, 1830, 1000)); problem != ProblemVideoBudget {
		t.Fatalf("61 s: %s, want video budget", problem)
	}
	if _, problem := scanProbeFile(t, probeVideoFile("avc1", 640, 360, 1000, 60000, 30000, 1800000, 1800, 1000)); problem != ProblemNone {
		t.Fatalf("60 s: %s, want accepted", problem)
	}
}

// TestScanMP4Handles64BitBoxesAndUUIDs reads a moov stored with 64-bit box
// sizes and skips a uuid box.
func TestScanMP4Handles64BitBoxesAndUUIDs(t *testing.T) {
	track := probeTrack("vide", 30000, 30000, 30, 1000, "avc1", 320, 180)
	mvhd := probeMVHD(1000, 1000)
	moov := mp4LargeBox("moov", mvhd, mp4LargeBox("trak", track[8:]))
	uuid := testMP4Box("uuid", zeros(16), []byte("payload"))
	file := concat(probeFTYP("isom"), uuid, moov)
	probe, problem := scanProbeFile(t, file)
	if problem != ProblemNone {
		t.Fatalf("64-bit boxes: %s", problem)
	}
	if probe.width != 320 || probe.height != 180 {
		t.Fatalf("64-bit boxes: probe = %+v", probe)
	}
}

// TestScanMP4RejectsMissingStructure rejects files without the boxes the probe
// needs.
func TestScanMP4RejectsMissingStructure(t *testing.T) {
	track := probeTrack("vide", 30000, 30000, 30, 1000, "avc1", 320, 180)
	tests := []struct {
		name string
		file []byte
	}{
		{"no moov", probeFTYP("isom")},
		{"no mvhd", concat(probeFTYP("isom"), testMP4Box("moov", track))},
		{"no mdhd", concat(probeFTYP("isom"), probeMoov(1000, 1000,
			testMP4Box("trak", testMP4Box("mdia", probeHDLR("vide"),
				testMP4Box("minf", testMP4Box("stbl",
					probeSTSD(probeSampleEntry("avc1", 320, 180)), probeSTTS(30, 33)))))))},
		{"no tracks", concat(probeFTYP("isom"), probeMoov(1000, 1000))},
		{"no stsd", concat(probeFTYP("isom"), probeMoov(1000, 1000,
			testMP4Box("trak", testMP4Box("mdia", probeMDHD(1000, 1000), probeHDLR("vide"),
				testMP4Box("minf", testMP4Box("stbl", probeSTTS(30, 33)))))))},
		{"no stts", concat(probeFTYP("isom"), probeMoov(1000, 1000,
			testMP4Box("trak", testMP4Box("mdia", probeMDHD(1000, 1000), probeHDLR("vide"),
				testMP4Box("minf", testMP4Box("stbl", probeSTSD(probeSampleEntry("avc1", 320, 180))))))))},
		{"truncated", (func() []byte {
			file := concat(probeFTYP("isom"), probeMoov(1000, 1000, track))
			return file[:len(file)-5]
		})()},
	}
	for _, tc := range tests {
		if _, problem := scanProbeFile(t, tc.file); problem != ProblemCorrupt {
			t.Fatalf("%s: %s, want corrupt", tc.name, problem)
		}
	}
}

// TestScanMP4RejectsMalformedBoxSizes stops on a box smaller than its header,
// one that runs past its parent, and more boxes than the walker allows.
func TestScanMP4RejectsMalformedBoxSizes(t *testing.T) {
	tiny := []byte{0, 0, 0, 4, 'f', 'r', 'e', 'e'}
	if _, problem := scanProbeFile(t, concat(probeFTYP("isom"), tiny)); problem != ProblemCorrupt {
		t.Fatalf("undersized box: %s, want corrupt", problem)
	}

	overrun := concat(probeFTYP("isom"), u32(1000), []byte("moov"), zeros(8))
	if _, problem := scanProbeFile(t, overrun); problem != ProblemCorrupt {
		t.Fatalf("overrunning box: %s, want corrupt", problem)
	}

	var many []byte
	for i := 0; i < maxMP4Boxes+1; i++ {
		many = append(many, testMP4Box("free")...)
	}
	if _, problem := scanProbeFile(t, many); problem != ProblemCorrupt {
		t.Fatalf("box loop: %s, want corrupt", problem)
	}
}

// TestServiceDescribesVideo checks the service turns a probed header into
// MediaVideo info and keeps the canonical extension.
func TestServiceDescribesVideo(t *testing.T) {
	svc := NewService(t.TempDir(), Limits{})
	for _, tc := range []struct {
		file   string
		name   string
		fps    float64
		frames int
	}{
		{"testdata/tiny.mp4", strings.Repeat("a", 64) + ".mp4", 30, 60},
		{"testdata/tiny.mov", strings.Repeat("b", 64) + ".mov", 24, 24},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		stored := filepath.Join(svc.Dir(), tc.name)
		if err := os.MkdirAll(svc.Dir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stored, data, 0o600); err != nil {
			t.Fatal(err)
		}
		info, problem, err := svc.Describe(tc.name)
		if err != nil || problem != ProblemNone {
			t.Fatalf("%s: Describe = %s, %v", tc.file, problem, err)
		}
		if info.Kind != MediaVideo || info.Width != 160 || info.Height != 90 || info.Frames != tc.frames {
			t.Fatalf("%s: info = %+v", tc.file, info)
		}
		if math.Abs(info.FPS-tc.fps) > 0.01 {
			t.Fatalf("%s: fps = %v, want %v", tc.file, info.FPS, tc.fps)
		}
	}
}

// TestServiceRejectsVideoOnPhone rejects a video before it is copied, without
// creating the media directory.
func TestServiceRejectsVideoOnPhone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{Phone: true})
	result, problem, err := svc.Import("testdata/tiny.mp4")
	if err != nil {
		t.Fatalf("Import error: %v", err)
	}
	if problem != ProblemVideoUnsupported {
		t.Fatalf("phone video import = %s, want video unsupported", problem)
	}
	if result.Name != "" {
		t.Fatalf("phone video import stored %q", result.Name)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("phone video import touched the media directory: %v", err)
	}

	// Describing a stored video on a phone reports the same problem.
	stored := strings.Repeat("c", 64) + ".mp4"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/tiny.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stored), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, problem, err := svc.Describe(stored); err != nil || problem != ProblemVideoUnsupported {
		t.Fatalf("phone video Describe = %s, %v", problem, err)
	}
}

// TestServiceImportsVideo stores a desktop video under its canonical extension
// and reports its probed shape.
func TestServiceImportsVideo(t *testing.T) {
	svc := NewService(t.TempDir(), Limits{})
	for _, tc := range []struct {
		file string
		ext  string
	}{
		{"testdata/tiny.mp4", ".mp4"},
		{"testdata/tiny.mov", ".mov"},
	} {
		result, problem, err := svc.Import(tc.file)
		if err != nil || problem != ProblemNone {
			t.Fatalf("%s: Import = %s, %v", tc.file, problem, err)
		}
		if !strings.HasSuffix(result.Name, tc.ext) {
			t.Fatalf("%s: stored as %q, want suffix %s", tc.file, result.Name, tc.ext)
		}
		if result.Info.Kind != MediaVideo || result.Info.Width != 160 || result.Info.Height != 90 {
			t.Fatalf("%s: info = %+v", tc.file, result.Info)
		}
		if !svc.Exists(result.Name) {
			t.Fatalf("%s: %q was not stored", tc.file, result.Name)
		}
	}
}

// TestServiceRejectsAnOversizeVideo applies the 128 MiB cap before the copy.
func TestServiceRejectsAnOversizeVideo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.mp4")
	header, err := os.ReadFile("testdata/tiny.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, header, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, MaxVideoFileBytes+1); err != nil {
		t.Fatal(err)
	}
	svc := NewService(t.TempDir(), Limits{})
	if _, problem, err := svc.Import(path); err != nil || problem != ProblemTooLarge {
		t.Fatalf("oversize video Import = %s, %v, want too large", problem, err)
	}
}
