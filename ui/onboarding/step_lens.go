package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// lensStep is the lens step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer the Lens choice through the terminal settings service.

type lensStep struct{}

func (lensStep) Title(m locales.Messages) string { return m.OnboardingLensTitle() }

func (lensStep) Description(m locales.Messages) string { return m.OnboardingLensDescription() }

func (lensStep) Body(*ui.Context, *Context) {}
