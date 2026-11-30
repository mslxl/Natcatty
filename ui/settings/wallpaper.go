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
	wallpaperui.Controls(c, controller, wallpaperui.Options{Aspect: aspect})
}
