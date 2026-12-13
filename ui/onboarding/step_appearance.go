package onboarding

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// appearanceStep configures the window theme mode (system, light, dark), the
// accent color, and the app-wide Wallpaper in one unified page. Each change
// writes immediately so the wizard itself updates on the next frame.
type appearanceStep struct{}

func (appearanceStep) Icon() string { return icons.Palette }

func (appearanceStep) Title(m locales.Messages) string { return m.OnboardingAppearanceTitle() }

func (appearanceStep) Description(m locales.Messages) string {
	return m.OnboardingAppearanceDescription()
}

func (appearanceStep) Body(c *ui.Context, ctx *Context) {
	if ctx == nil {
		return
	}
	m := ctx.Locale
	appearance := domainpreferences.Defaults().Appearance
	if ctx.Preferences != nil {
		appearance = ctx.Preferences.Settings().Appearance
	}
	disabled := ctx.Preferences == nil

	ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(0, 4, 4, 0).Children(func() {
			kit.Card(c, false).FillWidth().Padding(14, 16).Gap(12).Disabled(disabled).Children(func() {
				themePicker(c, ctx, m, appearance.ThemeMode)
				accentPicker(c, ctx, m, appearance)
			})
			renderBackgroundSection(c, ctx)
		})
	})
}

func themePicker(c *ui.Context, ctx *Context, m locales.Messages, current domainpreferences.ThemeMode) {
	modes := []domainpreferences.ThemeMode{
		domainpreferences.ThemeSystem,
		domainpreferences.ThemeLight,
		domainpreferences.ThemeDark,
	}
	chosen := max(slices.Index(modes, current), 0)
	kit.FormRow(c, m.SettingsThemeMode(), func() {
		// Wrap in a natural-width Row so the segmented control keeps its
		// compact intrinsic width instead of stretching across the whole card.
		ui.Row(c).Children(func() {
			control := ui.Segmented(c, &chosen,
				themeModeLabel(m, modes[0]),
				themeModeLabel(m, modes[1]),
				themeModeLabel(m, modes[2]),
			).Label(m.SettingsThemeMode())
			if control.Changed() && ctx.Preferences != nil {
				next := modes[min(max(chosen, 0), len(modes)-1)]
				_ = ctx.Preferences.Update(func(s *domainpreferences.Settings) {
					s.Appearance.ThemeMode = next
				})
				if ctx.Invalidate != nil {
					ctx.Invalidate()
				}
			}
		})
	})
}

func accentPicker(c *ui.Context, ctx *Context, m locales.Messages, appearance domainpreferences.Appearance) {
	kit.FormRow(c, m.SettingsAccentColor(), func() {
		ui.Row(c).Wrap().Gap(6).FillWidth().Children(func() {
			for _, preset := range domaintheme.Accents() {
				selected := appearance.AccentMode == domainpreferences.AccentCustom &&
					strings.EqualFold(appearance.AccentColor, preset.HSL)
				if kit.Swatch(c, accentName(m, preset.Name),
					uitheme.AccentColor(preset.HSL), uitheme.AccentText(preset.HSL), selected).Clicked() &&
					!selected && ctx.Preferences != nil {
					_ = ctx.Preferences.Update(func(s *domainpreferences.Settings) {
						s.Appearance.AccentMode = domainpreferences.AccentCustom
						s.Appearance.AccentColor = preset.HSL
					})
					if ctx.Invalidate != nil {
						ctx.Invalidate()
					}
				}
			}
		})
	})
}

func themeModeLabel(m locales.Messages, mode domainpreferences.ThemeMode) string {
	switch mode {
	case domainpreferences.ThemeLight:
		return m.SettingsThemeLight()
	case domainpreferences.ThemeDark:
		return m.SettingsThemeDark()
	default:
		return m.SettingsThemeSystem()
	}
}

func appearanceAccentLabel(m locales.Messages, appearance domainpreferences.Appearance) string {
	if appearance.AccentMode != domainpreferences.AccentCustom {
		return m.OnboardingRecapDefault()
	}
	for _, preset := range domaintheme.Accents() {
		if strings.EqualFold(appearance.AccentColor, preset.HSL) {
			return accentName(m, preset.Name)
		}
	}
	if custom := strings.TrimSpace(appearance.AccentColor); custom != "" {
		return custom
	}
	return m.OnboardingRecapDefault()
}

func accentName(m locales.Messages, name string) string {
	switch name {
	case "Sky":
		return m.SettingsAccentSky()
	case "Blue":
		return m.SettingsAccentBlue()
	case "Indigo":
		return m.SettingsAccentIndigo()
	case "Violet":
		return m.SettingsAccentViolet()
	case "Purple":
		return m.SettingsAccentPurple()
	case "Fuchsia":
		return m.SettingsAccentFuchsia()
	case "Pink":
		return m.SettingsAccentPink()
	case "Rose":
		return m.SettingsAccentRose()
	case "Red":
		return m.SettingsAccentRed()
	case "Orange":
		return m.SettingsAccentOrange()
	case "Amber":
		return m.SettingsAccentAmber()
	case "Yellow":
		return m.SettingsAccentYellow()
	case "Lime":
		return m.SettingsAccentLime()
	case "Green":
		return m.SettingsAccentGreen()
	case "Emerald":
		return m.SettingsAccentEmerald()
	case "Teal":
		return m.SettingsAccentTeal()
	case "Cyan":
		return m.SettingsAccentCyan()
	case "Slate":
		return m.SettingsAccentSlate()
	default:
		return name
	}
}
