package onboarding

import (
	"github.com/egoist/mygo/ui"

	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// lensStep lets the user turn Lens command blocks on or off. It edits the
// terminal settings service's RawTerminalMode directly — its inverse — so the
// choice persists to the same document the Settings window edits and applies
// to sessions immediately.
type lensStep struct {
	saveFailed bool
}

func (*lensStep) Icon() string { return icons.WandSparkles }

func (*lensStep) Title(m locales.Messages) string { return m.OnboardingLensTitle() }

func (*lensStep) Description(m locales.Messages) string { return m.OnboardingLensDescription() }

func (s *lensStep) Body(c *ui.Context, ctx *Context) {
	m := locales.In(c.Locale())
	if ctx != nil && ctx.Locale != (locales.Messages{}) {
		m = ctx.Locale
	}
	t := c.Theme()

	disabled := ctx == nil || ctx.TerminalSettings == nil
	lensOn := !domainterminal.Defaults().RawTerminalMode
	if !disabled {
		lensOn = !ctx.TerminalSettings.Settings().RawTerminalMode
	}

	setLens := func(enable bool) {
		if disabled || enable == lensOn {
			return
		}
		s.saveFailed = ctx.TerminalSettings.SetRawTerminalMode(!enable) != nil
		if ctx.Invalidate != nil {
			ctx.Invalidate()
		}
	}

	ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(0, 4, 4, 0).Children(func() {
			ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
				s.modeCard(c, t, m.OnboardingLensTitle(), icons.WandSparkles, true, lensOn, disabled, func() {
					setLens(true)
				}, func() {
					// Visual schematic of stacked Lens command blocks.
					ui.Column(c).FillWidth().Padding(8).Gap(6).Radius(8).
						Background(t.Background).Border(1, t.Border).Children(func() {
						ui.Column(c).FillWidth().Padding(6, 8).Gap(3).Radius(6).
							Background(kit.Muted(t)).Border(1, t.Border).Children(func() {
							ui.Text(c, "$ ls -la").FontSize(11).TextColor(t.Accent)
							ui.Box(c).WidthPercent(70).Height(4).Radius(2).Background(kit.Strong(t))
						})
						ui.Column(c).FillWidth().Padding(6, 8).Gap(3).Radius(6).
							Background(kit.Muted(t)).Border(1, t.Border).Children(func() {
							ui.Text(c, "$ git status").FontSize(11).TextColor(t.Accent)
							ui.Box(c).WidthPercent(55).Height(4).Radius(2).Background(kit.Strong(t))
						})
					})
				})

				s.modeCard(c, t, m.SettingsStartupTerminal(), icons.Terminal, false, !lensOn, disabled, func() {
					// Visual schematic of one continuous raw terminal screen.
					setLens(false)
				}, func() {
					ui.Column(c).FillWidth().Padding(10).Gap(5).Radius(8).
						Background(t.Background).Border(1, t.Border).Children(func() {
						ui.Text(c, "$ ls -la").FontSize(11).TextColor(t.TextMuted)
						ui.Box(c).WidthPercent(75).Height(4).Radius(2).Background(kit.Strong(t))
						ui.Text(c, "$ git status").FontSize(11).TextColor(t.TextMuted)
						ui.Box(c).WidthPercent(60).Height(4).Radius(2).Background(kit.Strong(t))
						ui.Box(c).WidthPercent(40).Height(4).Radius(2).Background(kit.Strong(t))
						ui.Text(c, "$ _").FontSize(11).TextColor(t.TextMuted)
					})
				})
			})

			kit.Card(c, false).FillWidth().Padding(14, 16).Gap(8).Children(func() {
				ui.Text(c, m.SettingsRawTerminalModeTitle()).Bold()
				ui.Text(c, m.SettingsRawTerminalModeDescription()).
					FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					cb := ui.Checkbox(c, &lensOn, m.SettingsRawTerminalModeEnabled()).Disabled(disabled)
					kit.IconSized(c, icons.WandSparkles, 14).TextColor(t.Accent).Tooltip("Beta")
					if !disabled && cb.Changed() {
						s.saveFailed = ctx.TerminalSettings.SetRawTerminalMode(!lensOn) != nil
						if ctx.Invalidate != nil {
							ctx.Invalidate()
						}
					}
				})
				if s.saveFailed {
					ui.Text(c, m.SettingsTerminalSaveFailed()).
						FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
				}
			})
		})
	})
}

func (*lensStep) modeCard(c *ui.Context, t *ui.Theme, title, icon string, beta, selected, disabled bool, onClick, preview func()) {
	border := t.Border
	bg := t.Surface
	if selected {
		border = t.Accent
		bg = t.Background.Mix(t.Accent, 0.08)
	}
	card := ui.ButtonBase(c).Label(title).Grow(1).MinWidth(190).Padding(12).
		Radius(kit.M(c).Radius.Card).Border(1, border).Background(bg).Disabled(disabled)
	if !disabled && !selected && card.Hovered() {
		card.Background(kit.Subtle(t))
	}
	if !disabled && card.Clicked() {
		onClick()
	}
	card.Children(func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			preview()
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				iconColor := t.TextMuted
				if selected {
					iconColor = t.Accent
				}
				kit.IconSized(c, icon, 15).TextColor(iconColor)
				ui.Text(c, title).Bold().Grow(1).MinWidth(0)
				if beta {
					kit.Pill(c, "Beta")
				}
				if selected {
					kit.IconSized(c, icons.CircleCheck, 16).TextColor(t.Accent)
				}
			})
		})
	})
}
