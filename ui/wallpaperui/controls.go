// Package wallpaperui draws the shared Wallpaper controls. It is pure view
// code: it draws a wallpaper.Controller and never reads files, decodes media,
// or owns Wallpaper state. The desktop Settings section, the Host override
// popover, and the phone surfaces all render this one component.
package wallpaperui

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// Options select what the controls edit. The layout, thumbnail aspect, and
// override mode arrive with later slices; this slice edits the app-wide block
// from desktop Settings.
type Options struct {
	// Target selects the Wallpaper block: the global block in this slice.
	Target wallpaper.Target
}

// Controls draws the Wallpaper media row: Choose Image…, Clear when media is
// set, and the inline import/load state. Every change applies immediately
// through the controller and asks for a frame.
func Controls(c *ui.Context, ctl wallpaper.Controller, opts Options) {
	if ctl == nil {
		return
	}
	m := locales.In(c.Locale())
	t := c.Theme()
	view := ctl.View(opts.Target)
	importing := view.State == wallpaper.StateImporting

	// The buttons carry their own accessible names, so the media row needs no
	// separate label beside the subsection title.
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		choose := kit.SecondaryButton(c, "", m.SettingsWallpaperChoose())
		if importing {
			choose = choose.Disabled(true)
		}
		if choose.Clicked() {
			ctl.Choose(opts.Target)
			c.Invalidate()
		}
		if view.Block.File != "" {
			if kit.GhostButton(c, "", m.SettingsWallpaperClear()).Clicked() {
				ctl.ClearImage(opts.Target)
				c.Invalidate()
			}
		}
	})

	switch view.State {
	case wallpaper.StateImporting:
		ui.Text(c, m.SettingsWallpaperImporting()).
			FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	case wallpaper.StateMissing:
		ui.Text(c, m.SettingsWallpaperMissing()).
			FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	case wallpaper.StateFailed:
		ui.Text(c, ProblemMessage(m, view.Problem)).
			FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
	}
}
