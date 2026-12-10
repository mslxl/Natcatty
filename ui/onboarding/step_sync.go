package onboarding

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// syncStep is the sync step of the wizard. It is a placeholder: the
// step configures nothing yet, so it shows only its heading and
// explanation and the wizard's navigation carries the user past it.
//
// It will configure a Sync Profile through the sync service, which also runs
// the first sync right away.

type syncStep struct{}

func (syncStep) Title(m locales.Messages) string { return m.OnboardingSyncTitle() }

func (syncStep) Description(m locales.Messages) string { return m.OnboardingSyncDescription() }

func (syncStep) Body(*ui.Context, *Context) {}
