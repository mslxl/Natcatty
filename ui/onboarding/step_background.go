package onboarding

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/wallpaper"
	"github.com/mslxl/natcatty/ui/wallpaperui"
)

// renderBackgroundSection draws the Wallpaper section inside the Appearance
// step: an image preview, Choose/Clear actions, and inline import/error status.
func renderBackgroundSection(c *ui.Context, ctx *Context) {
	m := locales.In(c.Locale())
	var wallpapers Wallpapers
	invalidate := c.Invalidate
	if ctx != nil {
		if ctx.Locale != (locales.Messages{}) {
			m = ctx.Locale
		}
		wallpapers = ctx.Wallpapers
		if ctx.Invalidate != nil {
			invalidate = ctx.Invalidate
		}
	}
	t := c.Theme()
	var view wallpaper.ViewModel
	if wallpapers != nil {
		view = wallpapers.View(wallpaper.Target{})
	}
	highContrast := c.Preferences().HighContrast
	disabled := wallpapers == nil || highContrast
	importing := view.State == wallpaper.StateImporting

	kit.Card(c, false).FillWidth().Padding(14, 16).Gap(10).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, m.OnboardingBackgroundTitle()).Bold()
			ui.Text(c, m.OnboardingBackgroundDescription()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})

		if highContrast {
			ui.Text(c, m.SettingsWallpaperHighContrast()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		}

		ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
			backgroundPreview(c, wallpapers, view, disabled, importing, m, t, invalidate)

			ui.Column(c).Gap(8).MinWidth(140).Grow(1).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					choose := kit.SecondaryButton(c, "", m.SettingsWallpaperChoose())
					if disabled || importing {
						choose = choose.Disabled(true)
					}
					if !disabled && !importing && choose.Clicked() {
						wallpapers.Choose(wallpaper.Target{})
						invalidate()
					}
					if view.Block.File != "" {
						clearButton := kit.GhostButton(c, "", m.SettingsWallpaperClear())
						if disabled {
							clearButton = clearButton.Disabled(true)
						}
						if !disabled && clearButton.Clicked() {
							wallpapers.ClearImage(wallpaper.Target{})
							invalidate()
						}
					}
				})

				switch view.State {
				case wallpaper.StateImporting:
					ui.Text(c, m.SettingsWallpaperImporting()).
						FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				case wallpaper.StateMissing:
					if view.Block.File == "" {
						ui.Text(c, m.SettingsWallpaperMissing()).
							FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					}
				case wallpaper.StateFailed:
					ui.Text(c, wallpaperui.ProblemMessage(m, view.Problem)).
						FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
				}
			})
		})
	})
}

func backgroundPreview(c *ui.Context, wallpapers Wallpapers, view wallpaper.ViewModel,
	disabled, importing bool, m locales.Messages, t *ui.Theme, invalidate func()) {
	preview := ui.ButtonBase(c).Label(backgroundPreviewLabel(m, view)).
		Width(210).MaxWidthPercent(100).Height(118).Shrink(0).
		Radius(kit.M(c).Radius.Card).Border(1, t.Border).Background(t.Background).
		Justify(ui.Center).AlignItems(ui.Center)
	if disabled || importing {
		preview = preview.Disabled(true)
	} else {
		preview.Tooltip(m.SettingsWallpaperChoose())
		if preview.Clicked() {
			wallpapers.Choose(wallpaper.Target{})
			invalidate()
		}
	}
	preview.Children(func() {
		switch {
		case view.Block.File == "":
			ui.Text(c, m.SettingsWallpaperNoImage()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case view.State == wallpaper.StateMissing:
			ui.Text(c, m.SettingsWallpaperMissing()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case view.State == wallpaper.StateFailed:
			ui.Text(c, m.SettingsWallpaperFailed()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case view.Preview == nil && view.Kind != wallpaper.MediaVideo:
			ui.Text(c, m.SettingsWallpaperLoading()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case view.Kind == wallpaper.MediaAnimated:
			ui.Row(c.Key("onboarding-wallpaper-animated-pill")).Absolute().Top(6).Left(6).Children(func() {
				kit.Pill(c, m.SettingsWallpaperAnimated())
			})
		case view.Kind == wallpaper.MediaVideo:
			ui.Row(c.Key("onboarding-wallpaper-video-pill")).Absolute().Top(6).Left(6).Children(func() {
				kit.Pill(c, m.SettingsWallpaperVideo())
			})
		}
	})
	preview.Draw(func(p *ui.Painter, r ui.Rect) {
		if view.Preview == nil ||
			view.State == wallpaper.StateMissing || view.State == wallpaper.StateFailed {
			return
		}
		p.Clip(r, kit.M(c).Radius.Card, func() {
			if backgroundDisplayFill(view) == domainpreferences.WallpaperFillTile {
				if view.PreviewTile == nil {
					return
				}
				scale := p.Scale()
				tile := view.PreviewTile(
					int(math.Round(float64(r.W*scale))),
					int(math.Round(float64(r.H*scale))),
					scale,
				)
				wallpaper.DrawPreviewTile(p, r, tile, view.Block.Opacity)
				return
			}
			wallpaper.DrawPreview(p, r, view.Preview, view.Block)
		})
	})
}

func backgroundPreviewLabel(m locales.Messages, view wallpaper.ViewModel) string {
	switch {
	case view.Block.File == "":
		return m.SettingsWallpaperNoImage()
	case view.State == wallpaper.StateMissing:
		return m.SettingsWallpaperMissing()
	case view.State == wallpaper.StateFailed:
		return m.SettingsWallpaperFailed()
	}
	percent := int(math.Round(view.Block.Opacity * 100))
	return m.SettingsWallpaperPreview(
		backgroundFillLabel(m, backgroundDisplayFill(view)),
		backgroundAnchorLabel(m, view.Block.Anchor),
		m.SettingsWallpaperOpacityValue(strconv.Itoa(percent)),
	)
}

func backgroundDisplayFill(view wallpaper.ViewModel) string {
	if view.Block.Fill == domainpreferences.WallpaperFillTile && view.Kind != wallpaper.MediaStill {
		return domainpreferences.WallpaperFillScale
	}
	return view.Block.Fill
}

func backgroundFillLabel(m locales.Messages, fill string) string {
	switch fill {
	case domainpreferences.WallpaperFillPlain:
		return m.SettingsWallpaperFillPlain()
	case domainpreferences.WallpaperFillTile:
		return m.SettingsWallpaperFillTile()
	default:
		return m.SettingsWallpaperFillScale()
	}
}

func backgroundAnchorLabel(m locales.Messages, anchor int) string {
	switch anchor {
	case domainpreferences.WallpaperAnchorTopLeft:
		return m.SettingsWallpaperAnchorTopLeft()
	case domainpreferences.WallpaperAnchorTop:
		return m.SettingsWallpaperAnchorTop()
	case domainpreferences.WallpaperAnchorTopRight:
		return m.SettingsWallpaperAnchorTopRight()
	case domainpreferences.WallpaperAnchorLeft:
		return m.SettingsWallpaperAnchorLeft()
	case domainpreferences.WallpaperAnchorRight:
		return m.SettingsWallpaperAnchorRight()
	case domainpreferences.WallpaperAnchorBottomLeft:
		return m.SettingsWallpaperAnchorBottomLeft()
	case domainpreferences.WallpaperAnchorBottom:
		return m.SettingsWallpaperAnchorBottom()
	case domainpreferences.WallpaperAnchorBottomRight:
		return m.SettingsWallpaperAnchorBottomRight()
	default:
		return m.SettingsWallpaperAnchorCenter()
	}
}
