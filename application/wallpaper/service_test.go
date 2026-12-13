package wallpaper

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestImportStoresPNGJPEGAndWebP(t *testing.T) {
	cases := []struct {
		name string
		ext  string
		data []byte
		w, h int
	}{
		{name: "png", ext: "png", data: pngBytes(t, 3, 2), w: 3, h: 2},
		{name: "jpeg", ext: "jpg", data: jpegBytes(t, 5, 4), w: 5, h: 4},
		// The odd low byte of the canvas dimensions exercises the 24-bit
		// carry in the VP8X width and height fields.
		{name: "webp", ext: "webp", data: webPVP8XBytes(512, 300), w: 512, h: 300},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc := NewService(dir, Limits{})
			source := filepath.Join(t.TempDir(), "source."+c.ext)
			if err := os.WriteFile(source, c.data, 0o644); err != nil {
				t.Fatal(err)
			}

			result, problem, err := svc.Import(source)
			if err != nil || problem != ProblemNone {
				t.Fatalf("Import = %+v, %q, %v", result, problem, err)
			}
			wantName := contentName(c.data, c.ext)
			if result.Name != wantName {
				t.Fatalf("name = %q, want %q", result.Name, wantName)
			}
			if result.Deduped {
				t.Fatal("the first import deduped")
			}
			wantInfo := MediaInfo{
				Kind: MediaStill, Width: c.w, Height: c.h, Frames: 1,
				Pixels: int64(c.w) * int64(c.h),
			}
			if result.Info != wantInfo {
				t.Fatalf("info = %+v, want %+v", result.Info, wantInfo)
			}
			if !svc.Exists(wantName) {
				t.Fatal("the imported file does not exist")
			}
			described, problem, err := svc.Describe(wantName)
			if err != nil || problem != ProblemNone || described != wantInfo {
				t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, wantInfo)
			}

			assertMode(t, dir, 0o700)
			assertMode(t, svc.Path(wantName), 0o600)
			assertNoTemps(t, dir)
		})
	}
}

func TestImportDedupesIdenticalContent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	source := filepath.Join(t.TempDir(), "source.png")
	data := pngBytes(t, 4, 4)
	if err := os.WriteFile(source, data, 0o644); err != nil {
		t.Fatal(err)
	}

	first, _, err := svc.Import(source)
	if err != nil {
		t.Fatal(err)
	}
	second, problem, err := svc.Import(source)
	if err != nil || problem != ProblemNone {
		t.Fatalf("second Import = %q, %v", problem, err)
	}
	if !second.Deduped || second.Name != first.Name {
		t.Fatalf("second Import = %+v, want a dedupe of %q", second, first.Name)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != first.Name {
		t.Fatalf("media directory = %v, want only %q", entryNames(entries), first.Name)
	}
	assertNoTemps(t, dir)
}

func TestImportRejectsUnusableSources(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		problem Problem
	}{
		{name: "unsupported", data: []byte("BM this slice does not import"), problem: ProblemUnsupported},
		{name: "corrupt", data: []byte("\x89PNG\r\n\x1a\nnot enough"), problem: ProblemCorrupt},
		{name: "zero-frame apng", data: apngBytes(t), problem: ProblemCorrupt},
		{
			name:    "side too long",
			data:    pngHeaderBytes(8193, 16),
			problem: ProblemDimension,
		},
		{
			name:    "too many pixels",
			data:    pngHeaderBytes(8000, 5000),
			problem: ProblemTooManyPixels,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "wallpapers")
			svc := NewService(dir, Limits{})
			source := filepath.Join(t.TempDir(), "source.bin")
			if err := os.WriteFile(source, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			result, problem, err := svc.Import(source)
			if err != nil {
				t.Fatalf("Import returned an error: %v", err)
			}
			if problem != c.problem {
				t.Fatalf("problem = %q, want %q", problem, c.problem)
			}
			if result.Name != "" {
				t.Fatalf("rejected import named %q", result.Name)
			}
			if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) != 0 {
				t.Fatalf("rejected import left files: %v", entryNames(entries))
			}
		})
	}
}

func TestImportRejectsOversizedFilesBeforeCopying(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	source := filepath.Join(t.TempDir(), "huge.png")
	if err := os.WriteFile(source, pngBytes(t, 2, 2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(source, MaxStaticFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, problem, err := svc.Import(source); err != nil || problem != ProblemTooLarge {
		t.Fatalf("Import = %q, %v, want %q", problem, err, ProblemTooLarge)
	}
}

func TestDescribeMissingAndRemove(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	missing := contentName([]byte("gone"), "png")

	if _, problem, err := svc.Describe(missing); err != nil || problem != ProblemMissing {
		t.Fatalf("Describe(missing) = %q, %v, want %q", problem, err, ProblemMissing)
	}
	if svc.Exists(missing) {
		t.Fatal("a missing file reports Exists")
	}
	if err := svc.Remove(missing); err != nil {
		t.Fatalf("Remove(missing) = %v", err)
	}
	if err := svc.Remove("../outside.png"); err == nil {
		t.Fatal("Remove accepted a non-canonical name")
	}

	source := filepath.Join(t.TempDir(), "source.png")
	if err := os.WriteFile(source, pngBytes(t, 2, 2), 0o644); err != nil {
		t.Fatal(err)
	}
	result, _, err := svc.Import(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Remove(result.Name); err != nil {
		t.Fatal(err)
	}
	if svc.Exists(result.Name) {
		t.Fatal("Remove left the stored file")
	}
}

// A missing file is not a permanent description. The next epoch must be able
// to describe a restored file instead of replaying ProblemMissing forever.
func TestDescribeRetriesAfterFileReappears(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	data := pngBytes(t, 6, 5)
	name := contentName(data, "png")

	if _, problem, err := svc.Describe(name); err != nil || problem != ProblemMissing {
		t.Fatalf("Describe(missing) = %q, %v, want %q", problem, err, ProblemMissing)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Path(name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	info, problem, err := svc.Describe(name)
	if err != nil || problem != ProblemNone {
		t.Fatalf("Describe(restored) = %q, %v, want a description", problem, err)
	}
	want := MediaInfo{Kind: MediaStill, Width: 6, Height: 5, Frames: 1, Pixels: 30}
	if info != want {
		t.Fatalf("info = %+v, want %+v", info, want)
	}
}

func TestImportAcceptsTheStaticLimitBoundary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	source := filepath.Join(t.TempDir(), "source.png")
	// 8192 × 4096 is exactly the 32 MP budget with the longest accepted side.
	data := pngHeaderBytes(MaxStaticSide, int(MaxStaticPixels)/MaxStaticSide)
	if err := os.WriteFile(source, data, 0o644); err != nil {
		t.Fatal(err)
	}
	result, problem, err := svc.Import(source)
	if err != nil || problem != ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := int64(MaxStaticPixels)
	if result.Info.Pixels != want || result.Info.Width != MaxStaticSide {
		t.Fatalf("info = %+v, want %d px wide and %d charged", result.Info, MaxStaticSide, want)
	}

	// One more row exceeds the pixel budget while every side stays legal.
	over := pngHeaderBytes(MaxStaticSide, int(MaxStaticPixels)/MaxStaticSide+1)
	if err := os.WriteFile(source, over, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, problem, err := svc.Import(source); err != nil || problem != ProblemTooManyPixels {
		t.Fatalf("over-limit Import = %q, %v, want %q", problem, err, ProblemTooManyPixels)
	}
}

func TestImportRejectsUnreadableSources(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})

	missing := filepath.Join(t.TempDir(), "missing.png")
	if _, problem, err := svc.Import(missing); err == nil || problem != ProblemRead {
		t.Fatalf("Import(missing) = %q, %v; want %q and an error", problem, err, ProblemRead)
	}
	if _, problem, err := svc.Import(t.TempDir()); err == nil || problem != ProblemRead {
		t.Fatalf("Import(directory) = %q, %v; want %q and an error", problem, err, ProblemRead)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("a rejected source left files: %v", entryNames(entries))
	}
}

func TestDescribeReportsACorruptStoredFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	svc := NewService(dir, Limits{})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := contentName([]byte("corrupt"), "png")
	if err := os.WriteFile(svc.Path(name), []byte("\x89PNG\r\n\x1a\nnot enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, problem, err := svc.Describe(name); err != nil || problem != ProblemCorrupt {
		t.Fatalf("Describe(corrupt) = %q, %v; want %q", problem, err, ProblemCorrupt)
	}
}

func TestSweepRemovesOnlyUnreferencedMediaAndStaleTemps(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	svc := NewService(dir, Limits{})

	referenced := contentName([]byte("referenced"), "png")
	orphanPNG := contentName([]byte("orphan png"), "png")
	orphanWebP := contentName([]byte("orphan webp"), "webp")
	unknown := []string{
		strings.Repeat("a", 63) + ".png",        // short digest
		strings.Repeat("A", 64) + ".png",        // uppercase digest
		contentName([]byte("svg"), "svg"),       // unknown extension
		contentName([]byte("upper ext"), "PNG"), // uppercase extension
		"notes.txt",                             // no digest
	}
	for _, name := range append([]string{referenced, orphanPNG, orphanWebP}, unknown...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	subdir := filepath.Join(dir, contentName([]byte("directory"), "png"))
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleTemp := filepath.Join(dir, ".tmp-stale")
	freshTemp := filepath.Join(dir, ".tmp-fresh")
	for _, path := range []string{staleTemp, freshTemp} {
		if err := os.WriteFile(path, []byte("temp"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(staleTemp, old, old); err != nil {
		t.Fatal(err)
	}

	report := svc.Sweep(map[string]bool{referenced: true})
	if len(report.Errors) != 0 {
		t.Fatalf("sweep errors = %v", report.Errors)
	}
	removed := append([]string(nil), report.Removed...)
	sort.Strings(removed)
	wantRemoved := []string{orphanPNG, orphanWebP}
	sort.Strings(wantRemoved)
	if strings.Join(removed, ",") != strings.Join(wantRemoved, ",") {
		t.Fatalf("removed = %v, want %v", report.Removed, wantRemoved)
	}
	if len(report.Temps) != 1 || report.Temps[0] != ".tmp-stale" {
		t.Fatalf("temps = %v, want only .tmp-stale", report.Temps)
	}

	for _, name := range append([]string{referenced}, unknown...) {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}
	if _, err := os.Stat(subdir); err != nil {
		t.Fatalf("the directory was removed: %v", err)
	}
	if _, err := os.Stat(freshTemp); err != nil {
		t.Fatalf("the fresh temporary file was removed: %v", err)
	}
	if _, err := os.Stat(staleTemp); !os.IsNotExist(err) {
		t.Fatalf("the stale temporary file was not removed: %v", err)
	}
	for _, name := range wantRemoved {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed: %v", name, err)
		}
	}
}

func TestSweepKeepsUnresolvedReferences(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wallpapers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	svc := NewService(dir, Limits{})
	orphan := contentName([]byte("orphan"), "png")
	unresolvedFile := "custom-name.png"
	for _, name := range []string{orphan, unresolvedFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// An unresolved reference (a canonical name with no file) and a reference
	// that is not canonical are both references. The sweep must not fail on
	// them, must keep a file named by one, and must still remove a real
	// orphan.
	report := svc.Sweep(map[string]bool{
		contentName([]byte("never stored"), "png"): true,
		unresolvedFile: true,
	})
	if len(report.Errors) != 0 {
		t.Fatalf("sweep errors = %v", report.Errors)
	}
	if _, err := os.Stat(filepath.Join(dir, unresolvedFile)); err != nil {
		t.Fatalf("a file named by an unresolved reference was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, orphan)); !os.IsNotExist(err) {
		t.Fatalf("the orphan was not removed: %v", err)
	}
}

func TestSweepWithoutAMediaDirectoryDoesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	svc := NewService(dir, Limits{})
	report := svc.Sweep(nil)
	if len(report.Removed) != 0 || len(report.Temps) != 0 || len(report.Errors) != 0 {
		t.Fatalf("sweep of an absent directory = %+v", report)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the sweep created the media directory: %v", err)
	}
}

func contentName(data []byte, ext string) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "." + ext
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Windows has no POSIX permission bits: os.Stat synthesizes them from
		// the read-only attribute, and Chmod cannot express 0600 or 0700.
		// The private-mode guarantee is a POSIX one.
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %v, want %v", path, got, want)
	}
}

func assertNoTemps(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if len(entry.Name()) >= 5 && entry.Name()[:5] == ".tmp-" {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

func entryNames(entries []os.DirEntry) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 20, G: 180, B: 90, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 20, G: 90, B: 220, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func webPVP8XBytes(w, h int) []byte {
	payload := make([]byte, 10)
	put24(payload[4:], w-1)
	put24(payload[7:], h-1)
	data := []byte("RIFF")
	data = binary.LittleEndian.AppendUint32(data, uint32(4+8+len(payload)))
	data = append(data, "WEBP"...)
	data = append(data, "VP8X"...)
	data = binary.LittleEndian.AppendUint32(data, uint32(len(payload)))
	return append(data, payload...)
}

func put24(dst []byte, value int) {
	dst[0] = byte(value)
	dst[1] = byte(value >> 8)
	dst[2] = byte(value >> 16)
}

// pngHeaderBytes is a PNG signature and IHDR chunk carrying w and h. The
// header is enough for the importer's dimension caps, which run before the
// file is copied.
func pngHeaderBytes(w, h int) []byte {
	data := make([]byte, 8+12+13)
	copy(data, pngSignature)
	binary.BigEndian.PutUint32(data[8:], 13)
	copy(data[12:], "IHDR")
	binary.BigEndian.PutUint32(data[16:], uint32(w))
	binary.BigEndian.PutUint32(data[20:], uint32(h))
	return data
}

// apngBytes is a PNG signature, an IHDR, and an acTL that declares zero
// frames, the invalid header that must be rejected.
func apngBytes(t *testing.T) []byte {
	t.Helper()
	data := pngHeaderBytes(4, 4)
	actl := make([]byte, 12+8)
	binary.BigEndian.PutUint32(actl, 8)
	copy(actl[4:], "acTL")
	return append(data, actl...)
}
