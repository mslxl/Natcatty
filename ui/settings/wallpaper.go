package settings

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
	"github.com/mslxl/natcatty/ui/wallpaperui"
)

// wallpaperSection is the Wallpaper subsection at the end of Appearance,
// after the motion form and before the group reset. It edits the app-wide
// block through the shared controls, so every later surface reuses the same
// component. Settings itself stays opaque: it never binds a wallpaper window,
// so the composite thumbnail is its only preview. aspect shapes that
// thumbnail like the main window.
func wallpaperSection(c *ui.Context, controller wallpaper.Controller,
	aspect func() float64, m locales.Messages, t *ui.Theme) {
	if controller == nil {
		return
	}
	ui.Text(c, m.SettingsWallpaperTitle()).Bold()
	ui.Text(c, m.SettingsWallpaperDescription()).
		FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	// High Contrast turns the image off at the window, so the controls keep
	// the block and its preview visible but take no edits, and the line says
	// why the image is gone.
	highContrast := c.Preferences().HighContrast
	if highContrast {
		ui.Text(c, m.SettingsWallpaperHighContrast()).
			FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	}
	controls := ui.Column(c).Children(func() {
		wallpaperui.Controls(c, controller, wallpaperui.Options{Aspect: aspect})
	})
	controls.Disabled(highContrast)
}
