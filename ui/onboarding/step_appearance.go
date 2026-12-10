package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// appearanceStep is the appearance step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer the theme and the accent color through the preferences
// service.

type appearanceStep struct{}

func (appearanceStep) Title(m locales.Messages) string { return m.OnboardingAppearanceTitle() }

func (appearanceStep) Description(m locales.Messages) string {
	return m.OnboardingAppearanceDescription()
}

func (appearanceStep) Body(*ui.Context, *Context) {}
