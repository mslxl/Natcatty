package phoneshell

// Phone Wallpaper parity tests: every section window except Settings paints
// the shared image behind its frame and back bar, the Settings page edits the
// global block through the shared controls with inline import states, and the
// quick appearance bar's Wallpaper sheet edits the focused Host's override,
// marks it with a dot, and explains a Session with no Vault Host.

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	domainmodel "github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// phoneWallpaperSource is the render manager's read side for one stored still.
// It records the Host each window asks for, so the tests observe the last
// focused Host rather than only the pixels.
type phoneWallpaperSource struct {
	mu       sync.Mutex
	block    domainpreferences.Wallpaper
	info     wallpaper.MediaInfo
	path     string
	lastHost domainmodel.HostID
	hosted   bool
}

func (s *phoneWallpaperSource) Global() domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block
}

func (s *phoneWallpaperSource) Effective(host domainmodel.HostID) domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastHost, s.hosted = host, true
	return s.block
}

func (s *phoneWallpaperSource) Info(string) (wallpaper.MediaInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info, true
}

func (s *phoneWallpaperSource) Path(string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path
}

func (s *phoneWallpaperSource) Epoch() uint64 { return 0 }

func (s *phoneWallpaperSource) VideoAllowed() bool { return false }

func (s *phoneWallpaperSource) setBlock(block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = block
}

func (s *phoneWallpaperSource) effectiveHost() (domainmodel.HostID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastHost, s.hosted
}

// phoneWallpaperController is the shared controls' controller in tests: one
// view model, an override flag, and the edits the sheet and page make.
type phoneWallpaperController struct {
	view       wallpaper.ViewModel
	override   bool
	lastTarget wallpaper.Target
	chose      int
	usedGlobal int
}

func (f *phoneWallpaperController) View(target wallpaper.Target) wallpaper.ViewModel {
	f.lastTarget = target
	return f.view
}

func (f *phoneWallpaperController) Set(target wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	f.lastTarget = target
	edit(&f.view.Block)
}

func (f *phoneWallpaperController) Choose(target wallpaper.Target) {
	f.lastTarget = target
	f.chose++
}

func (f *phoneWallpaperController) ClearImage(target wallpaper.Target) {
	f.lastTarget = target
}

func (f *phoneWallpaperController) HasOverride(domainmodel.HostID) bool { return f.override }

func (f *phoneWallpaperController) UseGlobalDefault(target wallpaper.Target) {
	f.lastTarget = target
	f.override = false
	f.usedGlobal++
}

// solidPhoneWallpaper writes a solid still and returns the source with the
// block that shows it at full opacity.
func solidPhoneWallpaper(t *testing.T, c color.RGBA) (*phoneWallpaperSource, domainpreferences.Wallpaper) {
	t.Helper()
	name := strings.Repeat("a", 64) + ".png"
	path := filepath.Join(t.TempDir(), name)
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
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
	source := &phoneWallpaperSource{
		info: wallpaper.MediaInfo{Kind: wallpaper.MediaStill, Width: 8, Height: 8, Frames: 1, Pixels: 64},
		path: path,
	}
	return source, domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// animatedPhoneWallpaper writes a GIF of solid frames and returns the source
// with the block that shows it at full opacity.
func animatedPhoneWallpaper(t *testing.T, colors []color.RGBA, delayCS []int) (*phoneWallpaperSource, domainpreferences.Wallpaper) {
	t.Helper()
	name := strings.Repeat("b", 64) + ".gif"
	path := filepath.Join(t.TempDir(), name)
	palette := make(color.Palette, len(colors))
	for i, c := range colors {
		palette[i] = c
	}
	frames := make([]*image.Paletted, len(colors))
	for i := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, 8, 8), palette)
		for y := 0; y < 8; y++ {
			for x := 0; x < 8; x++ {
				frame.SetColorIndex(x, y, uint8(i))
			}
		}
		frames[i] = frame
	}
	var buffer bytes.Buffer
	if err := gif.EncodeAll(&buffer, &gif.GIF{Image: frames, Delay: delayCS}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	source := &phoneWallpaperSource{
		info: wallpaper.MediaInfo{
			Kind: wallpaper.MediaAnimated, Width: 8, Height: 8,
			Frames: len(colors), Pixels: int64(len(colors)) * 64,
		},
		path: path,
	}
	return source, domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// settleWallpaperFrames builds frames until cond holds, within a hard
// deadline; the decode runs off the UI thread, so the result is observed on
// the rendered pixels rather than slept for.
func settleWallpaperFrames(t *testing.T, tester *ui.Tester, what string, cond func() bool) {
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

// rgba converts a theme color to the pixel the headless image reports.
func rgba(c ui.Color) color.RGBA {
	return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

func wallpaperTestBlock() wallpaper.ViewModel {
	return wallpaper.ViewModel{
		Block: domainpreferences.Wallpaper{
			File: "wallpaper.png", Opacity: 0.42,
			Fill:   domainpreferences.WallpaperFillPlain,
			Anchor: domainpreferences.WallpaperAnchorTopRight,
		},
		State: wallpaper.StateOK,
	}
}

// TestPhoneSectionWindowsPaintTheWallpaperAndSettingsStaysOpaque binds the
// section windows the way Show does and renders them: the frame and back bar
// show the image for the last focused Host, and Settings, which is never
// bound, stays opaque.
func TestPhoneSectionWindowsPaintTheWallpaperAndSettingsStaysOpaque(t *testing.T) {
	red := color.RGBA{R: 230, G: 30, B: 40, A: 255}
	source, block := solidPhoneWallpaper(t, red)
	source.setBlock(block)
	manager := wallpaper.NewManager(source, wallpaper.Options{})
	shell := New(WithWallpaper(manager, &phoneWallpaperController{}))
	shell.lastFocusedHost = "host-1"
	shell.bindWallpaperWindows()

	for i := range shell.sections {
		bound := shell.sections[i].wallpaper != nil
		want := Section(i) != Settings
		if bound != want {
			t.Fatalf("section %s bound = %v, want %v", sectionKeys[i], bound, want)
		}
	}

	tester := ui.NewTester(shell.View(Hosts), 390, 844)
	settleWallpaperFrames(t, tester, "the section frame", func() bool {
		return tester.Image().RGBAAt(5, 100) == red
	})
	// The back bar paints its own participating surface; without it the
	// opaque bar would cover the frame's image with the theme background.
	if got := tester.Image().RGBAAt(200, 20); got != red {
		t.Fatalf("back bar pixel = %v, want the Wallpaper %v", got, red)
	}
	if host, ok := source.effectiveHost(); !ok || host != "host-1" {
		t.Fatalf("the section window followed Host %q (%v), want host-1", host, ok)
	}

	// The provider is read every frame, so the next focused Host swaps the
	// effective block without rebinding the window.
	shell.lastFocusedHost = "host-2"
	tester.Frame()
	if host, _ := source.effectiveHost(); host != "host-2" {
		t.Fatalf("the section window kept Host %q, want host-2", host)
	}

	settings := ui.NewTester(shell.View(Settings), 390, 844)
	settings.Frame()
	settings.Frame()
	if got := settings.Image().RGBAAt(5, 100); got == red {
		t.Fatal("Settings painted the Wallpaper in its frame")
	}
	if got := settings.Image().RGBAAt(200, 20); got == red {
		t.Fatal("Settings painted the Wallpaper in its back bar")
	}
}

// TestPhoneSettingsAppearanceEditsTheGlobalWallpaper renders the Appearance
// page's Wallpaper section through the shared controls and checks an edit goes
// to the app-wide target, not a Host override.
func TestPhoneSettingsAppearanceEditsTheGlobalWallpaper(t *testing.T) {
	m := locales.In("en")
	ctl := &phoneWallpaperController{view: wallpaperTestBlock()}
	settings := newFakeSettings()
	shell := New(WithSettings(settings), WithWallpaper(nil, ctl))
	tester := openSectionPage(t, shell, Settings, "Appearance")
	// The Wallpaper controls are the page's last section; give the test
	// window the height a phone page scrolls through so they are tappable.
	tester.SetSize(390, 1600)
	tester.SetLocale("en")
	tester.Frame()

	if !tester.HasText(m.SettingsWallpaperTitle()) {
		t.Fatalf("Appearance has no Wallpaper section: %v", tester.Texts())
	}
	if !tester.HasText(m.SettingsWallpaperDescription()) {
		t.Fatal("the Wallpaper section has no description")
	}
	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok || slider.Now != 0.42 {
		t.Fatalf("opacity slider = %+v, %v; want 0.42", slider, ok)
	}

	if err := tester.Click(m.SettingsWallpaperFillTile()); err != nil {
		t.Fatalf("click Tile: %v", err)
	}
	if ctl.lastTarget != (wallpaper.Target{}) {
		t.Fatalf("the phone Settings edited target %+v, want the global block", ctl.lastTarget)
	}
	if ctl.view.Block.Fill != domainpreferences.WallpaperFillTile {
		t.Fatalf("fill = %q, want Tile", ctl.view.Block.Fill)
	}

	if err := tester.Click(m.SettingsWallpaperChoose()); err != nil {
		t.Fatalf("click Choose Image: %v", err)
	}
	if ctl.chose != 1 || ctl.lastTarget != (wallpaper.Target{}) {
		t.Fatalf("Choose = %d target %+v, want one global choose", ctl.chose, ctl.lastTarget)
	}
}

// TestPhoneWallpaperSectionShowsTheInlineStates checks the missing, importing,
// failed (including the phone's static limits and unsupported media), and OK
// states render inline on the phone page.
func TestPhoneWallpaperSectionShowsTheInlineStates(t *testing.T) {
	m := locales.In("en")
	cases := []struct {
		name    string
		view    wallpaper.ViewModel
		message string
	}{
		{
			name:    "missing",
			view:    wallpaper.ViewModel{Block: domainpreferences.Wallpaper{File: "gone.png"}, State: wallpaper.StateMissing},
			message: m.SettingsWallpaperMissing(),
		},
		{
			name:    "importing",
			view:    wallpaper.ViewModel{State: wallpaper.StateImporting},
			message: m.SettingsWallpaperImporting(),
		},
		{
			name: "too large",
			view: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "big.png"}, State: wallpaper.StateFailed,
				Problem: wallpaper.ProblemTooLarge,
			},
			message: m.SettingsWallpaperTooLarge(),
		},
		{
			name: "too many pixels",
			view: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "dense.png"}, State: wallpaper.StateFailed,
				Problem: wallpaper.ProblemTooManyPixels,
			},
			message: m.SettingsWallpaperTooManyPixels(),
		},
		{
			name: "video",
			view: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "clip.mp4"}, State: wallpaper.StateFailed,
				Problem: wallpaper.ProblemUnsupported,
			},
			message: m.SettingsWallpaperUnsupported(),
		},
		{
			name: "video on phone",
			view: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "clip.mp4"}, State: wallpaper.StateFailed,
				Problem: wallpaper.ProblemVideoOnPhone,
			},
			message: m.SettingsWallpaperVideoOnPhone(),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctl := &phoneWallpaperController{view: c.view}
			shell := New(WithSettings(newFakeSettings()), WithWallpaper(nil, ctl))
			tester := openSectionPage(t, shell, Settings, "Appearance")
			tester.SetSize(390, 1600)
			tester.Frame()
			if !tester.HasText(c.message) {
				t.Fatalf("the %s state is not inline: %v", c.name, tester.Texts())
			}
		})
	}
}

// wallpaperSessionTab records one ready Pane for hostID with the given screen,
// on the live Session fixture the appearance tests already drive.
func wallpaperSessionTab(hostID string, screen TerminalScreen) []*phoneTab {
	tabs := liveSessionTab(screen)
	tabs[0].panes[0].host = domainvault.Host{
		ID: domainmodel.HostID(hostID), Label: "live",
	}
	return tabs
}

// openPhoneWallpaperSheet opens the quick appearance bar and its Wallpaper
// sheet for the live Pane.
func openPhoneWallpaperSheet(t *testing.T, tester *ui.Tester) {
	t.Helper()
	m := locales.In("en")
	// The sheet stacks the whole shared component; the phone test window gets
	// the height the bottom sheet uses so every control is tappable.
	tester.SetSize(390, 900)
	tester.SetLocale("en")
	if err := tester.Click("Terminal appearance for live"); err != nil {
		t.Fatalf("open the quick appearance bar: %v", err)
	}
	if err := tester.Click(m.SettingsWallpaperTitle()); err != nil {
		t.Fatalf("open the Wallpaper sheet: %v", err)
	}
	tester.Frame()
}

// TestPhoneQuickWallpaperSheetEditsTheFocusedHost opens the sheet from the
// quick bar and checks the shared controls edit the Pane's Host override and
// that Use Global Default returns to the app-wide block.
func TestPhoneQuickWallpaperSheetEditsTheFocusedHost(t *testing.T) {
	m := locales.In("en")
	ctl := &phoneWallpaperController{view: wallpaperTestBlock(), override: true}
	shell := New(WithSettings(newFakeSettings()), WithWallpaper(nil, ctl))
	shell.sessions.tabs = wallpaperSessionTab("host-1", &fakeScreen{handle: newFakeHandle("")})

	tester := sessionTester(t, shell)
	openPhoneWallpaperSheet(t, tester)

	if !tester.HasText(m.SettingsWallpaperThisHost()) {
		t.Fatalf("the sheet does not name the Host Wallpaper: %v", tester.Texts())
	}
	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok || slider.Now != 0.42 {
		t.Fatalf("the sheet opacity slider = %+v, %v; want 0.42", slider, ok)
	}
	if ctl.lastTarget != (wallpaper.Target{Host: "host-1"}) {
		t.Fatalf("the sheet viewed target %+v, want host-1", ctl.lastTarget)
	}

	if err := tester.Click(m.SettingsWallpaperUseGlobal()); err != nil {
		t.Fatalf("Use Global Default: %v", err)
	}
	tester.Frame()
	if ctl.usedGlobal != 1 || ctl.override {
		t.Fatalf("Use Global Default: %d calls, override %v", ctl.usedGlobal, ctl.override)
	}
	if !tester.HasText(m.SettingsWallpaperUsingGlobal()) {
		t.Fatalf("the sheet does not say it uses the global default: %v", tester.Texts())
	}
}

// TestPhoneQuickBarDotsTheHostOverride compares the Wallpaper button's
// top-right pixel with and without an override: the dot appears only for the
// Host that owns one.
func TestPhoneQuickBarDotsTheHostOverride(t *testing.T) {
	m := locales.In("en")
	render := func(override bool) (color.RGBA, int, int) {
		ctl := &phoneWallpaperController{view: wallpaperTestBlock(), override: override}
		shell := New(WithSettings(newFakeSettings()), WithWallpaper(nil, ctl))
		shell.sessions.tabs = wallpaperSessionTab("host-1", &fakeScreen{handle: newFakeHandle("")})
		tester := sessionTester(t, shell)
		if err := tester.Click("Terminal appearance for live"); err != nil {
			t.Fatalf("open the quick appearance bar: %v", err)
		}
		tester.Frame()
		button, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperTitle())
		if !ok {
			t.Fatalf("the quick bar has no Wallpaper button: %v", tester.AccessAll())
		}
		x := int(button.Bounds.X + button.Bounds.W - 3)
		y := int(button.Bounds.Y + 3)
		return tester.Image().RGBAAt(x, y), x, y
	}

	plain, px, py := render(false)
	marked, mx, my := render(true)
	if px != mx || py != my {
		t.Fatalf("the Wallpaper button moved between renders: (%d,%d) and (%d,%d)", px, py, mx, my)
	}
	if plain == marked {
		t.Fatalf("the override dot is not drawn at (%d,%d): both render %v", px, py, plain)
	}
}

// TestPhoneQuickWallpaperSheetExplainsASessionWithoutAHost checks a Session
// with no Vault Host keeps the sheet reachable and says why its override
// cannot apply, instead of drawing controls that edit nobody.
func TestPhoneQuickWallpaperSheetExplainsASessionWithoutAHost(t *testing.T) {
	m := locales.In("en")
	ctl := &phoneWallpaperController{view: wallpaperTestBlock()}
	shell := New(WithSettings(newFakeSettings()), WithWallpaper(nil, ctl))
	// liveSessionTab's Pane has no Vault Host, as a Quick Connect Session has.
	shell.sessions.tabs = liveSessionTab(&fakeScreen{handle: newFakeHandle("")})

	tester := sessionTester(t, shell)
	openPhoneWallpaperSheet(t, tester)

	if !tester.HasText(m.SettingsWallpaperLocalSession()) {
		t.Fatalf("the sheet does not explain the unsaved Session: %v", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity()); ok {
		t.Fatal("the unsaved Session sheet drew the override controls")
	}
	if ctl.lastTarget != (wallpaper.Target{}) {
		t.Fatalf("the unsaved Session edited target %+v", ctl.lastTarget)
	}
}

// TestPhoneTerminalBaseRevealsTheWallpaper paints the terminal base behind a
// transparent terminal: with a Wallpaper the base shows the image, and with
// none it shows the terminal's own background, not the page's.
func TestPhoneTerminalBaseRevealsTheWallpaper(t *testing.T) {
	red := color.RGBA{R: 230, G: 30, B: 40, A: 255}
	source, block := solidPhoneWallpaper(t, red)
	manager := wallpaper.NewManager(source, wallpaper.Options{})
	window := manager.Window("phone:sessions", wallpaper.WindowOptions{})
	theme := terminal.DarkTheme()

	source.setBlock(block)
	tester := ui.NewTester(window.Frame(func(c *ui.Context) {
		terminalWallpaperBase(c, theme, func() ui.Element {
			return ui.Box(c).Fill().Label("Terminal")
		})
	}), 40, 30)
	settleWallpaperFrames(t, tester, "the terminal base", func() bool {
		return tester.Image().RGBAAt(20, 15) == red
	})

	source.setBlock(domainpreferences.Wallpaper{})
	tester.Frame()
	if got, want := tester.Image().RGBAAt(20, 15), rgba(theme.Background); got != want {
		t.Fatalf("the terminal base = %v, want the terminal background %v", got, want)
	}
}

// TestPhoneBackgroundPausesAnimatedWallpaper is the phone lifecycle rule: the
// section windows' Paused binding holds the clip while the app is backgrounded,
// with no upload and no scheduled wake-up, and Foreground resumes it with the
// held frame's full delay.
func TestPhoneBackgroundPausesAnimatedWallpaper(t *testing.T) {
	red := color.RGBA{R: 230, G: 30, B: 40, A: 255}
	green := color.RGBA{G: 190, B: 40, A: 255}
	source, block := animatedPhoneWallpaper(t, []color.RGBA{red, green}, []int{4, 4})
	source.setBlock(block)
	manager := wallpaper.NewManager(source, wallpaper.Options{})
	shell := New(WithWallpaper(manager, &phoneWallpaperController{}))
	shell.lastFocusedHost = "host-1"
	shell.bindWallpaperWindows()

	tester := ui.NewTester(shell.View(Hosts), 390, 844)
	settleWallpaperFrames(t, tester, "the animated section frame", func() bool {
		return tester.Image().RGBAAt(5, 100) == red
	})
	uploads := manager.BitmapUploads()

	shell.Background()
	tester.Frame()
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("backgrounding uploaded: %d, want %d", got, uploads)
	}
	tester.Advance(10 * time.Second)
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("a backgrounded window uploaded: %d, want %d", got, uploads)
	}
	if got := tester.Image().RGBAAt(5, 100); got != red {
		t.Fatalf("a backgrounded window shows %v, want the held red frame", got)
	}

	shell.Foreground()
	tester.Frame()
	if got := manager.BitmapUploads(); got != uploads {
		t.Fatalf("foregrounding uploaded at once: %d, want %d", got, uploads)
	}
	tester.Advance(40 * time.Millisecond)
	if got := tester.Image().RGBAAt(5, 100); got != green {
		t.Fatalf("after the foreground resume: %v, want green", got)
	}
}
