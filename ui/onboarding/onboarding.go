// Package onboarding renders the first-run personalization wizard: the steps
// that set the app up the way the user wants it — language, sync, appearance,
// background, fonts, Lens, and what opens at launch — before they start
// working. Per ADR 0001 it is a MyGo view; it declares the narrow ports it
// needs and the composition root wires them.
//
// The wizard is a one-shot per device. Finishing it, or skipping it, sets the
// device-local Layout.OnboardingCompleted flag through the preferences port,
// so it never interrupts again on that device.
package onboarding

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// Preferences reads and writes the settings document. It matches the
// application preferences Service's API, so the composition root hands over
// that service and a step writes through the same tested path the Settings
// window uses instead of keeping a copy of the document.
type Preferences interface {
	Settings() domainpreferences.Settings
	Update(change func(*domainpreferences.Settings)) error
}

// Context is what a step draws in and writes through. A step reaches the
// services it configures from here, never from the composition root or the
// shell.
type Context struct {
	// Locale holds the wizard's messages in the language the app shows.
	Locale locales.Messages
	// Preferences reads and writes the settings document. The steps that own
	// a preference write through it. It is nil when the wizard runs without
	// one.
	Preferences Preferences
	// Invalidate repaints the window, so a change a step makes shows at once.
	Invalidate func()
}

// Option customizes a Wizard.
type Option func(*Wizard)

// WithPreferences sets the service the wizard writes the completion flag
// through. Without it the wizard still runs, but completing it does not
// persist, so a later launch shows it again.
func WithPreferences(preferences Preferences) Option {
	return func(w *Wizard) { w.preferences = preferences }
}

// WithCompletion sets the function that runs once the wizard is finished or
// skipped and the flag is saved. The app uses it to show the normal landing
// surface the user would have seen otherwise.
func WithCompletion(fn func()) Option {
	return func(w *Wizard) { w.completed = fn }
}

// Wizard owns the onboarding wizard's state. Construct it with New; its zero
// value has no steps and shows nothing.
type Wizard struct {
	steps       []Step
	index       int
	visible     bool
	preferences Preferences
	completed   func()
}

// New returns the wizard over the built-in steps, in display order.
func New(opts ...Option) *Wizard {
	return newWizard(steps(), opts...)
}

func newWizard(list []Step, opts ...Option) *Wizard {
	wizard := &Wizard{steps: list}
	for _, opt := range opts {
		opt(wizard)
	}
	return wizard
}

// Show makes the wizard the shown surface, from its first step. The launch
// decision calls it while this device has not completed the onboarding.
func (w *Wizard) Show() {
	if w == nil || len(w.steps) == 0 {
		return
	}
	w.visible = true
	w.index = 0
}

// Visible reports whether the wizard replaces the surface behind it. The main
// window asks it every frame, so finishing or skipping takes effect on the
// next frame without rebuilding the window.
func (w *Wizard) Visible() bool { return w != nil && w.visible }

// View draws the wizard: its title, how far along the user is, the current
// step, and the navigation. It draws nothing while the wizard is not shown.
func (w *Wizard) View(c *ui.Context) {
	if w == nil || !w.visible || w.index >= len(w.steps) {
		return
	}
	m := locales.In(c.Locale())
	step := w.steps[w.index]
	t := c.Theme()
	ctx := &Context{Locale: m, Preferences: w.preferences, Invalidate: c.Invalidate}

	ui.Column(c).Fill().Padding(48).Gap(12).Children(func() {
		ui.Text(c, m.OnboardingTitle()).FontSize(24).Bold()
		ui.Text(c, m.OnboardingProgress(
			strconv.Itoa(w.index+1), strconv.Itoa(len(w.steps)))).TextColor(t.TextMuted)
		ui.Text(c, step.Title(m)).FontSize(18).Bold()
		ui.Text(c, step.Description(m)).TextColor(t.TextMuted)

		ui.Box(c).Grow(1)
		step.Body(c, ctx)
		ui.Box(c).Grow(1)

		w.footer(c, m)
	})
}

// footer draws the skip action and the step navigation. Skip and the last
// step's finish both complete the onboarding; the other steps only move.
func (w *Wizard) footer(c *ui.Context, m locales.Messages) {
	ui.Row(c).FillWidth().Children(func() {
		if kit.SecondaryButton(c, "", m.OnboardingSkip()).Clicked() {
			w.complete()
			c.Invalidate()
			return
		}
		ui.Box(c).Grow(1)
		if w.index > 0 && kit.SecondaryButton(c, "", m.OnboardingBack()).Clicked() {
			w.index--
			c.Invalidate()
			return
		}
		if w.index == len(w.steps)-1 {
			if kit.PrimaryButton(c, "", m.OnboardingFinish()).Clicked() {
				w.complete()
				c.Invalidate()
			}
			return
		}
		if kit.PrimaryButton(c, "", m.OnboardingNext()).Clicked() {
			w.index++
			c.Invalidate()
		}
	})
}

// complete ends the wizard: it hides the wizard, records the device-local
// flag, and hands control back so the normal landing surface shows. A failed
// save leaves the flag unset, so a later launch asks again rather than
// trapping the user behind a wizard the app could not finish.
func (w *Wizard) complete() {
	if w == nil {
		return
	}
	w.visible = false
	if w.preferences != nil {
		_ = w.preferences.Update(func(settings *domainpreferences.Settings) {
			settings.Layout.OnboardingCompleted = true
		})
	}
	if w.completed != nil {
		w.completed()
	}
}
