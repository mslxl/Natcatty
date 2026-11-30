package shell

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/dropdown"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/layout"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/settings"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// The 2x2 source the motion tests show at Scale: every part of the window
// samples a different source pixel, so a moving image cannot hide as one flat
// colour.
var (
	wallpaperSurfaceTopLeft     = color.RGBA{R: 220, A: 255}
	wallpaperSurfaceTopRight    = color.RGBA{G: 220, A: 255}
	wallpaperSurfaceBottomLeft  = color.RGBA{B: 220, A: 255}
	wallpaperSurfaceBottomRight = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

// TestDesktopWallpaperSurfacesPaintTheImage checks the surfaces this ticket
// adds to the participation table: the Home sidebar and page, the native
// floating sidebar, the bars and title bar, the Dropdown root, and that an
// active navigation row stays opaque over the image.
func TestDesktopWallpaperSurfacesPaintTheImage(t *testing.T) {
	if testing.Short() {
		t.Skip("the surface tests render the desktop components")
	}
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperSurfaceWarm(t, manager, sourceColor)

	t.Run("home sidebar and page", func(t *testing.T) {
		tester := wallpaperSurfaceRender(t, manager, "home-classic", 400, 300, func(c *ui.Context) {
			layout.HomeLayout(c, layout.HomeSlots{
				Sidebar: func() {},
				Content: func() {},
			})
		})
		wallpaperSurfaceAssert(t, tester.Image(), 50, 150, sourceColor, "classic sidebar")
		wallpaperSurfaceAssert(t, tester.Image(), 396, 150, sourceColor, "classic page margin")
	})

	t.Run("page without a sidebar", func(t *testing.T) {
		tester := wallpaperSurfaceRender(t, manager, "home-no-sidebar", 300, 200, func(c *ui.Context) {
			layout.HomeLayout(c, layout.HomeSlots{Content: func() {}})
		})
		wallpaperSurfaceAssert(t, tester.Image(), 296, 100, sourceColor, "page margin without a sidebar")
	})

	t.Run("native floating sidebar and page", func(t *testing.T) {
		kit.SetStyle(kit.MacOS)
		t.Cleanup(func() { kit.SetStyle(kit.Classic) })
		tester := wallpaperSurfaceRender(t, manager, "home-native", 400, 300, func(c *ui.Context) {
			layout.HomeLayout(c, layout.HomeSlots{
				Sidebar: func() {},
				Content: func() {},
			})
		})
		wallpaperSurfaceAssert(t, tester.Image(), 50, 150, sourceColor, "floating sidebar")
		wallpaperSurfaceAssert(t, tester.Image(), 300, 150, sourceColor, "native page")
	})

	t.Run("classic pane bar", func(t *testing.T) {
		tester := wallpaperSurfaceRender(t, manager, "bar-pane", 200, 100, func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { kit.Bar(c, kit.BarPane) })
		})
		wallpaperSurfaceAssert(t, tester.Image(), 100, 5, sourceColor, "BarPane")
	})

	t.Run("classic title bar", func(t *testing.T) {
		tester := wallpaperSurfaceRender(t, manager, "title-classic", 200, 80, func(c *ui.Context) {
			kit.TitleBar(c, ui.Row(c).FillWidth().Height(40), false)
		})
		wallpaperSurfaceAssert(t, tester.Image(), 100, 10, sourceColor, "TitleBar")
	})

	t.Run("native flush title bar", func(t *testing.T) {
		kit.SetStyle(kit.MacOS)
		t.Cleanup(func() { kit.SetStyle(kit.Classic) })
		tester := wallpaperSurfaceRender(t, manager, "title-native", 200, 80, func(c *ui.Context) {
			kit.TitleBar(c, ui.Row(c).FillWidth().Height(40), true)
		})
		wallpaperSurfaceAssert(t, tester.Image(), 100, 10, sourceColor, "flush TitleBar")
	})

	t.Run("dropdown root", func(t *testing.T) {
		tester := wallpaperSurfaceRender(t, manager, "dropdown-root", 200, 200,
			dropdown.View(nil, nil, func(c *ui.Context) { ui.Column(c).Fill() }))
		wallpaperSurfaceAssert(t, tester.Image(), 100, 150, sourceColor, "dropdown root")
	})

	t.Run("nav rows stay opaque", func(t *testing.T) {
		view := func(c *ui.Context) {
			layout.HomeLayout(c, layout.HomeSlots{
				Sidebar: func() {
					kit.NavItem(c, kit.NavHome, "nav-active", icons.Settings, "Active", true)
					kit.NavItem(c, kit.NavHome, "nav-hover", icons.Settings, "Hover", false)
				},
				Content: func() {},
			})
		}
		points := []struct {
			x, y int
			what string
		}{
			{180, 20, "active row"},
			{180, 64, "hover row"},
		}
		for _, style := range []struct {
			name  string
			style kit.Style
		}{
			{"classic", kit.Classic},
			{"native", kit.MacOS},
		} {
			t.Run(style.name, func(t *testing.T) {
				kit.SetStyle(style.style)
				t.Cleanup(func() { kit.SetStyle(kit.Classic) })
				plain := ui.NewTester(view, 400, 120)
				plain.SetLocale("en")
				plain.SetDark(true)
				plain.Frame()
				restHover := plain.Image().RGBAAt(180, 64)
				plain.Move(180, 64)
				plain.Frame()
				if plain.Image().RGBAAt(180, 64) == restHover {
					t.Fatal("the hover row did not change when the pointer moved onto it")
				}
				withWallpaper := wallpaperSurfaceRender(t, manager, "nav-"+style.name, 400, 120, view)
				withWallpaper.Move(180, 64)
				withWallpaper.Frame()
				for _, p := range points {
					got := withWallpaper.Image().RGBAAt(p.x, p.y)
					want := plain.Image().RGBAAt(p.x, p.y)
					if got != want {
						t.Fatalf("%s at (%d,%d) painted %v under a Wallpaper, want the no-Wallpaper pixel %v",
							p.what, p.x, p.y, got, want)
					}
					if got == sourceColor {
						t.Fatalf("%s at (%d,%d) painted the image through", p.what, p.x, p.y)
					}
				}
			})
		}
	})
}

// TestDetachedWindowTitleAndBodyPaintTheImage uses a translucent image so the
// blend ratio names the seam. A surface's own base covers the image an outer
// surface painted, so each region shows exactly one tint: the frame's in the
// body, and the title row's own over the frame in the title. Both regions must
// move from their no-Wallpaper base toward the image.
func TestDetachedWindowTitleAndBodyPaintTheImage(t *testing.T) {
	if testing.Short() {
		t.Skip("the surface test renders a detached window")
	}
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	view := func(c *ui.Context) {
		layout.DetachedLayout(c, "Detached", nil, func() {})
	}
	tester := wallpaperSurfaceRender(t, manager, "detached", 300, 300, view)
	titleBase := tester.Image().RGBAAt(5, 5)
	bodyBase := tester.Image().RGBAAt(150, 200)

	src.show(wallpaperSurfaceBlock(imageName, domainpreferences.DefaultWallpaperOpacity))
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(5, 5) != titleBase
	})
	titleLayers := wallpaperTestBlendSurface(titleBase, tester.Image().RGBAAt(5, 5), sourceColor)
	if titleLayers != 1 {
		t.Fatalf("the detached title row painted %d layers, want its own base and one tint", titleLayers)
	}
	bodyLayers := wallpaperTestBlendSurface(bodyBase, tester.Image().RGBAAt(150, 200), sourceColor)
	if bodyLayers != 1 {
		t.Fatalf("the detached body painted %d layers, want the window frame's one", bodyLayers)
	}
}

// TestDialogsStayOpaqueUnderAWallpaper compares the same open dialog with and
// without a decoded Wallpaper bound to its window: an excluded surface calls
// no seam, so every pixel is identical.
func TestDialogsStayOpaqueUnderAWallpaper(t *testing.T) {
	if testing.Short() {
		t.Skip("the surface test renders a dialog")
	}
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	open := true
	view := func(c *ui.Context) {
		kit.Dialog(c, &open, 400, "Title", "Description", nil, nil)
	}
	render := func() *image.RGBA {
		t.Helper()
		tester := wallpaperSurfaceRender(t, manager, "dialog", 600, 400, view)
		tester.Frame()
		return wallpaperTestClone(tester.Image())
	}
	plain := render()
	src.show(wallpaperSurfaceBlock(imageName, 1))
	// Decode through a participating window so the dialog's frame could paint
	// the image if any surface asked for it.
	wallpaperSurfaceWarm(t, manager, sourceColor)
	underWallpaper := render()
	if diff := wallpaperTestPixelDiff(plain, underWallpaper); diff != 0 {
		t.Fatalf("the dialog changed %d pixels under a Wallpaper; it must stay opaque", diff)
	}
}

// TestAppLockStaysOpaqueUnderAWallpaper locks a Dropdown through the same
// LockLayout the gate draws: with the image at full opacity every body point
// matches the no-Wallpaper lock, and unlocking shows the image again.
func TestAppLockStaysOpaqueUnderAWallpaper(t *testing.T) {
	if testing.Short() {
		t.Skip("the surface test renders the App Lock screen")
	}
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	locked := func(c *ui.Context) {
		dropdown.View(nil, nil, func(c *ui.Context) {
			layout.LockLayout(c, func() {
				ui.Text(c, "Locked")
			})
		})(c)
	}
	unlocked := dropdown.View(nil, nil, func(c *ui.Context) {})
	bodyPoints := [][2]int{{20, 60}, {200, 250}, {380, 255}}

	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperSurfaceWarm(t, manager, sourceColor)
	for _, style := range []struct {
		name  string
		style kit.Style
	}{
		{"classic", kit.Classic},
		{"native", kit.MacOS},
	} {
		t.Run(style.name, func(t *testing.T) {
			kit.SetStyle(style.style)
			t.Cleanup(func() { kit.SetStyle(kit.Classic) })
			plain := ui.NewTester(locked, 400, 300)
			plain.SetLocale("en")
			plain.SetDark(true)
			plain.Frame()
			underWallpaper := wallpaperSurfaceRender(t, manager, "lock-"+style.name, 400, 300, locked)
			for _, p := range bodyPoints {
				got := underWallpaper.Image().RGBAAt(p[0], p[1])
				want := plain.Image().RGBAAt(p[0], p[1])
				if got != want {
					t.Fatalf("the locked body at (%d,%d) painted %v under a Wallpaper, want the no-Wallpaper pixel %v",
						p[0], p[1], got, want)
				}
			}
			open := wallpaperSurfaceRender(t, manager, "lock-open-"+style.name, 400, 300, unlocked)
			wallpaperSurfaceAssert(t, open.Image(), 200, 250, sourceColor, "the unlocked dropdown body")
		})
	}
}

// TestHighContrastTurnsTheWallpaperOffAndDisablesTheSection proves both halves
// of the preference: the window commits Off even with a decoded bitmap, and
// the Settings block stays visible but takes no input with a one-line reason.
func TestHighContrastTurnsTheWallpaperOffAndDisablesTheSection(t *testing.T) {
	if testing.Short() {
		t.Skip("the surface test renders Settings and the window seam")
	}
	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	base := ui.RGB(10, 20, 30)
	basePixel := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	view := func(c *ui.Context) {
		bg, draw := wallpaper.Surface(c, base)
		box := ui.Column(c).Fill().Background(bg)
		if draw != nil {
			box.Draw(draw)
		}
	}
	tester := wallpaperSurfaceRender(t, manager, "high-contrast", 40, 40, view)
	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(20, 20) == sourceColor
	})
	uploads := manager.BitmapUploads()

	tester.SetPreferences(ui.Preferences{HighContrast: true})
	tester.Frame()
	if got := tester.Image().RGBAAt(20, 20); got != basePixel {
		t.Fatalf("High Contrast painted %v, want the base only %v", got, basePixel)
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("High Contrast uploaded %d bitmaps, want no work", got-uploads)
	}
	tester.SetPreferences(ui.Preferences{})
	tester.Frame()
	if got := tester.Image().RGBAAt(20, 20); got != sourceColor {
		t.Fatalf("turning High Contrast off painted %v, want the image %v", got, sourceColor)
	}

	m := locales.In("en")
	search := settings.NewSearchState()
	search.SetArea(settings.AreaAppearance)
	settingsView := settings.ViewWithSettings(settings.Config{
		Preferences: settings.NewPreferencesState(&wallpaperSurfacePreferences{
			settings: domainpreferences.Defaults(),
		}),
		Search: search,
		Wallpaper: wallpaperSurfaceController{view: wallpaper.ViewModel{
			Block: domainpreferences.Wallpaper{
				File: "wallpaper.png", Opacity: domainpreferences.DefaultWallpaperOpacity,
				Fill:   domainpreferences.WallpaperFillScale,
				Anchor: domainpreferences.WallpaperAnchorCenter,
			},
			State: wallpaper.StateOK,
		}},
	})
	settingsTester := ui.NewTester(settingsView, 1100, 720)
	settingsTester.SetLocale("en")
	settingsTester.SetDark(true)
	settingsTester.SetPreferences(ui.Preferences{HighContrast: true})
	settingsTester.Frame()

	choose, ok := settingsTester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose())
	if !ok {
		t.Fatal("the Wallpaper section is gone under High Contrast; the block must stay")
	}
	if !choose.Disabled {
		t.Fatal("the Wallpaper controls take input under High Contrast")
	}
	if !settingsTester.HasText(m.SettingsWallpaperHighContrast()) {
		t.Fatal("the Wallpaper section does not explain why High Contrast turns it off")
	}

	settingsTester.SetPreferences(ui.Preferences{})
	settingsTester.Frame()
	choose, ok = settingsTester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose())
	if !ok {
		t.Fatal("the Wallpaper section disappeared when High Contrast turned off")
	}
	if choose.Disabled {
		t.Fatal("the Wallpaper controls stay disabled without High Contrast")
	}
	if settingsTester.HasText(m.SettingsWallpaperHighContrast()) {
		t.Fatal("the High Contrast explanation still shows when High Contrast is off")
	}
}

// wallpaperVibrantStyle marks the window surface vibrant, as a style with a
// window material does; the shipped styles are opaque.
type wallpaperVibrantStyle struct{ kit.Style }

func (s wallpaperVibrantStyle) Material(role kit.SurfaceRole) kit.Material {
	if role == kit.SurfaceWindow {
		return kit.Material{Kind: kit.MaterialVibrant}
	}
	return s.Style.Material(role)
}

// TestVibrancyIsSuppressedWhileAWallpaperIsActive proves the window frame and
// the Dropdown root leave their vibrant branch: with the image active they
// paint it, and without it they show no image.
func TestVibrancyIsSuppressedWhileAWallpaperIsActive(t *testing.T) {
	if testing.Short() {
		t.Skip("the vibrancy test renders the window material")
	}
	kit.SetStyle(wallpaperVibrantStyle{Style: kit.Classic})
	t.Cleanup(func() { kit.SetStyle(kit.Classic) })

	src, imageName, sourceColor := wallpaperTestFixture(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})
	frame := func(c *ui.Context) {
		layout.WindowFrame(c, layout.FrameOptions{Opaque: true, Vibrant: true}, func() {}, func() {})
	}
	root := func(c *ui.Context) {
		dropdown.View(nil, nil, func(c *ui.Context) { ui.Column(c).Fill() })(c)
	}
	plainFrame := wallpaperSurfaceRender(t, manager, "vibrant-frame-plain", 100, 100, frame)
	plainRoot := wallpaperSurfaceRender(t, manager, "vibrant-root-plain", 200, 200, root)
	if plainFrame.Image().RGBAAt(50, 50) == sourceColor ||
		plainRoot.Image().RGBAAt(100, 150) == sourceColor {
		t.Fatal("a vibrant surface painted the fixture before the Wallpaper was shown")
	}

	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperSurfaceWarm(t, manager, sourceColor)
	activeFrame := wallpaperSurfaceRender(t, manager, "vibrant-frame-active", 100, 100, frame)
	activeRoot := wallpaperSurfaceRender(t, manager, "vibrant-root-active", 200, 200, root)
	wallpaperSurfaceAssert(t, activeFrame.Image(), 50, 50, sourceColor, "vibrant window frame")
	wallpaperSurfaceAssert(t, activeRoot.Image(), 100, 150, sourceColor, "vibrant dropdown root")
}

// TestPaneMotionKeepsTheWallpaperGoneFromTheCopyAndFixedOnScreen drives a real
// Pane split through the production overlay: a fixed window point in the
// moving Pane's body keeps its stationary image pixel, the copy's direct fill
// is a mask, and the motion uploads and builds nothing.
func TestPaneMotionKeepsTheWallpaperGoneFromTheCopyAndFixedOnScreen(t *testing.T) {
	if testing.Short() {
		t.Skip("the motion test renders the shell")
	}
	src, imageName := wallpaperSurfacePattern(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})

	g := fakeMotionGraph(t, paneMotionPreferences(true, true, domainpreferences.MotionPopin))
	if err := g.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	g.waitForSurfaces(t, 1)
	view, wm := viewWithPaneMotion(g.state, paneMotionMode{labels: true})
	tester := ui.NewTester(manager.Window("motion-pane", wallpaper.WindowOptions{}).Frame(view), 900, 600)
	tester.SetLocale("en")
	tester.SetDark(true)
	tester.Frame()
	const x, y = 100, 450
	base := tester.Image().RGBAAt(x, y)

	// Adopting the image changes the point; its settled pixel is what the
	// window-anchored crop must show during the whole motion.
	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(x, y) != base
	})
	anchored := tester.Image().RGBAAt(x, y)
	uploads, builds := manager.BitmapUploads(), manager.TileBuilds()

	oldID, _ := g.state.FocusedPaneID(0)
	if err := g.state.SplitRight(); err != nil {
		t.Fatal(err)
	}
	g.waitForSurfaces(t, 2)
	tester.Frame()
	if wm.run == nil {
		t.Fatal("the split did not start a Pane-open run")
	}
	startFrames := wm.animationFrames
	var samples []color.RGBA
	for frame := 0; frame < 4; frame++ {
		if _, ok := tester.Find("pane-motion:" + string(oldID)); !ok {
			t.Fatalf("frame %d lost the old Pane's moving copy", frame)
		}
		samples = append(samples, tester.Image().RGBAAt(x, y))
		if frame < 3 {
			tester.Advance(40 * time.Millisecond)
			tester.Frame()
		}
	}
	for frame, got := range samples {
		if got != anchored {
			t.Fatalf("frame %d painted %v at (%d,%d), want the stationary crop %v",
				frame, got, x, y, anchored)
		}
	}
	if wm.run == nil || wm.animationFrames <= startFrames {
		t.Fatal("the Pane run asked for no animation frame")
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("Pane motion uploaded %d extra bitmaps", got-uploads)
	}
	if got := manager.TileBuilds(); got != builds {
		t.Fatalf("Pane motion built %d extra tiles", got-builds)
	}
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if got := tester.Image().RGBAAt(x, y); got != anchored {
		t.Fatalf("the settled Pane body painted %v at (%d,%d), want the image pixel %v",
			got, x, y, anchored)
	}
}

// TestTabBodyMotionBuildsItsCopyMuted drives the same Tab switch twice
// through the production body runtime: once with no Wallpaper, then with one.
// A fixed window point near the body's edge stays covered by a moving copy.
// The outgoing copy is a mask, so it paints the stationary crop there; the
// incoming copy's own surfaces are muted, so its later frames paint the exact
// no-Wallpaper copy pixels. At rest the point shows the image again, and the
// motion uploads and builds nothing.
func TestTabBodyMotionBuildsItsCopyMuted(t *testing.T) {
	if testing.Short() {
		t.Skip("the motion test renders the shell")
	}
	src, imageName := wallpaperSurfacePattern(t)
	manager := wallpaper.NewManager(src, wallpaper.Options{})

	g := fakeMotionGraph(t, tabBodyPreferences())
	for range 2 {
		if err := g.state.NewTab(); err != nil {
			t.Fatal(err)
		}
	}
	g.waitForSurfaces(t, 2)
	view, wm := viewWithPaneMotion(g.state, paneMotionMode{labels: true})
	tester := ui.NewTester(manager.Window("motion-tab", wallpaper.WindowOptions{}).Frame(view), 900, 600)
	tester.SetLocale("en")
	tester.SetDark(true)
	// Show both bodies once so a later switch builds their final layouts.
	for _, index := range []int{0, 1} {
		g.state.SelectTab(index)
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
	}
	root, ok := tester.Find("work-body-root")
	if !ok {
		t.Fatal("the work body has no label")
	}
	// Two DIPs in from the body's left edge: a switch from the last Tab to the
	// first slides the old body right and the new one in from the left, so one
	// of the two copies always covers this point.
	fixedX, fixedY := int(root.X)+2, int(root.Y+root.H/2)
	const restX, restY = 100, 450
	restBase := tester.Image().RGBAAt(restX, restY)
	fixedBase := tester.Image().RGBAAt(fixedX, fixedY)

	plain := wallpaperSurfaceTabSwitch(t, g, tester, wm, fixedX, fixedY)

	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	g.state.SelectTab(1)
	tester.Frame()
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	src.show(wallpaperSurfaceBlock(imageName, 1))
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(restX, restY) != restBase
	})
	anchored := tester.Image().RGBAAt(restX, restY)
	anchoredFixed := tester.Image().RGBAAt(fixedX, fixedY)
	if anchoredFixed == fixedBase {
		t.Fatalf("the fixed point still shows the no-Wallpaper pixel %v with the image at rest", anchoredFixed)
	}
	uploads, builds := manager.BitmapUploads(), manager.TileBuilds()

	masked := wallpaperSurfaceTabSwitch(t, g, tester, wm, fixedX, fixedY)
	if len(masked) != len(plain) {
		t.Fatalf("the two runs sampled %d and %d frames", len(masked), len(plain))
	}
	// On the phase-in frame the outgoing copy is still at rest over the whole
	// body: its outermost mask paints the stationary crop.
	if masked[0] != anchoredFixed {
		t.Fatalf("the outgoing copy painted %v at (%d,%d), want the stationary crop %v",
			masked[0], fixedX, fixedY, anchoredFixed)
	}
	// Once the incoming copy covers the point, its own surfaces are muted: the
	// pixels are exactly the copy's pixels without a Wallpaper.
	for frame := 1; frame < len(masked); frame++ {
		if masked[frame] != plain[frame] {
			t.Fatalf("frame %d painted %v at (%d,%d) under the Wallpaper, want the muted copy pixel %v",
				frame, masked[frame], fixedX, fixedY, plain[frame])
		}
	}
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("Tab motion uploaded %d extra bitmaps", got-uploads)
	}
	if got := manager.TileBuilds(); got != builds {
		t.Fatalf("Tab motion built %d extra tiles", got-builds)
	}
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if got := tester.Image().RGBAAt(restX, restY); got != anchored {
		t.Fatalf("the settled Tab body painted %v at (%d,%d), want the image pixel %v",
			got, restX, restY, anchored)
	}
}

// wallpaperSurfaceTabSwitch switches to the first Tab, asserts the body run,
// and samples the fixed point on four frames of the slide. It returns the
// window while the second body is still entering.
func wallpaperSurfaceTabSwitch(t *testing.T, g *workspaceViewGraph, tester *ui.Tester,
	wm *workspacePaneMotion, x, y int) []color.RGBA {
	t.Helper()
	g.state.SelectTab(0)
	tester.Frame()
	if wm.body == nil || wm.body.phase != bodyIn {
		t.Fatalf("the Tab switch's phase = %+v, want the incoming body", wm.body)
	}
	frames := wm.body.animationFrames
	samples := make([]color.RGBA, 0, 4)
	for frame := 0; frame < 4; frame++ {
		samples = append(samples, tester.Image().RGBAAt(x, y))
		if frame < 3 {
			tester.Advance(30 * time.Millisecond)
			tester.Frame()
		}
	}
	if wm.body.animationFrames <= frames {
		t.Fatal("the Tab body run asked for no animation frame")
	}
	return samples
}

// wallpaperSurfaceBlock is the test block naming imageName.
func wallpaperSurfaceBlock(imageName string, opacity float64) domainpreferences.Wallpaper {
	return domainpreferences.Wallpaper{
		File: imageName, Opacity: opacity,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// wallpaperSurfaceRender binds manager's window id and builds view at the
// test window's size. The bitmap is already adopted by the time the caller
// renders, so one frame paints it.
func wallpaperSurfaceRender(t *testing.T, manager *wallpaper.Manager, id string,
	width, height int, view func(*ui.Context)) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(manager.Window(id, wallpaper.WindowOptions{}).Frame(view), width, height)
	tester.SetLocale("en")
	tester.SetDark(true)
	tester.Frame()
	return tester
}

// wallpaperSurfaceWarm decodes the fixture through a participating window so
// later windows adopt the committed bitmap on their first frame.
func wallpaperSurfaceWarm(t *testing.T, manager *wallpaper.Manager, want color.RGBA) {
	t.Helper()
	tester := ui.NewTester(manager.Window("wallpaper-surface-warm", wallpaper.WindowOptions{}).Frame(func(c *ui.Context) {
		bg, draw := wallpaper.Surface(c, ui.RGB(1, 1, 1))
		box := ui.Column(c).Fill().Background(bg)
		if draw != nil {
			box.Draw(draw)
		}
	}), 80, 80)
	tester.SetDark(true)
	wallpaperTestSettle(t, tester, func() bool {
		return tester.Image().RGBAAt(10, 10) == want
	})
}

// wallpaperSurfaceAssert compares one solid pixel.
func wallpaperSurfaceAssert(t *testing.T, img *image.RGBA, x, y int, want color.RGBA, what string) {
	t.Helper()
	if got := img.RGBAAt(x, y); got != want {
		t.Fatalf("%s at (%d,%d) = %v, want %v", what, x, y, got, want)
	}
}

// wallpaperSurfacePattern writes the 2x2 quadrant fixture and returns its
// source and stored name.
func wallpaperSurfacePattern(t *testing.T) (*wallpaperTestSource, string) {
	t.Helper()
	const imageName = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png"
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, wallpaperSurfaceTopLeft)
	img.SetRGBA(1, 0, wallpaperSurfaceTopRight)
	img.SetRGBA(0, 1, wallpaperSurfaceBottomLeft)
	img.SetRGBA(1, 1, wallpaperSurfaceBottomRight)
	path := filepath.Join(t.TempDir(), imageName)
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return &wallpaperTestSource{
		info: wallpaper.MediaInfo{Kind: wallpaper.MediaStill, Width: 2, Height: 2, Frames: 1, Pixels: 4},
		path: path,
	}, imageName
}

// wallpaperSurfacePreferences is the Settings window's typed preference seam
// with defaults; the High Contrast state is a window preference, not a stored
// setting.
type wallpaperSurfacePreferences struct {
	settings domainpreferences.Settings
}

func (p *wallpaperSurfacePreferences) Settings() domainpreferences.Settings { return p.settings }

func (p *wallpaperSurfacePreferences) Update(change func(*domainpreferences.Settings)) error {
	change(&p.settings)
	return nil
}

func (*wallpaperSurfacePreferences) ResetGroup(domainpreferences.Group) error { return nil }

func (*wallpaperSurfacePreferences) ResetAll() error { return nil }

// wallpaperSurfaceController serves one Wallpaper view to the Settings
// section.
type wallpaperSurfaceController struct{ view wallpaper.ViewModel }

func (c wallpaperSurfaceController) View(wallpaper.Target) wallpaper.ViewModel { return c.view }

func (wallpaperSurfaceController) Set(wallpaper.Target, func(*domainpreferences.Wallpaper)) {}

func (wallpaperSurfaceController) Choose(wallpaper.Target) {}

func (wallpaperSurfaceController) ClearImage(wallpaper.Target) {}

func (wallpaperSurfaceController) HasOverride(model.HostID) bool { return false }

func (wallpaperSurfaceController) UseGlobalDefault(wallpaper.Target) {}
