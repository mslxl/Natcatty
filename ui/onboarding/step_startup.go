package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// startupStep is the startup step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer what the app opens at launch through the preferences service.

type startupStep struct{}

func (startupStep) Title(m locales.Messages) string { return m.OnboardingStartupTitle() }

func (startupStep) Description(m locales.Messages) string { return m.OnboardingStartupDescription() }

func (startupStep) Body(*ui.Context, *Context) {}
