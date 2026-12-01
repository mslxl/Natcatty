// Package wallpaperui draws the shared Wallpaper controls. It is pure view
// code: it draws a wallpaper.Controller and never reads files, decodes media,
// or owns Wallpaper state. The desktop Settings section, the Host override
// popover, and the phone surfaces all render this one component.
package wallpaperui

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// Options select what the controls edit. A Target with a Host edits that
// Host's override and adds the override affordances; the zero Target edits the
// app-wide block from desktop Settings.
type Options struct {
	// Target selects the Wallpaper block.
	Target wallpaper.Target
	// Aspect reports the main window's width/height for the thumbnail, so the
	// preview shows the shape the Wallpaper will fill. Nil, or a non-positive
	// result, uses 16:9.
	Aspect func() float64
}

// Controls draws the shared Wallpaper controls: the composite thumbnail, the
// media row, the inline import/load state, opacity, fill, the 3x3 anchor grid,
// and the flips. Every change applies immediately through the controller and
// asks for a frame. All display edits are draw-time: they change the committed
// image's geometry, never its decode or upload.
func Controls(c *ui.Context, ctl wallpaper.Controller, opts Options) {
	if ctl == nil {
		return
	}
	m := locales.In(c.Locale())
	t := c.Theme()
	view := ctl.View(opts.Target)
	importing := view.State == wallpaper.StateImporting

	mediaRow(c, ctl, opts, view, importing, m, t)
	opacityRow(c, ctl, opts.Target, view, m, t)
	fillRow(c, ctl, opts.Target, view, m, t)
	anchorRow(c, ctl, opts.Target, view, m)
	flipRow(c, ctl, opts.Target, view, m)
	overrideRow(c, ctl, opts.Target, m, t)
}

// mediaRow is the media field of the shared controls: the Choose and Clear
// actions sit in the form's control column, and the composed preview follows
// beneath them. FormRowDetail puts both in the same two-column layout as the
// fields around them in the native Settings form; outside a form (the Host
// popover and the phone sheet) it stacks the same pieces under their label.
// The preview itself reopens the picker, so replacing an image never depends
// on finding the button.
func mediaRow(c *ui.Context, ctl wallpaper.Controller, opts Options, view wallpaper.ViewModel,
	importing bool, m locales.Messages, t *ui.Theme) {
	kit.FormRowDetail(c, m.SettingsWallpaperImage(), func() {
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
			if importing {
				ui.Text(c, m.SettingsWallpaperImporting()).
					FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
			}
		})
	}, func() {
		thumbnail(c, ctl, opts, view, importing, m, t)
		switch view.State {
		case wallpaper.StateMissing:
			ui.Text(c, m.SettingsWallpaperMissing()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case wallpaper.StateFailed:
			ui.Text(c, ProblemMessage(m, view.Problem)).
				FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
		}
	})
}

// overrideRow is the Host override's own affordance: while the Host has no
// snapshot it says the controls show the global default, and once an edit has
// created one it offers the way back.
func overrideRow(c *ui.Context, ctl wallpaper.Controller, target wallpaper.Target,
	m locales.Messages, t *ui.Theme) {
	if target.Host == "" {
		return
	}
	if !ctl.HasOverride(target.Host) {
		ui.Text(c, m.SettingsWallpaperUsingGlobal()).
			FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		return
	}
	if kit.GhostButton(c, "", m.SettingsWallpaperUseGlobal()).Clicked() {
		ctl.UseGlobalDefault(target)
		c.Invalidate()
	}
}

// thumbnail draws the composed preview for the current window aspect: the
// theme base, the still at its real opacity and fill/anchor/flip, the tile
// pattern for Tile, and the missing/failed placeholders. It always opens the
// picker (except while an import runs), so the image itself is the natural
// way to replace it.
func thumbnail(c *ui.Context, ctl wallpaper.Controller, opts Options, view wallpaper.ViewModel,
	importing bool, m locales.Messages, t *ui.Theme) {
	const height float32 = 160
	aspect := 16.0 / 9.0
	if opts.Aspect != nil {
		if reported := opts.Aspect(); reported > 0 {
			aspect = reported
		}
	}
	width := max(float32(240), min(height*float32(aspect), 480))

	label := previewDescription(m, view)
	preview := ui.ButtonBase(c).Label(label).Width(width).MaxWidthPercent(100).Height(height).Shrink(0).
		Radius(kit.M(c).Radius.Card).Border(1, t.Border).Background(t.Background).
		Justify(ui.Center).AlignItems(ui.Center)
	if !importing {
		preview.Tooltip(m.SettingsWallpaperChoose())
		if preview.Clicked() {
			ctl.Choose(opts.Target)
			c.Invalidate()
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
			// The still or poster decodes off the UI thread; the empty well
			// says so instead of looking broken.
			ui.Text(c, m.SettingsWallpaperLoading()).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		case view.Kind == wallpaper.MediaAnimated:
			// The poster is a still, so the pill is what says the wallpaper
			// moves; the thumbnail itself still costs one draw.
			ui.Row(c.Key("wallpaper-animated-pill")).Absolute().Top(6).Left(6).Children(func() {
				kit.Pill(c, m.SettingsWallpaperAnimated())
			})
		case view.Kind == wallpaper.MediaVideo:
			// MyGo exposes no video frame to copy, so the thumbnail is a
			// badge over the theme base.
			ui.Row(c.Key("wallpaper-video-pill")).Absolute().Top(6).Left(6).Children(func() {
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
			if displayFill(view) == domainpreferences.WallpaperFillTile {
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

// previewDescription is the thumbnail's accessible name: the media state, or
// the composed fill, anchor, and opacity.
func previewDescription(m locales.Messages, view wallpaper.ViewModel) string {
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
		fillLabel(m, displayFill(view)),
		anchorLabel(m, view.Block.Anchor),
		m.SettingsWallpaperOpacityValue(strconv.Itoa(percent)),
	)
}

// displayFill is the Fill the media actually draws with. Animated and video
// media cannot tile: a stored Tile draws as Scale, while the stored block
// keeps the user's choice for when still media returns.
func displayFill(view wallpaper.ViewModel) string {
	if view.Block.Fill == domainpreferences.WallpaperFillTile && view.Kind != wallpaper.MediaStill {
		return domainpreferences.WallpaperFillScale
	}
	return view.Block.Fill
}

// opacityRow pairs the continuous slider with the numeric 0-100 percentage.
// The slider announces that percentage, and the edit is stored to the block's
// two decimals.
func opacityRow(c *ui.Context, ctl wallpaper.Controller, target wallpaper.Target,
	view wallpaper.ViewModel, m locales.Messages, t *ui.Theme) {
	percent := int(math.Round(view.Block.Opacity * 100))
	kit.FormRow(c, m.SettingsWallpaperOpacity(), func() {
		// One row: the field column stacks its children, so the percentage
		// would otherwise wrap under the slider instead of trailing it.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			opacity := view.Block.Opacity
			if ui.Slider(c, &opacity, 0, 1).Width(220).
				Label(m.SettingsWallpaperOpacity()).
				Value(m.SettingsWallpaperOpacityValue(strconv.Itoa(percent))).Changed() {
				value := math.Round(opacity*100) / 100
				ctl.Set(target, func(block *domainpreferences.Wallpaper) { block.Opacity = value })
				c.Invalidate()
			}
			ui.Text(c, m.SettingsWallpaperOpacityValue(strconv.Itoa(percent))).
				Width(42).TextColor(t.TextMuted)
		})
	})
}

// fillRow offers Scale, Plain, and Tile in one radio group. Animated and video
// media cannot tile, so their Tile radio is disabled, the group shows the fill
// they actually draw with, and a one-line reason says why. Refusing the edit
// leaves the stored block untouched.
func fillRow(c *ui.Context, ctl wallpaper.Controller, target wallpaper.Target,
	view wallpaper.ViewModel, m locales.Messages, t *ui.Theme) {
	kit.FormRow(c, m.SettingsWallpaperFill(), func() {
		fill := displayFill(view)
		changed := false
		ui.RadioGroup(c, func() {
			ui.Row(c).Gap(16).Children(func() {
				for _, option := range []string{
					domainpreferences.WallpaperFillScale,
					domainpreferences.WallpaperFillPlain,
					domainpreferences.WallpaperFillTile,
				} {
					option := option
					tile := option == domainpreferences.WallpaperFillTile
					radio := ui.Radio(c, &fill, option, fillLabel(m, option))
					if tile && view.Kind != wallpaper.MediaStill {
						radio.Disabled(true)
					}
					if radio.Changed() {
						changed = true
					}
				}
			})
		}).Label(m.SettingsWallpaperFill())
		if view.Kind != wallpaper.MediaStill {
			reason := m.SettingsWallpaperTileAnimated()
			if view.Kind == wallpaper.MediaVideo {
				reason = m.SettingsWallpaperTileVideo()
			}
			ui.Text(c, reason).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		}
		if changed {
			ctl.Set(target, func(block *domainpreferences.Wallpaper) { block.Fill = fill })
			c.Invalidate()
		}
	})
}

// anchorRow is the 3x3 radio group: arrows move and choose, and each direction
// is named for assistive technology and tests. Tile disables it because the
// pattern starts at the window origin; the flips below stay enabled.
func anchorRow(c *ui.Context, ctl wallpaper.Controller, target wallpaper.Target,
	view wallpaper.ViewModel, m locales.Messages) {
	kit.FormRow(c, m.SettingsWallpaperAnchor(), func() {
		anchor := view.Block.Anchor
		changed := false
		group := ui.RadioGroup(c, func() {
			// The nine options share each row equally, so their columns line
			// up despite labels of wildly different widths ("Top left"
			// versus "Center"), and the grid narrows with a phone sheet
			// instead of overflowing it.
			for row := 0; row < 3; row++ {
				ui.Row(c).Gap(4).FillWidth().Children(func() {
					for column := 0; column < 3; column++ {
						option := row*3 + column
						if ui.Radio(c, &anchor, option, anchorLabel(m, option)).
							WidthPercent(32).Changed() {
							changed = true
						}
					}
				})
			}
		}).Label(m.SettingsWallpaperAnchor()).MaxWidth(360)
		group.Disabled(displayFill(view) == domainpreferences.WallpaperFillTile)
		if changed {
			ctl.Set(target, func(block *domainpreferences.Wallpaper) { block.Anchor = anchor })
			c.Invalidate()
		}
	})
}

// flipRow offers both mirror axes. Flips are applied at draw time; with Tile
// they bake into the precomposed pattern, which is the one tile rebuild.
func flipRow(c *ui.Context, ctl wallpaper.Controller, target wallpaper.Target,
	view wallpaper.ViewModel, m locales.Messages) {
	kit.FormRow(c, m.SettingsWallpaperFlip(), func() {
		ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
			flipH := view.Block.FlipH
			if ui.Checkbox(c, &flipH, m.SettingsWallpaperFlipHorizontal()).Changed() {
				ctl.Set(target, func(block *domainpreferences.Wallpaper) { block.FlipH = flipH })
				c.Invalidate()
			}
			flipV := view.Block.FlipV
			if ui.Checkbox(c, &flipV, m.SettingsWallpaperFlipVertical()).Changed() {
				ctl.Set(target, func(block *domainpreferences.Wallpaper) { block.FlipV = flipV })
				c.Invalidate()
			}
		})
	})
}

// fillLabel names one Wallpaper Fill.
func fillLabel(m locales.Messages, fill string) string {
	switch fill {
	case domainpreferences.WallpaperFillPlain:
		return m.SettingsWallpaperFillPlain()
	case domainpreferences.WallpaperFillTile:
		return m.SettingsWallpaperFillTile()
	default:
		return m.SettingsWallpaperFillScale()
	}
}

// anchorLabel names one of the nine anchors.
func anchorLabel(m locales.Messages, anchor int) string {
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
