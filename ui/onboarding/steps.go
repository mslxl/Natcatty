package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// Step is one page of the wizard. Each step configures one real
// personalization setting in place, and writes through the service that
// already owns it rather than reimplementing the setting.
type Step interface {
	// Title is the step's heading in the language the app shows.
	Title(m locales.Messages) string
	// Description is the step's one-line explanation.
	Description(m locales.Messages) string
	// Body draws the step's controls. A step with nothing to configure draws
	// nothing.
	Body(c *ui.Context, ctx *Context)
}

// steps lists every wizard step in display order. The order is both the
// wizard's navigation order and the total the progress line reports, so it is
// fixed here: a step lives in its own file and never edits this list.
func steps() []Step {
	return []Step{
		&languageStep{},
		&syncStep{},
		&appearanceStep{},
		&fontsStep{},
		&lensStep{},
		&startupStep{},
		&doneStep{},
	}
}

// stepIcon returns the Lucide icon name a step chooses for its badge and
// sidebar indicator, or empty when a step (such as a test double) declares none.
func stepIcon(step Step) string {
	if iconed, ok := step.(interface{ Icon() string }); ok {
		return iconed.Icon()
	}
	return ""
}
