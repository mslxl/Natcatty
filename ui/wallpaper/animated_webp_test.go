package wallpaper

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/gen2brain/webp"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// webpAnimatedWindowFixture encodes a full-canvas solid-frame animated WebP
// with millisecond delays in the test and returns the renderer's read side and
// the block showing the stored .webp.
func webpAnimatedWindowFixture(t *testing.T, colors []color.RGBA, delayMS []int) (*surfaceTestSource, domainpreferences.Wallpaper) {
	t.Helper()
	return animatedWindowFileFixture(t, "webp", encodeWebPAnimation(t, colors, delayMS), len(colors))
}

// encodeWebPAnimation encodes 4x4 solid frames with millisecond delays through
// the pure-Go codec every Natcatty build selects.
func encodeWebPAnimation(t *testing.T, colors []color.RGBA, delayMS []int) []byte {
	t.Helper()
	requirePureGoWebP(t)
	frames := make([]image.Image, len(colors))
	for i, c := range colors {
		frames[i] = solidFrame(4, 4, color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
	}
	var encoded bytes.Buffer
	anim := &webp.WEBP{Image: frames, Delay: delayMS}
	if err := webp.EncodeAll(&encoded, anim, webp.Options{Lossless: true, Exact: true}); err != nil {
		t.Fatalf("encode animated WebP: %v", err)
	}
	return encoded.Bytes()
}

// TestDecodeClipAnimatedWebP drives the stored-file seam the manager uses: a
// real encoded .webp decodes to its frames and delays, and a truncated one is
// a corrupt media failure rather than a partial animation.
func TestDecodeClipAnimatedWebP(t *testing.T) {
	data := encodeWebPAnimation(t, []color.RGBA{animatedRed, animatedGreen}, []int{40, 70})
	name := strings.Repeat("f", 64) + ".webp"
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	animation, problem := decodeClip(path, name)
	if problem != ProblemNone {
		t.Fatalf("decodeClip = %q, want none", problem)
	}
	if len(animation.Frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(animation.Frames))
	}
	if want := 40 * time.Millisecond; animation.Delays[0] != want {
		t.Fatalf("first delay = %v, want %v", animation.Delays[0], want)
	}

	truncated := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(truncated, data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, problem := decodeClip(truncated, name); problem != ProblemCorrupt {
		t.Fatalf("truncated decodeClip = %q, want %q", problem, ProblemCorrupt)
	}
}

// TestAnimatedWebPWindowPlaysFramesOnTheClock walks an encoded animated WebP's
// delays through the shared clip pipeline: a frame changes only when its own
// delay has come due, and the animation wraps.
func TestAnimatedWebPWindowPlaysFramesOnTheClock(t *testing.T) {
	source, _ := webpAnimatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{40, 70, 110})
	tester, manager, _ := newAnimatedHarness(t, source, Options{}, WindowOptions{})

	awaitAnimatedFrame(t, tester, animatedRed)
	if uploads := manager.BitmapUploads(); uploads != 1 {
		t.Fatalf("uploads after the first frame = %d, want 1", uploads)
	}
	tester.Advance(39 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("39 ms into a 40 ms frame: %v, want red", got)
	}
	tester.Advance(time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("at 40 ms: %v, want green", got)
	}
	tester.Advance(69 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("69 ms into a 70 ms frame: %v, want green", got)
	}
	tester.Advance(time.Millisecond)
	if got := animatedPixel(tester); got != animatedBlue {
		t.Fatalf("at 110 ms: %v, want blue", got)
	}
	tester.Advance(109 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedBlue {
		t.Fatalf("109 ms into a 110 ms frame: %v, want blue", got)
	}
	tester.Advance(time.Millisecond)
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("after one loop: %v, want the first frame again", got)
	}
	if uploads := manager.BitmapUploads(); uploads != 4 {
		t.Fatalf("uploads after one loop = %d, want 4", uploads)
	}
}

// TestAnimatedWebPWindowsShareOneDecodeAndPoster proves the shared material:
// two windows over one stored .webp decode once, each owns one bitmap and its
// own clock, and the controls' poster is a third upload of the same first
// frame, never a second decode.
func TestAnimatedWebPWindowsShareOneDecodeAndPoster(t *testing.T) {
	source, block := webpAnimatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen}, []int{40, 70})
	manager := NewManager(source, Options{})
	firstWindow := manager.Window("first", WindowOptions{})
	secondWindow := manager.Window("second", WindowOptions{})

	first := ui.NewTester(firstWindow.Frame(surfaceView(animatedBase)), 40, 30)
	second := ui.NewTester(secondWindow.Frame(surfaceView(animatedBase)), 40, 30)
	awaitAnimatedFrame(t, first, animatedRed)
	awaitAnimatedFrame(t, second, animatedRed)
	if got := manager.Decodes(); got != 1 {
		t.Fatalf("decodes = %d, want one shared decode", got)
	}
	if got := manager.BitmapUploads(); got != 2 {
		t.Fatalf("uploads = %d, want each window's own bitmap", got)
	}

	poster := manager.Preview(block.File)
	if poster == nil {
		t.Fatal("the animated WebP has no poster")
	}
	if w, h := poster.Size(); w != 4 || h != 4 {
		t.Fatalf("poster size = %dx%d, want the 4x4 first frame", w, h)
	}
	if got := manager.BitmapUploads(); got != 3 {
		t.Fatalf("uploads after the poster = %d, want 3", got)
	}
	if again := manager.Preview(block.File); again != poster {
		t.Fatal("the poster was rebuilt instead of cached")
	}
	if got := manager.Decodes(); got != 1 {
		t.Fatalf("decodes after the poster = %d, want 1", got)
	}

	first.Advance(40 * time.Millisecond)
	if got := animatedPixel(first); got != animatedGreen {
		t.Fatalf("the first window after its delay = %v, want green", got)
	}
	if got := animatedPixel(second); got != animatedRed {
		t.Fatalf("the second window moved on the first's clock: %v", got)
	}
	second.Advance(40 * time.Millisecond)
	if got := animatedPixel(second); got != animatedGreen {
		t.Fatalf("the second window after its own delay = %v, want green", got)
	}
	if got := manager.Decodes(); got != 1 {
		t.Fatalf("decodes after both windows advanced = %d, want 1", got)
	}
}

// TestAnimatedWebPDrawTimeEditsUploadNothing changes every display parameter
// and the window size while a WebP clip plays: the committed frame is
// re-cropped, never re-uploaded, and the tile path stays cold.
func TestAnimatedWebPDrawTimeEditsUploadNothing(t *testing.T) {
	source, block := webpAnimatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{40, 70, 110})
	tester, manager, _ := newAnimatedHarness(t, source, Options{}, WindowOptions{})
	awaitAnimatedFrame(t, tester, animatedRed)
	uploads := manager.BitmapUploads()

	edits := []func(*domainpreferences.Wallpaper){
		func(w *domainpreferences.Wallpaper) { w.Opacity = 0.35 },
		func(w *domainpreferences.Wallpaper) { w.Anchor = domainpreferences.WallpaperAnchorBottomRight },
		func(w *domainpreferences.Wallpaper) { w.FlipH = true },
		func(w *domainpreferences.Wallpaper) { w.FlipV = true },
		func(w *domainpreferences.Wallpaper) { w.Fill = domainpreferences.WallpaperFillPlain },
		func(w *domainpreferences.Wallpaper) { w.Fill = domainpreferences.WallpaperFillTile },
	}
	for i, edit := range edits {
		next := block
		edit(&next)
		block = next
		source.set(block)
		tester.Frame()
		if got := manager.BitmapUploads(); got != uploads {
			t.Fatalf("edit %d uploaded: %d, want %d", i, got, uploads)
		}
	}
	if builds := manager.TileBuilds(); builds != 0 {
		t.Fatalf("an animated WebP block built %d tiles", builds)
	}
	block.Opacity = 1
	source.set(block)
	tester.Frame()
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("after the edits the frame = %v, want the held red frame", got)
	}
	tester.SetSize(80, 60)
	tester.SetScale(2)
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("resize uploaded: %d, want %d", got, uploads)
	}
}

// TestAnimatedWebPPauseAndReduceMotion covers the playback holds for an
// animated WebP: a paused window keeps its frame and schedules nothing, and
// Reduce Motion uploads frame 0 once and then holds it.
func TestAnimatedWebPPauseAndReduceMotion(t *testing.T) {
	source, _ := webpAnimatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{40, 70, 110})
	tester, manager, builds := newAnimatedHarness(t, source, Options{}, WindowOptions{})
	awaitAnimatedFrame(t, tester, animatedRed)
	tester.Advance(40 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("before pausing: %v, want green", got)
	}

	// An inactive window holds its frame and schedules no wake-up.
	tester.SetWindowActive(false)
	tester.Frame()
	pausedBuilds := *builds
	uploads := manager.BitmapUploads()
	tester.Advance(10 * time.Second)
	if *builds != pausedBuilds {
		t.Fatalf("a paused window scheduled %d frames", *builds-pausedBuilds)
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("a paused window uploaded: %d, want %d", got, uploads)
	}
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("a paused window shows %v, want the held green frame", got)
	}

	// Resuming gives the held frame its full delay instead of a burst.
	tester.SetWindowActive(true)
	tester.Frame()
	tester.Advance(69 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("69 ms after resume: %v, want the held green frame", got)
	}
	tester.Advance(time.Millisecond)
	if got := animatedPixel(tester); got != animatedBlue {
		t.Fatalf("after the full delay: %v, want blue", got)
	}

	// Reduce Motion uploads frame 0 once, then neither uploads nor schedules.
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("Reduce Motion shows %v, want frame 0", got)
	}
	uploads = manager.BitmapUploads()
	reduceBuilds := *builds
	tester.Advance(10 * time.Second)
	if *builds != reduceBuilds {
		t.Fatalf("Reduce Motion scheduled %d frames", *builds-reduceBuilds)
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("Reduce Motion uploaded %d frames", got-uploads)
	}
}
