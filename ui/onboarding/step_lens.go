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

	kit.Card(c, false).FillWidth().Padding(16).Gap(8).Children(func() {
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
}
