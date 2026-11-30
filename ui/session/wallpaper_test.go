package sessionui

import (
	"context"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// wallpaperTestController stands in for the app runtime: one view model, a
// memory-only override flag, and the edits the popover makes.
type wallpaperTestController struct {
	view       wallpaper.ViewModel
	override   bool
	lastTarget wallpaper.Target
	lastHost   model.HostID
	usedGlobal int
}

func (f *wallpaperTestController) View(target wallpaper.Target) wallpaper.ViewModel {
	f.lastTarget = target
	return f.view
}

func (f *wallpaperTestController) Set(target wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	f.lastTarget = target
	edit(&f.view.Block)
}

func (f *wallpaperTestController) Choose(target wallpaper.Target) {
	f.lastTarget = target
}

func (f *wallpaperTestController) ClearImage(target wallpaper.Target) {
	f.lastTarget = target
}

func (f *wallpaperTestController) HasOverride(host model.HostID) bool {
	f.lastHost = host
	return f.override
}

func (f *wallpaperTestController) UseGlobalDefault(target wallpaper.Target) {
	f.lastTarget = target
	f.override = false
	f.usedGlobal++
}

// newWallpaperSessionSurface opens a Session with the given Vault Host (empty
// for a local shell) and the Wallpaper controller the Pane's chrome reads.
func newWallpaperSessionSurface(t *testing.T, hostID model.HostID,
	ctl wallpaper.Controller) *Surface {
	t.Helper()
	service := appsession.NewService(actionFactory{transport: newActionTransport()})
	t.Cleanup(service.CloseAll)
	session, err := service.Open(context.Background(), appsession.StartSpec{
		Kind:   appsession.KindLocal,
		HostID: hostID,
	})
	if err != nil {
		t.Fatal(err)
	}
	surface, err := New(session, WithRedraw(func() {}), WithWallpaper(ctl))
	if err != nil {
		t.Fatalf("New surface: %v", err)
	}
	t.Cleanup(surface.Close)
	surface.SetPaneActions(PaneActions{
		Title:     "Session 1",
		MenuLabel: locales.In("en").SessionMenuFor(1),
	})
	return surface
}

// newWallpaperSessionTester draws the Pane with in-window menus, so their
// items and states are visible to accessibility and to the pointer.
func newWallpaperSessionTester(t *testing.T, surface *Surface) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetMenuPresentation(ui.PopoverMenus)
		surfaceFrame(c, surface, false)
	}, 1000, 900)
	tester.SetLocale("en")
	tester.Frame()
	return tester
}

// openWallpaperSessionMenu opens the Pane's Session menu through its own menu
// trigger.
func openWallpaperSessionMenu(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if err := tester.Click(locales.In("en").SessionMenuFor(1)); err != nil {
		t.Fatalf("open the Session menu: %v", err)
	}
	tester.Frame()
}

func readyWallpaperSessionView() wallpaper.ViewModel {
	return wallpaper.ViewModel{
		Block: domainpreferences.Wallpaper{
			File: "wallpaper.png", Opacity: 0.42,
			Fill:   domainpreferences.WallpaperFillPlain,
			Anchor: domainpreferences.WallpaperAnchorTopRight,
		},
		State: wallpaper.StateOK,
	}
}

// TestSessionMenuWallpaperItemShowsTheHostOverride checks the menu item the
// Pane opens: it exists for a Vault Host, carries the Host's override as its
// checked state, and opens the Pane's own Wallpaper popover.
func TestSessionMenuWallpaperItemShowsTheHostOverride(t *testing.T) {
	m := locales.In("en")
	ctl := &wallpaperTestController{view: readyWallpaperSessionView()}
	surface := newWallpaperSessionSurface(t, "host-1", ctl)
	tester := newWallpaperSessionTester(t, surface)

	openWallpaperSessionMenu(t, tester)
	item, ok := tester.AccessByRole(ui.RoleMenuItemCheckBox, m.SettingsWallpaperThisHost())
	if !ok {
		t.Fatalf("the Session menu has no %q item: %v", m.SettingsWallpaperThisHost(), tester.Menu())
	}
	if item.Disabled {
		t.Fatal("the Wallpaper item is disabled for a Vault Host")
	}
	if item.Checked {
		t.Fatal("the Wallpaper item is checked without an override")
	}
	if ctl.lastHost != "host-1" {
		t.Fatalf("the menu asked for Host %q, want host-1", ctl.lastHost)
	}

	ctl.override = true
	tester.CloseMenu()
	tester.Frame()
	openWallpaperSessionMenu(t, tester)
	item, ok = tester.AccessByRole(ui.RoleMenuItemCheckBox, m.SettingsWallpaperThisHost())
	if !ok {
		t.Fatal("the Session menu lost the Wallpaper item")
	}
	if !item.Checked {
		t.Fatal("the Wallpaper item is not checked with an override")
	}

	// Choosing the item opens the popover anchored to the Pane's trigger and
	// edits exactly the Session Host's target.
	if err := tester.ChooseMenuItem(m.SettingsWallpaperThisHost()); err != nil {
		t.Fatalf("choose Wallpaper (this Host): %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.SettingsWallpaperThisHost()) {
		t.Fatalf("the Wallpaper popover title is missing: %v", tester.Texts())
	}
	if ctl.lastTarget != (wallpaper.Target{Host: "host-1"}) {
		t.Fatalf("the popover viewed target %+v, want host-1", ctl.lastTarget)
	}
}

// TestSessionMenuWallpaperItemNamesTheReasonForLocalSessions keeps the item
// visible but disabled, with the one-line reason, when the Session has no
// Vault Host.
func TestSessionMenuWallpaperItemNamesTheReasonForLocalSessions(t *testing.T) {
	m := locales.In("en")
	ctl := &wallpaperTestController{view: wallpaper.ViewModel{State: wallpaper.StateOK}}
	surface := newWallpaperSessionSurface(t, "", ctl)
	tester := newWallpaperSessionTester(t, surface)

	openWallpaperSessionMenu(t, tester)
	item, ok := tester.AccessByRole(ui.RoleMenuItemCheckBox, m.SettingsWallpaperThisHost())
	if !ok {
		t.Fatalf("the local Session menu has no %q item", m.SettingsWallpaperThisHost())
	}
	if !item.Disabled {
		t.Fatal("the Wallpaper item is enabled for a local Session")
	}
	reason, ok := tester.AccessByRole(ui.RoleMenuItem, m.SettingsWallpaperLocalSession())
	if !ok || !reason.Disabled {
		t.Fatalf("the reason = %+v, %v; want a disabled item", reason, ok)
	}
	if err := tester.ChooseMenuItem(m.SettingsWallpaperThisHost()); err == nil {
		t.Fatal("a local Session chose the Wallpaper item")
	}
}

// TestSessionWallpaperDotMarksTheOverrideOnTheTrigger compares the Pane's
// trigger pixels with and without an override: the top-right dot appears only
// for the Host that owns one.
func TestSessionWallpaperDotMarksTheOverrideOnTheTrigger(t *testing.T) {
	m := locales.In("en")
	render := func(override bool) (color.RGBA, int, int) {
		ctl := &wallpaperTestController{view: wallpaper.ViewModel{State: wallpaper.StateOK}, override: override}
		surface := newWallpaperSessionSurface(t, "host-1", ctl)
		tester := newWallpaperSessionTester(t, surface)
		trigger, ok := tester.AccessByRole(ui.RoleMenuButton, m.SessionMenuFor(1))
		if !ok {
			t.Fatalf("the Pane has no Session menu trigger: %v", tester.AccessAll())
		}
		x := int(trigger.Bounds.X + trigger.Bounds.W - 3)
		y := int(trigger.Bounds.Y + 3)
		return tester.Image().RGBAAt(x, y), x, y
	}

	plain, px, py := render(false)
	marked, mx, my := render(true)
	if px != mx || py != my {
		t.Fatalf("the trigger moved between renders: (%d,%d) and (%d,%d)", px, py, mx, my)
	}
	if plain == marked {
		t.Fatalf("the override dot is not drawn at (%d,%d): both render %v", px, py, plain)
	}
}

// TestSessionWallpaperPopoverShowsValuesAndUsesTheGlobalDefault opens the
// override popover, checks the shared controls show the Host block, and
// returns to the app-wide block through Use Global Default.
func TestSessionWallpaperPopoverShowsValuesAndUsesTheGlobalDefault(t *testing.T) {
	m := locales.In("en")
	ctl := &wallpaperTestController{view: readyWallpaperSessionView(), override: true}
	surface := newWallpaperSessionSurface(t, "host-1", ctl)
	tester := newWallpaperSessionTester(t, surface)

	openWallpaperSessionMenu(t, tester)
	if err := tester.ChooseMenuItem(m.SettingsWallpaperThisHost()); err != nil {
		t.Fatalf("choose Wallpaper (this Host): %v", err)
	}
	tester.Frame()

	if !tester.HasText(m.SettingsWallpaperThisHost()) {
		t.Fatal("the popover does not name the Host Wallpaper")
	}
	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok {
		t.Fatal("the popover has no opacity slider")
	}
	if slider.Now != 0.42 || slider.Value != m.SettingsWallpaperOpacityValue("42") {
		t.Fatalf("the opacity slider reads %q at %v, want 42%%", slider.Value, slider.Now)
	}
	plain, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillPlain())
	if !ok || !plain.Checked {
		t.Fatalf("the Plain fill radio = %+v, %v", plain, ok)
	}
	anchor, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperAnchorTopRight())
	if !ok || !anchor.Checked {
		t.Fatalf("the Top-right anchor radio = %+v, %v", anchor, ok)
	}
	if ctl.lastTarget != (wallpaper.Target{Host: "host-1"}) {
		t.Fatalf("the controls edited target %+v, want host-1", ctl.lastTarget)
	}

	if err := tester.Click(m.SettingsWallpaperUseGlobal()); err != nil {
		t.Fatalf("Use Global Default: %v", err)
	}
	if ctl.usedGlobal != 1 || ctl.override {
		t.Fatalf("Use Global Default: %d calls, override %v", ctl.usedGlobal, ctl.override)
	}
	tester.Frame()
	if tester.HasText(m.SettingsWallpaperUseGlobal()) {
		t.Fatal("Use Global Default is still offered after the override was removed")
	}
	if !tester.HasText(m.SettingsWallpaperUsingGlobal()) {
		t.Fatal("the popover does not say it now uses the global default")
	}
}
