package wallpaper

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// surfaceTestSource is the renderer's read side with a mutable block that a
// display edit changes without a media-epoch bump, as the app runtime's change
// hook does for opacity, fill, anchor, and flips.
type surfaceTestSource struct {
	mu    sync.Mutex
	block domainpreferences.Wallpaper
	info  MediaInfo
	path  string
	epoch uint64
}

func (s *surfaceTestSource) Global() domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block
}

func (s *surfaceTestSource) Effective(model.HostID) domainpreferences.Wallpaper {
	return s.Global()
}

func (s *surfaceTestSource) Info(string) (MediaInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info, true
}

func (s *surfaceTestSource) Path(string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path
}

func (s *surfaceTestSource) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

func (s *surfaceTestSource) VideoAllowed() bool { return true }

func (s *surfaceTestSource) set(block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = block
}

// solidSurfaceFixture writes a solid PNG and returns its stored name, path,
// and color. The source starts with no block; a test sets the one it shows.
func solidSurfaceFixture(t *testing.T, width, height int, c color.RGBA) (*surfaceTestSource, domainpreferences.Wallpaper) {
	t.Helper()
	name := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png"
	path := filepath.Join(t.TempDir(), name)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	source := &surfaceTestSource{
		info: MediaInfo{Kind: MediaStill, Width: width, Height: height, Frames: 1, Pixels: int64(width) * int64(height)},
		path: path,
	}
	return source, domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// patternSurfaceFixture writes the 2x2 red/green/blue/white source the tile
// pattern checks read.
func patternSurfaceFixture(t *testing.T) (*surfaceTestSource, domainpreferences.Wallpaper) {
	t.Helper()
	name := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc.png"
	path := filepath.Join(t.TempDir(), name)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 220, A: 255})
	img.SetRGBA(1, 0, color.RGBA{G: 220, A: 255})
	img.SetRGBA(0, 1, color.RGBA{B: 220, A: 255})
	img.SetRGBA(1, 1, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	source := &surfaceTestSource{
		info: MediaInfo{Kind: MediaStill, Width: 2, Height: 2, Frames: 1, Pixels: 4},
		path: path,
	}
	return source, domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillTile,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// surfaceView fills the whole window with the participating surface's base
// and paints the Wallpaper it returns.
func surfaceView(base ui.Color) func(*ui.Context) {
	return func(c *ui.Context) {
		bg, draw := Surface(c, base)
		element := ui.Box(c).Fill().Background(bg)
		if draw != nil {
			element.Draw(draw)
		}
	}
}

// settleFrames builds frames until cond holds, within a hard deadline. Each
// pass reflects the real rendered pixels, so async decode and tile adoption
// are observed rather than slept for.
func settleFrames(t *testing.T, tester *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s: the window never reached the expected state", what)
}

var (
	tileRed   = color.RGBA{R: 220, A: 255}
	tileGreen = color.RGBA{G: 220, A: 255}
	tileBlue  = color.RGBA{B: 220, A: 255}
	tileWhite = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

// TestTileBuildsAsynchronouslyThenReusesItsCache drives the real draw path
// through the paint callback: the frame that asks for the tile stays on the
// base, a later build adopts the pattern, and only a device-size, file, or
// flip change rebuilds it. Opacity, anchor, and fill edits never do.
func TestTileBuildsAsynchronouslyThenReusesItsCache(t *testing.T) {
	source, block := patternSurfaceFixture(t)
	manager := NewManager(source, Options{})
	window := manager.Window("tile", WindowOptions{})
	base := ui.RGB(12, 24, 36)
	basePixel := color.RGBA{R: 12, G: 24, B: 36, A: 255}
	tester := ui.NewTester(window.Frame(surfaceView(base)), 40, 30)
	tester.Frame()
	assertPixel(t, tester.Image(), 0, 0, basePixel, "empty block")

	// The paint that first asks for the tile draws the base only: adoption is
	// in begin, so the frame that requests the build can never draw it.
	source.set(block)
	deadline := time.Now().Add(5 * time.Second)
	for manager.TileBuilds() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the tile build was never requested")
		}
		tester.Frame()
		assertPixel(t, tester.Image(), 0, 0, basePixel, "the requesting frame")
		time.Sleep(time.Millisecond)
	}
	settleFrames(t, tester, "the tile to be adopted", func() bool {
		return tester.Image().RGBAAt(0, 0) == tileRed
	})
	assertPixel(t, tester.Image(), 1, 0, tileGreen, "tile row 0")
	assertPixel(t, tester.Image(), 0, 1, tileBlue, "tile row 1")
	assertPixel(t, tester.Image(), 1, 1, tileWhite, "tile corner")
	assertPixel(t, tester.Image(), 2, 0, tileRed, "pattern repeats at its natural width")
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("after the first tile: builds=%d uploads=%d, want 1 and 2", builds, uploads)
	}
	// A steady frame neither rebuilds nor uploads.
	tester.Frame()
	tester.Frame()
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("steady frames: builds=%d uploads=%d", builds, uploads)
	}

	// Opacity is an alpha tint at draw time.
	dimmed := block
	dimmed.Opacity = 0.5
	source.set(dimmed)
	settleFrames(t, tester, "the dimmed tile", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, tileRed, 0.5)
	})
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("opacity edit: builds=%d uploads=%d", builds, uploads)
	}

	// The anchor is ignored for Tile: the pattern starts at the window origin
	// and nothing rebuilds.
	moved := dimmed
	moved.Anchor = domainpreferences.WallpaperAnchorBottomRight
	source.set(moved)
	tester.Frame()
	assertBlend(t, tester.Image(), 0, 0, base, tileRed, 0.5, "tile anchors are ignored")
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("anchor edit: builds=%d uploads=%d", builds, uploads)
	}

	// Leaving Tile and returning to it reuses the adopted pattern.
	plain := moved
	plain.Fill = domainpreferences.WallpaperFillPlain
	source.set(plain)
	settleFrames(t, tester, "Plain to hide the pattern", func() bool {
		return tester.Image().RGBAAt(0, 0) == basePixel
	})
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("fill edit away from Tile: builds=%d uploads=%d", builds, uploads)
	}
	source.set(moved)
	settleFrames(t, tester, "Tile to reuse the pattern", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, tileRed, 0.5)
	})
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 1 || uploads != 2 {
		t.Fatalf("fill edit back to Tile: builds=%d uploads=%d", builds, uploads)
	}

	// A flip changes the cached pattern by design: one rebuild, mirrored.
	flipped := moved
	flipped.FlipH = true
	source.set(flipped)
	tester.Frame()
	settleFrames(t, tester, "the mirrored tile", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, tileGreen, 0.5)
	})
	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 2 || uploads != 3 {
		t.Fatalf("flip edit: builds=%d uploads=%d, want 2 and 3", builds, uploads)
	}

	// A window resize changes the device size, the only other rebuild.
	tester.SetSize(20, 20)
	settleFrames(t, tester, "the resized tile", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, tileGreen, 0.5)
	})
	if builds := manager.TileBuilds(); builds != 3 {
		t.Fatalf("resize: builds=%d, want 3", builds)
	}
	tester.Frame()
	if builds := manager.TileBuilds(); builds != 3 {
		t.Fatalf("steady frame after resize: builds=%d", builds)
	}

	// A display-scale change changes the device size too, and the pattern
	// keeps one source pixel per DIP.
	tester.SetScale(2)
	settleFrames(t, tester, "the 2x tile", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, tileGreen, 0.5)
	})
	image := tester.Image()
	assertBlend(t, image, 1, 1, base, tileGreen, 0.5, "2x pixel spans two device pixels")
	assertBlend(t, image, 2, 0, base, tileRed, 0.5, "2x second source pixel")
	if builds := manager.TileBuilds(); builds != 4 {
		t.Fatalf("scale 2: builds=%d, want 4", builds)
	}
	tester.Frame()
	if builds := manager.TileBuilds(); builds != 4 {
		t.Fatalf("steady frame at 2x: builds=%d", builds)
	}
}

// TestStillDrawTimeEditsUploadNothing shows Scale/Plain opacity, fill, anchor,
// and flip edits read the committed bitmap: zero decodes, uploads, or tile
// builds. Opacity 0 draws nothing, and opacity 1 hides the base.
func TestStillDrawTimeEditsUploadNothing(t *testing.T) {
	solid := color.RGBA{R: 20, G: 160, B: 90, A: 255}
	source, block := solidSurfaceFixture(t, 8, 8, solid)
	manager := NewManager(source, Options{})
	window := manager.Window("still", WindowOptions{})
	base := ui.RGB(9, 9, 9)
	basePixel := color.RGBA{R: 9, G: 9, B: 9, A: 255}
	tester := ui.NewTester(window.Frame(surfaceView(base)), 40, 30)
	source.set(block)
	settleFrames(t, tester, "the still to decode", func() bool {
		return tester.Image().RGBAAt(0, 0) == solid
	})
	if uploads := manager.BitmapUploads(); uploads != 1 {
		t.Fatalf("uploads after first draw = %d, want 1", uploads)
	}
	if builds := manager.TileBuilds(); builds != 0 {
		t.Fatalf("Scale drew %d tiles", builds)
	}

	// Opacity 0 draws nothing: the base, untinted.
	zero := block
	zero.Opacity = 0
	source.set(zero)
	settleFrames(t, tester, "opacity 0", func() bool {
		return tester.Image().RGBAAt(0, 0) == basePixel
	})

	// Opacity 1 hides the base; 0.5 moves halfway toward the source.
	source.set(block)
	settleFrames(t, tester, "opacity 1", func() bool {
		return tester.Image().RGBAAt(0, 0) == solid
	})
	half := block
	half.Opacity = 0.5
	source.set(half)
	settleFrames(t, tester, "opacity 0.5", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, solid, 0.5)
	})

	// Plain draws the 8x8 image at its natural size; the window corner is the
	// base again. The edit uploads and rebuilds nothing.
	plain := half
	plain.Fill = domainpreferences.WallpaperFillPlain
	plain.Anchor = domainpreferences.WallpaperAnchorCenter
	source.set(plain)
	settleFrames(t, tester, "Plain", func() bool {
		return tester.Image().RGBAAt(0, 0) == basePixel
	})
	assertBlend(t, tester.Image(), 20, 15, base, solid, 0.5, "Plain centers the image")

	// Anchors and flips change the sample, never the media.
	for _, anchor := range []int{
		domainpreferences.WallpaperAnchorTopLeft,
		domainpreferences.WallpaperAnchorBottomRight,
		domainpreferences.WallpaperAnchorLeft,
	} {
		next := plain
		next.Anchor = anchor
		source.set(next)
		tester.Frame()
	}
	flipped := plain
	flipped.Anchor = domainpreferences.WallpaperAnchorCenter
	flipped.FlipH = true
	flipped.FlipV = true
	source.set(flipped)
	tester.Frame()
	tester.Frame()

	if builds, uploads := manager.TileBuilds(), manager.BitmapUploads(); builds != 0 || uploads != 1 {
		t.Fatalf("draw-time edits did work: builds=%d uploads=%d, want 0 and 1", builds, uploads)
	}
}

// TestTileDropsAnAdoptedTileWhenTheFileChanges proves a new file is not drawn
// with the old pattern even while the new still loads.
func TestTileDropsAnAdoptedTileWhenTheFileChanges(t *testing.T) {
	source, block := patternSurfaceFixture(t)
	manager := NewManager(source, Options{})
	window := manager.Window("swap", WindowOptions{})
	base := ui.RGB(3, 4, 5)
	basePixel := color.RGBA{R: 3, G: 4, B: 5, A: 255}
	tester := ui.NewTester(window.Frame(surfaceView(base)), 20, 20)
	source.set(block)
	settleFrames(t, tester, "the first tile", func() bool {
		return tester.Image().RGBAAt(0, 0) == tileRed
	})

	// Point the block at a missing file: rendering is base-only, and the old
	// tile's bitmap is released, not drawn.
	missing := block
	missing.File = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd.png"
	source.mu.Lock()
	source.block = missing
	source.epoch++
	source.mu.Unlock()
	settleFrames(t, tester, "the missing file", func() bool {
		return tester.Image().RGBAAt(0, 0) == basePixel
	})
}

// hostWindowSource resolves a block per Host from a memory table, so a test
// can drive the window binding without the app runtime.
type hostWindowSource struct {
	mu        sync.Mutex
	global    domainpreferences.Wallpaper
	overrides map[model.HostID]domainpreferences.Wallpaper
	media     map[string]hostWindowMedia
}

type hostWindowMedia struct {
	info MediaInfo
	path string
}

func newHostWindowSource() *hostWindowSource {
	return &hostWindowSource{
		overrides: make(map[model.HostID]domainpreferences.Wallpaper),
		media:     make(map[string]hostWindowMedia),
	}
}

func (s *hostWindowSource) Global() domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.global
}

func (s *hostWindowSource) Effective(host model.HostID) domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host != "" {
		if block, ok := s.overrides[host]; ok {
			return block
		}
	}
	return s.global
}

func (s *hostWindowSource) Info(name string) (MediaInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	media, ok := s.media[name]
	return media.info, ok
}

func (s *hostWindowSource) Path(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.media[name].path
}

func (s *hostWindowSource) Epoch() uint64 { return 0 }

func (s *hostWindowSource) VideoAllowed() bool { return true }

func (s *hostWindowSource) add(name, path string, width, height int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.media[name] = hostWindowMedia{
		info: MediaInfo{Kind: MediaStill, Width: width, Height: height, Frames: 1,
			Pixels: int64(width) * int64(height)},
		path: path,
	}
}

func (s *hostWindowSource) setGlobal(block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.global = block
}

func (s *hostWindowSource) setOverride(host model.HostID, block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overrides[host] = block
}

// windowSolidFixture writes a solid PNG named name and registers it with the
// source, returning the block that shows it.
func windowSolidFixture(t *testing.T, source *hostWindowSource, name string, c color.RGBA) domainpreferences.Wallpaper {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	source.add(name, path, 4, 4)
	return domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// TestWindowDrawsTheFocusedHostsWallpaper binds one window to a Host provider
// and switches focus: an override Host draws its own block, a Host without an
// override and a window with no Host draw the global block, and a same-file
// Host swap uploads nothing.
func TestWindowDrawsTheFocusedHostsWallpaper(t *testing.T) {
	source := newHostWindowSource()
	redBlock := windowSolidFixture(t, source, "red.png", color.RGBA{R: 210, G: 30, B: 40, A: 255})
	greenBlock := windowSolidFixture(t, source, "green.png", color.RGBA{R: 30, G: 200, B: 90, A: 255})
	blueBlock := windowSolidFixture(t, source, "blue.png", color.RGBA{R: 40, G: 70, B: 220, A: 255})
	red := color.RGBA{R: 210, G: 30, B: 40, A: 255}
	green := color.RGBA{R: 30, G: 200, B: 90, A: 255}
	blue := color.RGBA{R: 40, G: 70, B: 220, A: 255}

	source.setGlobal(blueBlock)
	source.setOverride("host-red", redBlock)
	source.setOverride("host-green", greenBlock)

	host, hasHost := model.HostID("host-red"), true
	manager := NewManager(source, Options{})
	window := manager.Window("main", WindowOptions{
		Host: func() (model.HostID, bool) { return host, hasHost },
	})
	base := ui.RGB(0, 0, 0)
	tester := ui.NewTester(window.Frame(surfaceView(base)), 20, 20)

	settleFrames(t, tester, "the first focused Host's still", func() bool {
		return tester.Image().RGBAAt(0, 0) == red
	})
	host = "host-green"
	settleFrames(t, tester, "the second focused Host's still", func() bool {
		return tester.Image().RGBAAt(0, 0) == green
	})

	// A Host without an override draws the app-wide block, as does a window
	// that reports no focused Host.
	host = "host-global"
	settleFrames(t, tester, "a Host without an override", func() bool {
		return tester.Image().RGBAAt(0, 0) == blue
	})
	hasHost = false
	tester.Frame()
	assertPixel(t, tester.Image(), 0, 0, blue, "no focused Host")
	host, hasHost = "", true
	tester.Frame()
	assertPixel(t, tester.Image(), 0, 0, blue, "an empty focused Host")

	// A same-file block on another Host is a display-only swap: the pixels
	// stay and nothing uploads again.
	source.setOverride("host-red-copy", redBlock)
	host = "host-red-copy"
	uploads := manager.BitmapUploads()
	tester.Frame()
	tester.Frame()
	assertPixel(t, tester.Image(), 0, 0, red, "an equal block on a second Host")
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("an equal block swapped in with %d new uploads", got-uploads)
	}

	// A different opacity in the focused Host's block re-blends from the
	// shared committed bitmap without uploading anything.
	dimmed := redBlock
	dimmed.Opacity = 0.5
	source.setOverride("host-green", dimmed)
	host = "host-green"
	settleFrames(t, tester, "the dimmed focused Host", func() bool {
		return sameBlend(tester.Image().RGBAAt(0, 0), base, red, 0.5)
	})
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("a display-only Host swap uploaded %d bitmaps", got-uploads)
	}
}

// TestWindowWithoutAHostBindingDrawsTheGlobalBlock covers the window kinds
// that do not report a Host: their Wallpaper is the app-wide block even while
// another Host has an override.
func TestWindowWithoutAHostBindingDrawsTheGlobalBlock(t *testing.T) {
	source := newHostWindowSource()
	redBlock := windowSolidFixture(t, source, "red.png", color.RGBA{R: 210, G: 30, B: 40, A: 255})
	source.setGlobal(redBlock)
	source.setOverride("host-green", windowSolidFixture(t, source, "green.png", color.RGBA{R: 30, G: 200, B: 90, A: 255}))

	manager := NewManager(source, Options{})
	window := manager.Window("unbound", WindowOptions{})
	tester := ui.NewTester(window.Frame(surfaceView(ui.RGB(0, 0, 0))), 20, 20)
	settleFrames(t, tester, "the global block", func() bool {
		return tester.Image().RGBAAt(0, 0) == (color.RGBA{R: 210, G: 30, B: 40, A: 255})
	})
}

// assertPixel compares one rendered pixel.
func assertPixel(t *testing.T, img *image.RGBA, x, y int, want color.RGBA, what string) {
	t.Helper()
	if got := img.RGBAAt(x, y); got != want {
		t.Fatalf("%s: pixel (%d,%d) = %v, want %v", what, x, y, got, want)
	}
}

// assertBlend checks a pixel drawn with the wallpaper's alpha tint moved from
// base toward source, allowing one bit of rounding on any channel.
func assertBlend(t *testing.T, img *image.RGBA, x, y int, base ui.Color, source color.RGBA, opacity float64, what string) {
	t.Helper()
	if !sameBlend(img.RGBAAt(x, y), base, source, opacity) {
		t.Fatalf("%s: pixel (%d,%d) = %v, want %v over %v at %.2f",
			what, x, y, img.RGBAAt(x, y), source, base, opacity)
	}
}

// sameBlend reports whether got is base over which source shows with the
// tint's quantized alpha, as ui.RGBA quantizes opacity.
func sameBlend(got color.RGBA, base ui.Color, source color.RGBA, opacity float64) bool {
	alpha := float64(uint8(min(1, max(0, opacity))*255+0.5)) / 255
	bases := [3]uint8{base.R, base.G, base.B}
	sources := [3]uint8{source.R, source.G, source.B}
	gots := [3]uint8{got.R, got.G, got.B}
	for i := range bases {
		want := float64(bases[i])*(1-alpha) + float64(sources[i])*alpha
		if math.Abs(float64(gots[i])-want) > 2 {
			return false
		}
	}
	return got.A == 255
}
