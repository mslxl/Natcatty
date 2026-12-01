package settings

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// fakeWallpaperSectionController serves one Wallpaper view to the Settings
// section; this test only reads it.
type fakeWallpaperSectionController struct {
	view wallpaper.ViewModel
}

func (f *fakeWallpaperSectionController) View(wallpaper.Target) wallpaper.ViewModel {
	return f.view
}

func (f *fakeWallpaperSectionController) Set(wallpaper.Target, func(*domainpreferences.Wallpaper)) {
}

func (f *fakeWallpaperSectionController) Choose(wallpaper.Target) {}

func (f *fakeWallpaperSectionController) ClearImage(wallpaper.Target) {}

func (f *fakeWallpaperSectionController) HasOverride(model.HostID) bool { return false }

func (f *fakeWallpaperSectionController) UseGlobalDefault(wallpaper.Target) {}

// TestAppearanceWallpaperThumbnailUsesTheInjectedWindowAspect proves the
// desktop Settings section previews the Wallpaper in the main window's shape:
// the injected aspect sizes the composite thumbnail.
func TestAppearanceWallpaperThumbnailUsesTheInjectedWindowAspect(t *testing.T) {
	ctl := &fakeWallpaperSectionController{view: wallpaper.ViewModel{
		Block: domainpreferences.Wallpaper{
			File: "wallpaper.png", Opacity: domainpreferences.DefaultWallpaperOpacity,
			Fill:   domainpreferences.WallpaperFillScale,
			Anchor: domainpreferences.WallpaperAnchorCenter,
		},
		State: wallpaper.StateOK,
	}}
	prefs := newFakePreferences()
	tester := ui.NewTester(viewAt(AreaAppearance, Config{
		Preferences:     NewPreferencesState(prefs),
		Wallpaper:       ctl,
		WallpaperAspect: func() float64 { return 2 },
	}), 1100, 720)
	tester.SetLocale("en")
	m := locales.In("en")

	description := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"))
	preview, ok := tester.AccessByRole(ui.RoleButton, description)
	if !ok {
		t.Fatalf("the Settings thumbnail is not described as %q", description)
	}
	if math.Abs(float64(preview.Bounds.W)-320) > 1 || math.Abs(float64(preview.Bounds.H)-160) > 1 {
		t.Fatalf("thumbnail = %v, want 320x160 for the 2.0 aspect", preview.Bounds)
	}
}

// TestAppearanceWallpaperRowsFollowTheNativeForm proves the Wallpaper controls
// keep the macOS form's two columns like the rows around them: the media
// field's label sits left of the control column, its action and preview share
// that column's edge, and the opacity percentage stays on the slider's line
// instead of wrapping under it.
func TestAppearanceWallpaperRowsFollowTheNativeForm(t *testing.T) {
	kit.SetStyle(kit.MacOS)
	t.Cleanup(func() { kit.SetStyle(nil) })

	ctl := &fakeWallpaperSectionController{view: wallpaper.ViewModel{
		Block: domainpreferences.Wallpaper{
			File: "wallpaper.png", Opacity: domainpreferences.DefaultWallpaperOpacity,
			Fill:   domainpreferences.WallpaperFillScale,
			Anchor: domainpreferences.WallpaperAnchorCenter,
		},
		State: wallpaper.StateOK,
	}}
	prefs := newFakePreferences()
	tester := ui.NewTester(viewAt(AreaAppearance, Config{
		Preferences:     NewPreferencesState(prefs),
		Wallpaper:       ctl,
		WallpaperAspect: func() float64 { return 2 },
	}), 1100, 720)
	tester.SetLocale("en")
	m := locales.In("en")

	choose, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose())
	if !ok {
		t.Fatal("the Choose button has no accessible name")
	}
	label, ok := tester.Find(m.SettingsWallpaperImage())
	if !ok {
		t.Fatalf("the media row is not labelled %q", m.SettingsWallpaperImage())
	}
	if label.X+label.W > choose.Bounds.X+1 {
		t.Errorf("the %q label ends at %v, past the control column at %v",
			m.SettingsWallpaperImage(), label.X+label.W, choose.Bounds.X)
	}
	description := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"))
	preview, ok := tester.AccessByRole(ui.RoleButton, description)
	if !ok {
		t.Fatalf("the thumbnail is not described as %q", description)
	}
	if math.Abs(float64(preview.Bounds.X-choose.Bounds.X)) > 1 {
		t.Errorf("the thumbnail starts at %v, not in the control column at %v",
			preview.Bounds.X, choose.Bounds.X)
	}

	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok {
		t.Fatal("the opacity slider has no accessible name")
	}
	percent, ok := tester.Find(m.SettingsWallpaperOpacityValue("15"))
	if !ok {
		t.Fatal("the frame does not show the percentage")
	}
	if percent.X < slider.Bounds.X+slider.Bounds.W {
		t.Errorf("the percentage starts at %v, under the slider ending at %v",
			percent.X, slider.Bounds.X+slider.Bounds.W)
	}
	if percent.Y >= slider.Bounds.Y+slider.Bounds.H || percent.Y+percent.H <= slider.Bounds.Y {
		t.Errorf("the percentage at %v is not on the slider's line %v", percent, slider.Bounds)
	}
}
