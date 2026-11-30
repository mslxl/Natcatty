package wallpaper

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

var (
	animatedRed   = color.RGBA{R: 220, A: 255}
	animatedGreen = color.RGBA{G: 180, A: 255}
	animatedBlue  = color.RGBA{B: 220, A: 255}
	animatedBase  = ui.RGB(0, 0, 0)
)

// animatedWindowFixture writes a GIF of full-canvas solid frames and returns
// the renderer's read side and the block showing it. The frame delays are GIF
// centiseconds.
func animatedWindowFixture(t *testing.T, colors []color.RGBA, delayCS []int) (*surfaceTestSource, domainpreferences.Wallpaper) {
	t.Helper()
	return animatedWindowFileFixture(t, "gif", encodeTestGIF(t, 4, 4, colors, delayCS), len(colors))
}

// animatedWindowFileFixture writes encoded animated media under a canonical
// stored name and returns the renderer's read side and the block showing it.
// The frames are 4x4 canvases.
func animatedWindowFileFixture(t *testing.T, ext string, data []byte, frames int) (*surfaceTestSource, domainpreferences.Wallpaper) {
	t.Helper()
	name := strings.Repeat("d", 64) + "." + ext
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	source := &surfaceTestSource{
		info: MediaInfo{
			Kind: MediaAnimated, Width: 4, Height: 4,
			Frames: frames, Pixels: int64(frames) * 16,
		},
		path: path,
	}
	block := domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
	source.set(block)
	return source, block
}

// newAnimatedHarness renders one window over source at 40x30 and counts the
// frames the view builds, which is how a test sees that a paused window
// scheduled nothing.
func newAnimatedHarness(t *testing.T, source *surfaceTestSource,
	managerOptions Options, windowOptions WindowOptions) (*ui.Tester, *Manager, *int) {
	t.Helper()
	manager := NewManager(source, managerOptions)
	window := manager.Window("animated-test", windowOptions)
	builds := 0
	tester := ui.NewTester(window.Frame(func(c *ui.Context) {
		builds++
		surfaceView(animatedBase)(c)
	}), 40, 30)
	return tester, manager, &builds
}

// animatedPixel is the frame color at the window's center.
func animatedPixel(tester *ui.Tester) color.RGBA {
	return tester.Image().RGBAAt(20, 15)
}

// awaitAnimatedFrame settles frames until the window shows want.
func awaitAnimatedFrame(t *testing.T, tester *ui.Tester, want color.RGBA) {
	t.Helper()
	settleFrames(t, tester, "the animated frame", func() bool {
		return animatedPixel(tester) == want
	})
}

// TestAnimatedWindowPlaysFramesOnTheClock walks the GIF's delays on a frozen
// clock: a frame changes only when its own delay has come due, and the
// animation wraps.
func TestAnimatedWindowPlaysFramesOnTheClock(t *testing.T) {
	source, _ := animatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{4, 7, 11})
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
	if uploads := manager.BitmapUploads(); uploads != 2 {
		t.Fatalf("uploads at the second frame = %d, want 2", uploads)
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

// TestAnimatedDrawTimeEditsUploadNothing changes every display parameter and
// the window size while a clip plays: the committed frame is re-cropped, never
// re-uploaded, and the tile path stays cold because Tile renders as Scale for
// animated media.
func TestAnimatedDrawTimeEditsUploadNothing(t *testing.T) {
	source, block := animatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{4, 7, 11})
	tester, manager, _ := newAnimatedHarness(t, source, Options{}, WindowOptions{})
	awaitAnimatedFrame(t, tester, animatedRed)
	uploads := manager.BitmapUploads()

	edits := []func(*domainpreferences.Wallpaper){
		func(w *domainpreferences.Wallpaper) { w.Opacity = 0.35 },
		func(w *domainpreferences.Wallpaper) { w.Anchor = domainpreferences.WallpaperAnchorBottomRight },
		func(w *domainpreferences.Wallpaper) { w.FlipH = true },
		func(w *domainpreferences.Wallpaper) { w.FlipV = true },
		func(w *domainpreferences.Wallpaper) { w.Fill = domainpreferences.WallpaperFillPlain },
		// An animated block stored as Tile renders as Scale and builds no
		// pattern.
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
		t.Fatalf("an animated block built %d tiles", builds)
	}
	// The final edit restores full opacity, so the held frame shows again.
	block.Opacity = 1
	source.set(block)
	tester.Frame()
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("after the edits the frame = %v, want the playing red frame", got)
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("restoring opacity uploaded: %d, want %d", got, uploads)
	}

	// A resize and a scale change re-crop without an upload.
	tester.SetSize(80, 60)
	tester.SetScale(2)
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("resize uploaded: %d, want %d", got, uploads)
	}
	if builds := manager.TileBuilds(); builds != 0 {
		t.Fatalf("resize built %d tiles for animated media", builds)
	}
}

// TestAnimatedWindowPausesWithoutScheduling covers every pause signal except
// Reduce Motion: hidden, inactive, suspend, and the app's own background
// flag. A paused window holds its frame, schedules no wake-up, and resuming it
// gives the frame its full delay instead of a burst.
func TestAnimatedWindowPausesWithoutScheduling(t *testing.T) {
	type pauseCase struct {
		name    string
		options Options
		window  WindowOptions
		pause   func(t *testing.T, tester *ui.Tester, manager *Manager)
		resume  func(t *testing.T, tester *ui.Tester, manager *Manager)
	}
	paused := false
	lowPower := false
	cases := []pauseCase{
		{
			name: "inactive",
			pause: func(t *testing.T, tester *ui.Tester, _ *Manager) {
				tester.SetWindowActive(false)
			},
			resume: func(t *testing.T, tester *ui.Tester, _ *Manager) {
				tester.SetWindowActive(true)
			},
		},
		{
			name: "hidden",
			pause: func(t *testing.T, tester *ui.Tester, _ *Manager) {
				tester.SetWindowHidden(true)
			},
			resume: func(t *testing.T, tester *ui.Tester, _ *Manager) {
				tester.SetWindowHidden(false)
			},
		},
		{
			name: "suspended",
			pause: func(_ *testing.T, _ *ui.Tester, manager *Manager) {
				manager.SetSuspended(true)
			},
			resume: func(_ *testing.T, _ *ui.Tester, manager *Manager) {
				manager.SetSuspended(false)
			},
		},
		{
			name:   "phone background",
			window: WindowOptions{Paused: func() bool { return paused }},
			pause: func(_ *testing.T, _ *ui.Tester, _ *Manager) {
				paused = true
			},
			resume: func(_ *testing.T, _ *ui.Tester, _ *Manager) {
				paused = false
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			source, _ := animatedWindowFixture(t,
				[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{4, 7, 11})
			tester, manager, builds := newAnimatedHarness(t, source, c.options, c.window)
			awaitAnimatedFrame(t, tester, animatedRed)
			uploads := manager.BitmapUploads()

			c.pause(t, tester, manager)
			tester.Frame()
			pausedBuilds := *builds
			tester.Advance(10 * time.Second)
			if *builds != pausedBuilds {
				t.Fatalf("a paused window scheduled %d frames", *builds-pausedBuilds)
			}
			if got := manager.BitmapUploads(); got != uploads {
				t.Fatalf("a paused window uploaded: %d, want %d", got, uploads)
			}
			if got := animatedPixel(tester); got != animatedRed {
				t.Fatalf("a paused window shows %v, want the held red frame", got)
			}

			// The resume build re-bases the frame; the next frame changes only
			// after the held frame's full delay.
			c.resume(t, tester, manager)
			tester.Frame()
			if got := manager.BitmapUploads(); got != uploads {
				t.Fatalf("resume uploaded at once: %d, want %d", got, uploads)
			}
			tester.Advance(39 * time.Millisecond)
			if got := animatedPixel(tester); got != animatedRed {
				t.Fatalf("39 ms after resume: %v, want the held red frame", got)
			}
			tester.Advance(time.Millisecond)
			if got := animatedPixel(tester); got != animatedGreen {
				t.Fatalf("after the full delay: %v, want green", got)
			}
		})
	}

	t.Run("low power", func(t *testing.T) {
		lowPower = false
		source, _ := animatedWindowFixture(t,
			[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{4, 7, 11})
		tester, manager, builds := newAnimatedHarness(t, source,
			Options{LowPower: func() bool { return lowPower }}, WindowOptions{})
		awaitAnimatedFrame(t, tester, animatedRed)

		// The provider is polled at most every 30 seconds; the poll that sees
		// battery saver is also the frame that holds.
		lowPower = true
		tester.Advance(30 * time.Second)
		tester.Frame()
		pausedBuilds := *builds
		uploads := manager.BitmapUploads()
		tester.Advance(10 * time.Second)
		if *builds != pausedBuilds {
			t.Fatalf("a low-power window scheduled %d frames", *builds-pausedBuilds)
		}
		if got := manager.BitmapUploads(); got != uploads {
			t.Fatalf("a low-power window uploaded: %d, want %d", got, uploads)
		}

		// Clearing the flag is read on the next poll, 30 seconds later.
		lowPower = false
		tester.Advance(30 * time.Second)
		tester.Frame()
		if got := manager.BitmapUploads(); got != uploads {
			t.Fatalf("resume from low power uploaded at once: %d, want %d", got, uploads)
		}
		tester.Advance(40 * time.Millisecond)
		if got := animatedPixel(tester); got != animatedGreen {
			t.Fatalf("after the low-power resume: %v, want green", got)
		}
	})
}

// TestAnimatedWindowHonorsReduceMotion turns Reduce Motion on mid-play: the
// window uploads frame 0 once, then neither uploads nor schedules anything.
// Turning it off resumes at frame 0's full delay.
func TestAnimatedWindowHonorsReduceMotion(t *testing.T) {
	source, _ := animatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen, animatedBlue}, []int{4, 7, 11})
	tester, manager, builds := newAnimatedHarness(t, source, Options{}, WindowOptions{})
	awaitAnimatedFrame(t, tester, animatedRed)
	tester.Advance(40 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("before Reduce Motion: %v, want green", got)
	}

	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("Reduce Motion shows %v, want frame 0", got)
	}
	uploads := manager.BitmapUploads()
	stillBuilds := *builds
	tester.Advance(10 * time.Second)
	if *builds != stillBuilds {
		t.Fatalf("Reduce Motion scheduled %d frames", *builds-stillBuilds)
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("Reduce Motion uploaded %d frames", got-uploads)
	}

	tester.SetPreferences(ui.Preferences{})
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("leaving Reduce Motion uploaded at once: %d, want %d", got, uploads)
	}
	tester.Advance(39 * time.Millisecond)
	if got := animatedPixel(tester); got != animatedRed {
		t.Fatalf("39 ms after Reduce Motion: %v, want the held frame", got)
	}
	tester.Advance(time.Millisecond)
	if got := animatedPixel(tester); got != animatedGreen {
		t.Fatalf("after Reduce Motion: %v, want green", got)
	}
}

// TestAnimatedWindowsShareOneDecodeAndPlayIndependently proves the shared
// material: two windows over one file decode once, each owns one bitmap, and
// each playhead advances on its own window's clock.
func TestAnimatedWindowsShareOneDecodeAndPlayIndependently(t *testing.T) {
	source, _ := animatedWindowFixture(t,
		[]color.RGBA{animatedRed, animatedGreen}, []int{4, 4})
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
		t.Fatalf("decodes after both windows adopted = %d, want 1", got)
	}
}

// TestClipPlayheadPacing covers the pacing rules without a window: catch-up
// uploads only the frame due, more than a second of stall drops the late
// frames and gives the shown one its full delay, a pause schedules nothing,
// and Reduce Motion returns to frame 0.
func TestClipPlayheadPacing(t *testing.T) {
	frames := make([]image.Image, 8)
	for i := range frames {
		frames[i] = image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	plays := func(count int, delay time.Duration) []time.Duration {
		delays := make([]time.Duration, count)
		for i := range delays {
			delays[i] = delay
		}
		return delays
	}
	base := time.Unix(1000, 0)

	animation := &Animation{Frames: frames, Delays: plays(len(frames), 40*time.Millisecond)}
	playhead := &clipPlayhead{}
	playhead.adopt(animation, base)
	frame, upload, wait := playhead.step(base, false, false)
	if frame != 0 || !upload || wait != 40*time.Millisecond {
		t.Fatalf("first step = %d, %v, %v; want frame 0, upload, 40ms", frame, upload, wait)
	}
	playhead.shown = frame

	// 120 ms late: three delays passed, but one upload shows the due frame.
	frame, upload, wait = playhead.step(base.Add(120*time.Millisecond), false, false)
	if frame != 3 || !upload || wait != 40*time.Millisecond {
		t.Fatalf("catch-up step = %d, %v, %v; want frame 3, upload, 40ms", frame, upload, wait)
	}
	playhead.shown = frame

	// More than a second: the elapsed time is reduced to its position in one
	// loop (320 ms), so 1.4 s advances 120 ms from frame 3 to frame 6 with a
	// full delay, not a burst of the 35 frames in between.
	stalled := base.Add(120*time.Millisecond + 1400*time.Millisecond)
	frame, upload, wait = playhead.step(stalled, false, false)
	if frame != 6 || !upload || wait != 40*time.Millisecond {
		t.Fatalf("late step = %d, %v, %v; want frame 6, upload, 40ms", frame, upload, wait)
	}
	playhead.shown = frame

	// Pause holds the frame and schedules nothing.
	frame, upload, wait = playhead.step(stalled.Add(10*time.Second), true, false)
	if frame != 6 || upload || wait != 0 {
		t.Fatalf("paused step = %d, %v, %v; want frame 6 held, no upload, no wait", frame, upload, wait)
	}
	// The resume gives the held frame its full duration instead of replaying
	// the pause.
	frame, upload, wait = playhead.step(stalled.Add(10*time.Second+time.Millisecond), false, false)
	if frame != 6 || upload || wait != 40*time.Millisecond {
		t.Fatalf("resume step = %d, %v, %v; want frame 6 held for 40ms", frame, upload, wait)
	}

	// Reduce Motion uploads frame 0 when another frame is showing, and then
	// schedules nothing.
	frame, upload, wait = playhead.step(stalled.Add(11*time.Second), false, true)
	if frame != 0 || !upload || wait != 0 {
		t.Fatalf("Reduce Motion step = %d, %v, %v; want frame 0, one upload, no wait", frame, upload, wait)
	}
	playhead.shown = 0
	frame, upload, wait = playhead.step(stalled.Add(20*time.Second), false, true)
	if frame != 0 || upload || wait != 0 {
		t.Fatalf("held Reduce Motion step = %d, %v, %v; want frame 0 and no work", frame, upload, wait)
	}

	// The animation wraps, and a delay the file omits gets the 100 ms floor.
	wrapping := &Animation{
		Frames: frames[:3],
		Delays: []time.Duration{40 * time.Millisecond, 70 * time.Millisecond, 110 * time.Millisecond},
	}
	wrapped := &clipPlayhead{}
	wrapped.adopt(wrapping, base)
	frame, upload, wait = wrapped.step(base.Add(220*time.Millisecond), false, false)
	if frame != 0 || !upload || wait != 40*time.Millisecond {
		t.Fatalf("wrapping step = %d, %v, %v; want frame 0, upload, 40ms", frame, upload, wait)
	}
	fallback := &Animation{Frames: frames[:1], Delays: []time.Duration{0}}
	slow := &clipPlayhead{}
	slow.adopt(fallback, base)
	if _, _, wait := slow.step(base, false, false); wait != 100*time.Millisecond {
		t.Fatalf("zero-delay wait = %v, want the 100 ms floor", wait)
	}

	// A huge clock jump is reduced before the walk, not replayed frame by
	// frame: with 1 ms delays an hour would otherwise walk millions of them.
	tiny := &Animation{Frames: frames[:4], Delays: plays(4, time.Millisecond)}
	huge := &clipPlayhead{}
	huge.adopt(tiny, base)
	if _, _, wait := huge.step(base.Add(time.Hour), false, false); wait != time.Millisecond {
		t.Fatalf("huge-jump wait = %v, want one 1 ms delay", wait)
	}
}
