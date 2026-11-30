package settings

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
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
	if math.Abs(float64(preview.Bounds.W)-240) > 1 || math.Abs(float64(preview.Bounds.H)-120) > 1 {
		t.Fatalf("thumbnail = %v, want 240x120 for the 2.0 aspect", preview.Bounds)
	}
}
