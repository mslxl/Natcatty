package onboarding

import (
	"strings"

	"github.com/egoist/mygo/ui"

	appsync "github.com/mslxl/natcatty/application/sync"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// doneStep is the final step of the wizard. It reads the live settings from
// the wizard's ports to recap every choice made across the earlier steps, so
// the user can confirm their setup or go back to adjust anything before
// finishing. The "Start using" action itself belongs to the wizard footer.
type doneStep struct{}

func (doneStep) Icon() string { return icons.CircleCheck }

type recapRow struct {
	key   string
	label string
	value string
}

func (doneStep) Title(m locales.Messages) string { return m.OnboardingDoneTitle() }

func (doneStep) Description(m locales.Messages) string { return m.OnboardingDoneDescription() }

func (doneStep) Body(c *ui.Context, ctx *Context) {
	m := locales.In(c.Locale())
	if ctx != nil && ctx.Locale != (locales.Messages{}) {
		m = ctx.Locale
	}
	t := c.Theme()
	rows := recapRows(c, ctx, m)

	ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).Children(func() {
		kit.Card(c, false).FillWidth().Padding(8, 16).Gap(0).Children(func() {
			for i, row := range rows {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Border)
				}
				ui.Row(c.Key("onboarding-recap-"+row.key)).
					FillWidth().Padding(8, 0).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, row.label).
						FontSize(kit.M(c).Font.Footnote).
						TextColor(t.TextMuted).
						MinWidth(110).
						Shrink(0)
					ui.Text(c, row.value).
						FontSize(kit.M(c).Font.Body).
						FontWeight(500).
						Grow(1).
						MinWidth(140)
				})
			}
		})
	})
}

func recapRows(c *ui.Context, ctx *Context, m locales.Messages) []recapRow {
	settings := domainpreferences.Defaults()
	if ctx != nil && ctx.Preferences != nil {
		settings = ctx.Preferences.Settings()
	}

	return []recapRow{
		{key: "language", label: m.OnboardingLanguageTitle(), value: recapLanguageValue(c.Locale())},
		{key: "sync", label: m.OnboardingSyncTitle(), value: recapSyncValue(ctx, m)},
		{key: "appearance", label: m.OnboardingAppearanceTitle(), value: recapAppearanceValue(settings.Appearance, m)},
		{key: "background", label: m.OnboardingBackgroundTitle(), value: recapBackgroundValue(ctx, m)},
		{key: "fonts", label: m.OnboardingFontsTitle(), value: recapFontsValue(settings.Appearance, m)},
		{key: "lens", label: m.OnboardingLensTitle(), value: recapLensValue(ctx, m)},
		{key: "startup", label: m.OnboardingStartupTitle(), value: startupLandingLabel(m, settings.Layout.StartupLanding)},
	}
}

func recapLanguageValue(locale string) string {
	tags := locales.Tags()
	if len(tags) == 0 {
		return locale
	}
	return languageLabel(activeLocaleTag(locale, tags))
}

func recapSyncValue(ctx *Context, m locales.Messages) string {
	if ctx == nil || ctx.Sync == nil {
		return m.OnboardingRecapNotConfigured()
	}
	snapshot := ctx.Sync.Snapshot()
	if !snapshot.Connected {
		return m.OnboardingRecapNotConfigured()
	}
	provider := syncProviderName(snapshot.Provider, m)
	detail := recapSyncDetail(snapshot)
	if detail == "" {
		return provider
	}
	return provider + " · " + detail
}

func recapSyncDetail(snapshot appsync.Snapshot) string {
	switch appsync.NormalizeProvider(snapshot.Provider) {
	case appsync.ProviderWebDAV:
		if endpoint := strings.TrimSpace(snapshot.WebDAVEndpoint); endpoint != "" {
			return endpoint
		}
	case appsync.ProviderS3:
		if endpoint := strings.TrimSpace(snapshot.S3Endpoint); endpoint != "" {
			return endpoint
		}
		if bucket := strings.TrimSpace(snapshot.S3Bucket); bucket != "" {
			return bucket
		}
	}
	return strings.TrimSpace(snapshot.Login)
}

func recapAppearanceValue(appearance domainpreferences.Appearance, m locales.Messages) string {
	return themeModeLabel(m, appearance.ThemeMode) + " · " + appearanceAccentLabel(m, appearance)
}

func recapBackgroundValue(ctx *Context, m locales.Messages) string {
	if ctx == nil || ctx.Wallpapers == nil {
		return m.SettingsWallpaperNoImage()
	}
	view := ctx.Wallpapers.View(wallpaper.Target{})
	switch {
	case view.Block.File == "":
		return m.SettingsWallpaperNoImage()
	case view.State == wallpaper.StateMissing:
		return m.SettingsWallpaperMissing()
	case view.State == wallpaper.StateFailed:
		return m.SettingsWallpaperFailed()
	case view.Kind == wallpaper.MediaVideo:
		return m.SettingsWallpaperVideo()
	case view.Kind == wallpaper.MediaAnimated:
		return m.SettingsWallpaperAnimated()
	default:
		return m.OnboardingRecapWallpaperSet()
	}
}

func recapFontsValue(appearance domainpreferences.Appearance, m locales.Messages) string {
	uiFont := strings.TrimSpace(appearance.UIFont)
	if uiFont == "" {
		uiFont = m.OnboardingRecapDefault()
	}
	termFont := terminalFontLabel(appearance.TerminalFontFamily, m.OnboardingRecapDefault())
	ligatures := m.OnboardingRecapLigaturesOn()
	if appearance.TerminalFontLigaturesOff {
		ligatures = m.OnboardingRecapLigaturesOff()
	}
	return uiFont + " · " + termFont + " · " + ligatures
}

func recapLensValue(ctx *Context, m locales.Messages) string {
	lensOn := !domainterminal.Defaults().RawTerminalMode
	if ctx != nil && ctx.TerminalSettings != nil {
		lensOn = !ctx.TerminalSettings.Settings().RawTerminalMode
	}
	if lensOn {
		return m.OnboardingRecapEnabled()
	}
	return m.OnboardingRecapDisabled()
}
