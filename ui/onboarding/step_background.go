package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// backgroundStep is the background step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will offer a Wallpaper through the wallpaper service, including its
// existing image import.

type backgroundStep struct{}

func (backgroundStep) Title(m locales.Messages) string { return m.OnboardingBackgroundTitle() }

func (backgroundStep) Description(m locales.Messages) string {
	return m.OnboardingBackgroundDescription()
}

func (backgroundStep) Body(*ui.Context, *Context) {}
