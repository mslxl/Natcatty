package onboarding

import (
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// languageStep is the language step of the wizard. It lists every shipped app
// language by its autonym and switches the app through the existing locale
// mechanism (mygo.App.SetLocale), which applies the language immediately and
// persists it for subsequent launches.
type languageStep struct{}

func (languageStep) Icon() string { return icons.Languages }

func (languageStep) Title(m locales.Messages) string { return m.OnboardingLanguageTitle() }

func (languageStep) Description(m locales.Messages) string { return m.OnboardingLanguageDescription() }

func (languageStep) Body(c *ui.Context, ctx *Context) {
	tags := locales.Tags()
	if len(tags) == 0 {
		return
	}
	current := activeLocaleTag(c.Locale(), tags)
	selected := current
	changed := false
	disabled := ctx == nil || ctx.RequestLocale == nil
	t := c.Theme()

	groupLabel := locales.In(c.Locale()).NavLanguage()
	if ctx != nil {
		groupLabel = ctx.Locale.NavLanguage()
	}

	kit.Card(c, false).FillWidth().Padding(8).Children(func() {
		ui.RadioGroup(c, func() {
			for _, tag := range tags {
				c.Key("onboarding-language-" + tag)
				radio := ui.Radio(c, &selected, tag, languageLabel(tag)).
					FillWidth().Padding(6, 10).Radius(kit.M(c).Radius.Control)
				if selected == tag {
					radio.Background(kit.Subtle(t))
				} else if !disabled && radio.Hovered() {
					radio.Background(kit.Muted(t))
				}
				if disabled {
					radio.Disabled(true)
				}
				if radio.Changed() {
					changed = true
				}
			}
		}).FillWidth().Gap(4).Label(groupLabel)
	})

	if changed && !disabled && selected != current {
		ctx.RequestLocale(selected)
		if ctx.Invalidate != nil {
			ctx.Invalidate()
		} else {
			c.Invalidate()
		}
	}
}

func activeLocaleTag(locale string, tags []string) string {
	if locale != "" {
		if matched := i18n.Match([]string{locale}, tags); matched != "" {
			return matched
		}
	}
	return tags[0]
}

func languageLabel(tag string) string {
	if label := i18n.Autonym(tag); label != "" {
		return label
	}
	return tag
}
