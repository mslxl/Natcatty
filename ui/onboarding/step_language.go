package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// languageStep is the language step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer the app's languages through the existing locale mechanism.

type languageStep struct{}

func (languageStep) Title(m locales.Messages) string { return m.OnboardingLanguageTitle() }

func (languageStep) Description(m locales.Messages) string { return m.OnboardingLanguageDescription() }

func (languageStep) Body(*ui.Context, *Context) {}
