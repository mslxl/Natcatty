package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// doneStep is the done step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will recap the choices. The finish action itself belongs to the wizard.

type doneStep struct{}

func (doneStep) Title(m locales.Messages) string { return m.OnboardingDoneTitle() }

func (doneStep) Description(m locales.Messages) string { return m.OnboardingDoneDescription() }

func (doneStep) Body(*ui.Context, *Context) {}
