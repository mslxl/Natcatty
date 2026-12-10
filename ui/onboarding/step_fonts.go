package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// fontsStep is the fonts step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer the interface font, the terminal font, and the ligature toggle
// through the preferences service.

type fontsStep struct{}

func (fontsStep) Title(m locales.Messages) string { return m.OnboardingFontsTitle() }

func (fontsStep) Description(m locales.Messages) string { return m.OnboardingFontsDescription() }

func (fontsStep) Body(*ui.Context, *Context) {}
