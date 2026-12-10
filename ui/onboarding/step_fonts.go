package onboarding

import (
	"strings"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// fontsStep is the fonts step of the wizard. It exposes the interface font,
// the terminal font, and the terminal ligature toggle through the preferences
// service so changes apply immediately.
type fontsStep struct {
	uiFont       string
	syncedUIFont string
	hasSynced    bool
}

func (*fontsStep) Title(m locales.Messages) string { return m.OnboardingFontsTitle() }

func (*fontsStep) Description(m locales.Messages) string { return m.OnboardingFontsDescription() }

func (s *fontsStep) Body(c *ui.Context, ctx *Context) {
	disabled := ctx == nil || ctx.Preferences == nil
	settings := domainpreferences.Defaults()
	m := locales.In(c.Locale())
	if ctx != nil {
		m = ctx.Locale
		if ctx.Preferences != nil {
			settings = ctx.Preferences.Settings()
		}
	}

	if !s.hasSynced || settings.Appearance.UIFont != s.syncedUIFont {
		s.uiFont = settings.Appearance.UIFont
		s.syncedUIFont = settings.Appearance.UIFont
		s.hasSynced = true
	}

	ui.Column(c).FillWidth().MaxWidth(480).Gap(12).Disabled(disabled).Children(func() {
		kit.FormCard(c, "", "", func() {
			kit.FormRow(c, m.SettingsUIFont(), func() {
				if ui.TextInput(c, &s.uiFont).Width(230).MaxWidthPercent(100).Changed() && !disabled {
					next := s.uiFont
					if err := ctx.Preferences.Update(func(d *domainpreferences.Settings) {
						d.Appearance.UIFont = next
					}); err == nil {
						s.syncedUIFont = ctx.Preferences.Settings().Appearance.UIFont
					}
					s.invalidate(c, ctx)
				}
			})
		}).FillWidth()

		kit.FormCard(c, "", "", func() {
			s.terminalFontPicker(c, ctx, m, settings.Appearance.TerminalFontFamily, disabled)
			ligatures := !settings.Appearance.TerminalFontLigaturesOff
			if kit.FormToggle(c, m.SettingsTerminalFontLigatures(), &ligatures, nil) && !disabled {
				_ = ctx.Preferences.Update(func(d *domainpreferences.Settings) {
					d.Appearance.TerminalFontLigaturesOff = !ligatures
				})
				s.invalidate(c, ctx)
			}
		}).FillWidth()
	})
}

func (s *fontsStep) terminalFontPicker(c *ui.Context, ctx *Context, m locales.Messages, setting string, disabled bool) {
	fonts := domainpreferences.TerminalFonts()
	labels := make([]string, 0, len(fonts)+1)
	for _, font := range fonts {
		labels = append(labels, font.Name)
	}
	if _, ok := domainpreferences.LookupTerminalFont(setting); !ok && setting != "" {
		labels = append(labels, setting)
	}
	current := terminalFontLabel(setting, setting)
	chosen := current
	kit.FormRow(c, m.SettingsTerminalFontFamily(), func() {
		if ui.Select(c, &chosen, labels).Width(230).MaxWidthPercent(100).Changed() && chosen != current && !disabled {
			id := chosen
			for _, font := range fonts {
				if font.Name == chosen {
					id = font.ID
					break
				}
			}
			_ = ctx.Preferences.Update(func(d *domainpreferences.Settings) {
				d.Appearance.TerminalFontFamily = id
			})
			s.invalidate(c, ctx)
		}
	})
}

func terminalFontLabel(setting, fallback string) string {
	if font, ok := domainpreferences.LookupTerminalFont(setting); ok {
		return font.Name
	}
	if trimmed := strings.TrimSpace(setting); trimmed != "" {
		return trimmed
	}
	return fallback
}

func (*fontsStep) invalidate(c *ui.Context, ctx *Context) {
	if ctx != nil && ctx.Invalidate != nil {
		ctx.Invalidate()
		return
	}
	c.Invalidate()
}
