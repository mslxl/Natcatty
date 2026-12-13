package onboarding

import (
	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// startupStep lets the user choose which surface the app opens at launch,
// persisting the choice through the preferences service's Layout.StartupLanding
// field (the same setting Settings exposes under Open on launch).
type startupStep struct{}

func (startupStep) Icon() string { return icons.House }

type startupLandingOption struct {
	value domainpreferences.StartupLanding
	label string
}

func startupLandingOptions(m locales.Messages) []startupLandingOption {
	return []startupLandingOption{
		{value: domainpreferences.StartupVault, label: m.SettingsStartupVault()},
		{value: domainpreferences.StartupLast, label: m.SettingsStartupLast()},
		{value: domainpreferences.StartupTerminal, label: m.SettingsStartupTerminal()},
		{value: domainpreferences.StartupMonitoring, label: m.SettingsStartupMonitoring()},
	}
}

func startupLandingLabel(m locales.Messages, landing domainpreferences.StartupLanding) string {
	if !landing.Valid() {
		landing = domainpreferences.Defaults().Layout.StartupLanding
	}
	for _, option := range startupLandingOptions(m) {
		if option.value == landing {
			return option.label
		}
	}
	return m.SettingsStartupVault()
}

func (startupStep) Title(m locales.Messages) string { return m.OnboardingStartupTitle() }

func (startupStep) Description(m locales.Messages) string { return m.OnboardingStartupDescription() }

func (startupStep) Body(c *ui.Context, ctx *Context) {
	m := locales.In(c.Locale())
	if ctx != nil {
		m = ctx.Locale
	}
	hasPrefs := ctx != nil && ctx.Preferences != nil
	selected := domainpreferences.Defaults().Layout.StartupLanding
	if hasPrefs {
		if current := ctx.Preferences.Settings().Layout.StartupLanding; current.Valid() {
			selected = current
		}
	}

	t := c.Theme()
	changed := false
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Text(c, m.SettingsStartupLanding()).
			FontSize(kit.M(c).Font.Footnote).
			FontWeight(600).
			TextColor(t.TextMuted)
		kit.Card(c, false).FillWidth().Padding(8).Children(func() {
			ui.RadioGroup(c, func() {
				for _, option := range startupLandingOptions(m) {
					radio := ui.Radio(c.Key("startup-"+string(option.value)), &selected, option.value, option.label).
						FillWidth().Padding(6, 10).Radius(kit.M(c).Radius.Control).
						Disabled(!hasPrefs)
					if selected == option.value {
						radio.Background(kit.Subtle(t))
					} else if hasPrefs && radio.Hovered() {
						radio.Background(kit.Muted(t))
					}
					if radio.Changed() {
						changed = true
					}
				}
			}).FillWidth().Label(m.SettingsStartupLanding()).Gap(4)
		})
	})

	if changed && hasPrefs {
		_ = ctx.Preferences.Update(func(settings *domainpreferences.Settings) {
			settings.Layout.StartupLanding = selected
		})
		if ctx.Invalidate != nil {
			ctx.Invalidate()
		}
	}
}
