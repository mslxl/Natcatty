package onboarding

import (
	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// lensStep lets the user choose between Lens command blocks and a classic raw
// terminal screen. It edits the terminal settings service's RawTerminalMode
// directly — its inverse — so the choice persists to the same document the
// Settings window edits and applies to sessions immediately.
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

	termFont := domainpreferences.TerminalFontFamily(domainpreferences.DefaultTerminalFont)
	if ctx != nil && ctx.Preferences != nil {
		termFont = domainpreferences.TerminalFontFamily(ctx.Preferences.Settings().Appearance.TerminalFontFamily)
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
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Wrap().Children(func() {
				s.modeCard(c, t,
					m.OnboardingLensModeBlocks(), m.OnboardingLensModeBlocksDesc(),
					icons.WandSparkles, true, lensOn, disabled,
					func() { setLens(true) },
					func() { lensBlocksPreview(c, termFont) },
				)
				s.modeCard(c, t,
					m.OnboardingLensModeRaw(), m.OnboardingLensModeRawDesc(),
					icons.Terminal, false, !lensOn, disabled,
					func() { setLens(false) },
					func() { rawTerminalPreview(c, termFont) },
				)
			})

			if s.saveFailed {
				ui.Text(c, m.SettingsTerminalSaveFailed()).
					FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
			}
		})
	})
}

func (*lensStep) modeCard(c *ui.Context, t *ui.Theme, title, desc, icon string,
	beta, selected, disabled bool, onClick, preview func()) {
	border := t.Border
	bg := t.Surface
	if selected {
		border = t.Accent
		bg = t.Background.Mix(t.Accent, 0.08)
	}
	card := ui.ButtonBase(c).Label(title).Grow(1).MinWidth(210).Padding(12).
		Radius(kit.M(c).Radius.Card).Border(1, border).Background(bg).
		Justify(ui.Start).Disabled(disabled)
	if !disabled && !selected && card.Hovered() {
		card.Background(kit.Subtle(t))
	}
	if !disabled && card.Clicked() {
		onClick()
	}
	card.Children(func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			preview()
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					iconColor := t.TextMuted
					if selected {
						iconColor = t.Accent
					}
					kit.IconSized(c, icon, 15).TextColor(iconColor).Shrink(0)
					ui.Text(c, title).FontSize(13).Bold().Grow(1).MinWidth(0)
					if beta {
						kit.Pill(c, "Beta")
					}
					if selected {
						kit.IconSized(c, icons.CircleCheck, 16).TextColor(t.Accent).Shrink(0)
					} else {
						ui.Box(c).Size(15, 15).Radius(8).Border(1, t.Border).Shrink(0)
					}
				})
				ui.Text(c, desc).FontSize(12).TextColor(t.TextMuted).MinHeight(34)
			})
		})
	})
}

// lensBlocksPreview draws a realistic dark mini-terminal showing two discrete
// Lens command cards with exit status and duration badges.
func lensBlocksPreview(c *ui.Context, font string) {
	canvasBG := ui.Hex("#11161E")
	cardBG := ui.Hex("#1B2330")
	cardBorder := ui.RGBA(255, 255, 255, 0.10)
	cmdColor := ui.Hex("#7DD3FC")
	outColor := ui.Hex("#CBD5E1")
	okColor := ui.Hex("#3ECF8E")

	ui.Column(c).FillWidth().Height(134).Padding(10).Gap(8).Radius(8).
		Background(canvasBG).Border(1, cardBorder).Clip().Children(func() {
		lensMiniBlock(c, font, cardBG, cardBorder, cmdColor, outColor, okColor,
			"$ git status", "12ms", "On branch main")
		lensMiniBlock(c, font, cardBG, cardBorder, cmdColor, outColor, okColor,
			"$ ls -la", "4ms", "README.md  go.mod")
	})
}

func lensMiniBlock(c *ui.Context, font string, bg, border, cmdColor, outColor, okColor ui.Color,
	command, duration, output string) {
	ui.Column(c).FillWidth().Padding(7, 9).Gap(3).Radius(6).
		Background(bg).Border(1, border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, command).Font(font).FontSize(11).TextColor(cmdColor).SingleLine().Grow(1).MinWidth(0)
			ui.Box(c).Size(6, 6).Radius(3).Background(okColor).Shrink(0)
			ui.Text(c, duration).Font(font).FontSize(10).TextColor(okColor).SingleLine().Shrink(0)
		})
		ui.Text(c, output).Font(font).FontSize(11).TextColor(outColor).SingleLine()
	})
}

// rawTerminalPreview draws a realistic dark mini-terminal showing one unbroken
// traditional shell stream at the same height as lensBlocksPreview.
func rawTerminalPreview(c *ui.Context, font string) {
	canvasBG := ui.Hex("#11161E")
	border := ui.RGBA(255, 255, 255, 0.10)
	promptColor := ui.Hex("#7DD3FC")
	textColor := ui.Hex("#CBD5E1")
	mutedColor := ui.Hex("#94A3B8")

	ui.Column(c).FillWidth().Height(134).Padding(10, 12).Gap(3).Radius(8).
		Background(canvasBG).Border(1, border).Clip().Children(func() {
		ui.Text(c, "dev@host:~$ git status").Font(font).FontSize(11).TextColor(promptColor).SingleLine()
		ui.Text(c, "On branch main").Font(font).FontSize(11).TextColor(textColor).SingleLine()
		ui.Text(c, "nothing to commit").Font(font).FontSize(11).TextColor(mutedColor).SingleLine()
		ui.Text(c, "dev@host:~$ ls -la").Font(font).FontSize(11).TextColor(promptColor).SingleLine()
		ui.Text(c, "README.md  go.mod").Font(font).FontSize(11).TextColor(textColor).SingleLine()
		ui.Text(c, "dev@host:~$ _").Font(font).FontSize(11).TextColor(promptColor).SingleLine()
	})
}
