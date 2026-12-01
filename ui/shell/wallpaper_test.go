package shell

import (
	"fmt"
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

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/layout"
	"github.com/mslxl/natcatty/ui/locales"
	sessionui "github.com/mslxl/natcatty/ui/session"
	"github.com/mslxl/natcatty/ui/settings"
	"github.com/mslxl/natcatty/ui/shell/state"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// wallpaperTestSource is the rendering core's Source without the app runtime:
// a mutable block and one decoded still.
type wallpaperTestSource struct {
	mu    sync.Mutex
	block domainpreferences.Wallpaper
	info  wallpaper.MediaInfo
	path  string
	epoch uint64
}

func (s *wallpaperTestSource) Global() domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block
}

func (s *wallpaperTestSource) Effective(model.HostID) domainpreferences.Wallpaper {
	return s.Global()
}

func (s *wallpaperTestSource) Info(name string) (wallpaper.MediaInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "" || name != s.block.File {
		return wallpaper.MediaInfo{}, false
	}
	return s.info, true
}

func (s *wallpaperTestSource) Path(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name != s.block.File {
		return ""
	}
	return s.path
}

func (s *wallpaperTestSource) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

func (s *wallpaperTestSource) VideoAllowed() bool { return true }

// show installs a block naming the fixture image.
func (s *wallpaperTestSource) show(block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = block
	s.epoch++
}

// clear removes the block and bumps the epoch.
func (s *wallpaperTestSource) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = domainpreferences.Wallpaper{}
	s.epoch++
}

// These colors come from the dark UI and the Netcatty Dark terminal scheme.
// The terminal's pixel positions depend on the host's font metrics.
var (
	baselinePaneBackground = color.RGBA{R: 0x18, G: 0x18, B: 0x1b, A: 0xff}
	baselineCellBackground = color.RGBA{R: 0x0d, G: 0x11, B: 0x17, A: 0xff}
	baselineCursorCell     = color.RGBA{R: 0x58, G: 0xa6, B: 0xff, A: 0xff}
	baselineExplicitCell   = color.RGBA{R: 0xff, G: 0x7b, B: 0x72, A: 0xff}
	baselineSelectionCell  = color.RGBA{R: 0x26, G: 0x4f, B: 0x78, A: 0xff}
)

// TestMainWindowWallpaperRendersCoversAndClears drives the production shell
// with a real terminal and a real decoding manager through the same window
// binding the app installs. It checks the default colors, that default cells
// reveal the image while opaque cell fills cover it, and that clearing
// restores the exact frame.
func TestMainWindowWallpaperRendersCoversAndClears(t *testing.T) {
	if testing.Short() {
		t.Skip("the wallpaper shell test renders the full shell")
	}

	factory := &typingFactory{}
	st := wallpaperTestState(t, factory)
	if err := st.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForRealSurfaces(t, st, 1)
	// A steady cursor keeps byte comparisons deterministic across the slow
	// decode frames.
	st.SetTerminalCursor(domainpreferences.CursorBlock, false)
	tr := factory.at(0)
	for i := 0; i < 80; i++ {
		tr.emit(fmt.Sprintf("history line %02d\r\n", i))
	}
	tr.emit("\x1b[41m  explicit cell background  \x1b[0m default cells here\r\n")
	tr.emit("$ ")

	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	window := manager.Window("main", wallpaper.WindowOptions{})
	tester := ui.NewTester(window.Frame(View(st)), 1200, 800)
	tester.SetLocale("en")
	tester.SetDark(true)
	tester.Frame()
	wallpaperTestSettle(t, tester, func() bool { return tester.HasText("explicit cell background") })

	baseline := wallpaperTestClone(tester.Image())
	terminal, ok := tester.Find("Terminal")
	if !ok {
		t.Fatal("the terminal is missing")
	}
	grid := image.Rect(int(terminal.X), int(terminal.Y), int(terminal.X+terminal.W), int(terminal.Y+terminal.H))
	const paneX, paneY = 4, 400
	wallpaperTestSolidColor(t, baseline, paneX, paneY, baselinePaneBackground, "Pane background")
	cell := wallpaperTestFindSolid(t, baseline, grid, baselineCellBackground, "default cell background")
	cursor := wallpaperTestFindSolid(t, baseline, grid, baselineCursorCell, "cursor cell")
	explicit := wallpaperTestFindSolid(t, baseline, grid, baselineExplicitCell, "explicit cell background")

	src.show(domainpreferences.Wallpaper{
		File: imageName, Opacity: domainpreferences.DefaultWallpaperOpacity,
		Fill: domainpreferences.WallpaperFillScale, Anchor: domainpreferences.WallpaperAnchorCenter,
	})
	// The decode runs off the UI thread; refresh frames until the image is
	// adopted. The Pane's own background is outside the live grid's padding,
	// so it moves toward the image when any nested surface paints it.
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(paneX, paneY) != baselinePaneBackground
	})
	withWallpaper := wallpaperTestClone(tester.Image())

	// The Pane background is layered: the window frame, the work body, and the
	// Pane column each paint the base and then the same 15% tint. The ratio is
	// 1-(1-0.15)^n for some small n; any other ratio means the tint or the
	// blend is wrong.
	if n := wallpaperTestBlendSurface(baseline.RGBAAt(paneX, paneY), withWallpaper.RGBAAt(paneX, paneY), sourceColor); n == 0 {
		t.Fatalf("Pane background = %v from %v, want a 15%%-per-surface blend toward %v",
			withWallpaper.RGBAAt(paneX, paneY), baseline.RGBAAt(paneX, paneY), sourceColor)
	}

	// A default cell has no explicit fill, so the live grid's base reveals the
	// Wallpaper; the pixel must move from the baseline cell colour toward the
	// image.
	if got := withWallpaper.RGBAAt(cell.X, cell.Y); got == baselineCellBackground {
		t.Fatalf("a default terminal cell stayed at the no-Wallpaper colour %v", baselineCellBackground)
	}
	if n := wallpaperTestBlendSurface(baselineCellBackground, withWallpaper.RGBAAt(cell.X, cell.Y), sourceColor); n == 0 {
		t.Fatalf("default cell = %v from %v, want a 15%%-per-surface blend toward %v",
			withWallpaper.RGBAAt(cell.X, cell.Y), baselineCellBackground, sourceColor)
	}

	// Explicit cell fills and the cursor are opaque: they cover the image and
	// keep the exact pixels the baseline draw produced.
	wallpaperTestSolidColor(t, withWallpaper, explicit.X, explicit.Y, baselineExplicitCell, "explicit cell background")
	wallpaperTestSolidColor(t, withWallpaper, cursor.X, cursor.Y, baselineCursorCell, "cursor cell")

	// Clearing the image restores every pixel of the initial frame.
	src.clear()
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(paneX, paneY) == baselinePaneBackground
	})
	if diff := wallpaperTestPixelDiff(tester.Image(), baseline); diff != 0 {
		t.Fatalf("clearing the Wallpaper left %d pixels different from the no-Wallpaper frame", diff)
	}

	// At a stronger opacity, scrolling the terminal over the image moves the
	// flow but not the window-anchored crop: the Pane background pixel stays
	// put.
	src.show(domainpreferences.Wallpaper{
		File: imageName, Opacity: 0.6,
		Fill: domainpreferences.WallpaperFillScale, Anchor: domainpreferences.WallpaperAnchorCenter,
	})
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(paneX, paneY) != baselinePaneBackground
	})
	before := wallpaperTestClone(tester.Image())
	tester.Wheel(600, 400, 0, -400)
	tester.Frame()
	tester.Frame()
	after := tester.Image()
	if diff := wallpaperTestPixelDiff(before, after); diff == 0 {
		t.Fatal("the wheel changed nothing; the scroll test observed a static frame")
	}
	if got := after.RGBAAt(paneX, paneY); got != before.RGBAAt(paneX, paneY) {
		t.Fatalf("the Wallpaper moved with the scroll at (%d,%d): %v then %v",
			paneX, paneY, before.RGBAAt(paneX, paneY), got)
	}

	// A terminal selection is opaque too: Select All paints the scheme's
	// selection colour over the image.
	m := locales.In("en")
	tester.RightClickAt(600, 700)
	tester.Frame()
	if err := tester.ChooseMenuItem(m.SessionMenuSelectAll()); err != nil {
		t.Fatalf("Select All: %v", err)
	}
	tester.Frame()
	selected := tester.Image()
	wallpaperTestSolidColor(t, selected, 600, 700, baselineSelectionCell, "selected blank cell")
}

// TestWallpaperPaintsTheWindowFrameAndWorkBody checks the two body-level
// seams the shell's Pane column sits in: an opaque WindowFrame and a WorkLayout
// with no Panes both paint their own base and the Wallpaper over it.
func TestWallpaperPaintsTheWindowFrameAndWorkBody(t *testing.T) {
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	block := domainpreferences.Wallpaper{
		File: imageName, Opacity: domainpreferences.DefaultWallpaperOpacity,
		Fill: domainpreferences.WallpaperFillScale, Anchor: domainpreferences.WallpaperAnchorCenter,
	}

	frameWindow := manager.Window("frame", wallpaper.WindowOptions{})
	frameTester := ui.NewTester(frameWindow.Frame(func(c *ui.Context) {
		layout.WindowFrame(c, layout.FrameOptions{Opaque: true}, func() {}, func() {})
	}), 200, 200)
	frameTester.SetLocale("en")
	frameTester.SetDark(true)
	frameTester.Frame()
	frameBase := frameTester.Image().RGBAAt(100, 100)

	bodyWindow := manager.Window("body", wallpaper.WindowOptions{})
	bodyTester := ui.NewTester(bodyWindow.Frame(func(c *ui.Context) {
		layout.WorkLayout(c, layout.WorkSlots{})
	}), 200, 200)
	bodyTester.SetLocale("en")
	bodyTester.SetDark(true)
	bodyTester.Frame()
	bodyBase := bodyTester.Image().RGBAAt(100, 100)

	src.show(block)
	wallpaperTestSettle(t, frameTester, func() bool {
		return frameTester.Image().RGBAAt(100, 100) != frameBase
	})
	wallpaperTestSettle(t, bodyTester, func() bool {
		return bodyTester.Image().RGBAAt(100, 100) != bodyBase
	})
	if n := wallpaperTestBlendSurface(frameBase, frameTester.Image().RGBAAt(100, 100), sourceColor); n != 1 {
		t.Fatalf("WindowFrame pixel = %v from %v, want one 15%% tint of %v",
			frameTester.Image().RGBAAt(100, 100), frameBase, sourceColor)
	}
	if n := wallpaperTestBlendSurface(bodyBase, bodyTester.Image().RGBAAt(100, 100), sourceColor); n != 1 {
		t.Fatalf("WorkLayout pixel = %v from %v, want one 15%% tint of %v",
			bodyTester.Image().RGBAAt(100, 100), bodyBase, sourceColor)
	}
}

// TestSettingsStaysOpaqueUnderAWallpaper renders the Settings window with a
// decodable Wallpaper bound as the current window and proves it draws exactly
// the same pixels as with no Wallpaper: Settings never asks the seam for a
// tint.
func TestSettingsStaysOpaqueUnderAWallpaper(t *testing.T) {
	src, imageName, _ := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})

	// Decode first through a surface that does paint, so a Settings view that
	// mistakenly asked Surface would receive a ready bitmap, not a base fill.
	warm := manager.Window("settings-warmup", wallpaper.WindowOptions{})
	warmTester := ui.NewTester(warm.Frame(func(c *ui.Context) {
		bg, draw := wallpaper.Surface(c, c.Theme().Background)
		box := ui.Column(c).Fill().Background(bg)
		if draw != nil {
			box.Draw(draw)
		}
	}), 200, 200)
	warmTester.SetDark(true)
	warmTester.Frame()
	warmBase := warmTester.Image().RGBAAt(100, 100)
	src.show(domainpreferences.Wallpaper{
		File: imageName, Opacity: domainpreferences.DefaultWallpaperOpacity,
		Fill: domainpreferences.WallpaperFillScale, Anchor: domainpreferences.WallpaperAnchorCenter,
	})
	wallpaperTestSettle(t, warmTester, func() bool {
		return warmTester.Image().RGBAAt(100, 100) != warmBase
	})

	render := func(view func(*ui.Context)) *image.RGBA {
		tester := ui.NewTester(view, 1100, 720)
		tester.SetLocale("en")
		tester.SetDark(true)
		tester.Frame()
		tester.Frame()
		return wallpaperTestClone(tester.Image())
	}
	plain := render(settings.ViewWithSettings(settings.Config{}))
	underWallpaper := render(manager.Window("settings", wallpaper.WindowOptions{}).Frame(settings.ViewWithSettings(settings.Config{})))
	if diff := wallpaperTestPixelDiff(plain, underWallpaper); diff != 0 {
		t.Fatalf("Settings changed %d pixels under a Wallpaper; it must stay opaque", diff)
	}
}

// wallpaperTestState mirrors newTypingState but supplies the production
// terminal scheme. Its opaque selection and cursor colors let the coverage
// checks compare cells against the plain no-Wallpaper pixels.
func wallpaperTestState(t *testing.T, factory *typingFactory) *state.State {
	t.Helper()
	service := appsession.NewService(factory)
	t.Cleanup(service.CloseAll)
	return state.NewState(state.WithSessions(service, func(s *appsession.Session) (state.Surface, error) {
		return sessionui.New(s,
			sessionui.WithRedraw(func() {}),
			sessionui.WithPastePolicy(func() (bool, int) { return false, 2 }),
			sessionui.WithDropAction(func() domainterminal.DropAction {
				return domainterminal.DropInsert
			}),
			sessionui.WithEncodingChange(func(domainterminal.Encoding) {}),
			sessionui.WithTerminalTheme(func() domaintheme.TerminalTheme {
				preset, _ := domaintheme.LookupTerminalTheme(domaintheme.DefaultTerminalTheme)
				return preset
			}),
		)
	}))
}

// wallpaperTestFixture writes the same solid source image every scenario uses
// and returns its source, canonical stored name, and colour.
func wallpaperTestFixture(t *testing.T) (*wallpaperTestSource, string, color.RGBA) {
	t.Helper()
	const imageName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
	sourceColor := color.RGBA{R: 40, G: 140, B: 220, A: 255}
	imagePath := filepath.Join(t.TempDir(), imageName)
	writeSolidPNG(t, imagePath, 400, 300, sourceColor)
	return &wallpaperTestSource{
		info: wallpaper.MediaInfo{Kind: wallpaper.MediaStill, Width: 400, Height: 300, Frames: 1,
			Pixels: 400 * 300},
		path: imagePath,
	}, imageName, sourceColor
}

func wallpaperTestFindSolid(t *testing.T, img *image.RGBA, bounds image.Rectangle, want color.RGBA, what string) image.Point {
	t.Helper()
	bounds = bounds.Intersect(img.Bounds()).Inset(1)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
	nextPixel:
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if img.RGBAAt(x, y) != want {
				continue
			}
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if img.RGBAAt(x+dx, y+dy) != want {
						continue nextPixel
					}
				}
			}
			return image.Pt(x, y)
		}
	}
	t.Fatalf("the terminal has no solid %s of color %v", what, want)
	return image.Point{}
}

// wallpaperTestSolidColor asserts a 3x3 solid fill of want around (x, y).
func wallpaperTestSolidColor(t *testing.T, img *image.RGBA, x, y int, want color.RGBA, what string) {
	t.Helper()
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if got := img.RGBAAt(x+dx, y+dy); got != want {
				t.Fatalf("%s near (%d,%d): pixel (%d,%d) = %v, want %v",
					what, x, y, x+dx, y+dy, got, want)
			}
		}
	}
}

// wallpaperTestBlendSurface returns which 15%-per-surface layer count matches
// the ratio from base to got toward source, or 0 when none does.
func wallpaperTestBlendSurface(base, got, source color.RGBA) int {
	ratio := wallpaperTestBlendRatio(base, got, source)
	if ratio < 0 {
		return 0
	}
	for n := 1; n <= 6; n++ {
		if math.Abs(ratio-(1-math.Pow(1-domainpreferences.DefaultWallpaperOpacity, float64(n)))) < 0.06 {
			return n
		}
	}
	return 0
}

// wallpaperTestSettle refreshes frames until cond holds or the deadline
// passes. Every pass checks the real rendered pixels.
func wallpaperTestSettle(t *testing.T, tester *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the shell never reached the expected Wallpaper state")
}

func writeSolidPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}

func wallpaperTestClone(img *image.RGBA) *image.RGBA {
	clone := image.NewRGBA(img.Bounds())
	copy(clone.Pix, img.Pix)
	return clone
}

// wallpaperTestBlendRatio returns how far got moved from base toward source on
// the channel with the most room.
func wallpaperTestBlendRatio(base, got, source color.RGBA) float64 {
	channels := [][3]uint8{
		{base.R, got.R, source.R},
		{base.G, got.G, source.G},
		{base.B, got.B, source.B},
	}
	var best [3]int
	for _, channel := range channels {
		room := int(channel[2]) - int(channel[0])
		if room < 0 {
			room = -room
		}
		if room > best[0] {
			best = [3]int{room, int(channel[1]) - int(channel[0]), int(channel[2]) - int(channel[0])}
		}
	}
	if best[0] < 24 || best[2] == 0 {
		return -1
	}
	return float64(best[1]) / float64(best[2])
}

func wallpaperTestPixelDiff(a, b image.Image) int {
	ab, bb := a.Bounds(), b.Bounds()
	if ab.Dx() != bb.Dx() || ab.Dy() != bb.Dy() {
		return ab.Dx() * ab.Dy()
	}
	n := 0
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			ar, ag, abl, aa := a.At(x, y).RGBA()
			br, bg, bbl, ba := b.At(x, y).RGBA()
			if ar != br || ag != bg || abl != bbl || aa != ba {
				n++
			}
		}
	}
	return n
}
