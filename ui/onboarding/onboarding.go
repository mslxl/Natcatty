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
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	appsync "github.com/mslxl/natcatty/application/sync"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/motion"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

const (
	// stepTransitionDuration is the base duration for switching between
	// onboarding steps at standard motion speed.
	stepTransitionDuration = 200 * time.Millisecond
	// stepSlideDistance is the subtle horizontal glide offset in pixels used
	// with fade when advancing or returning between steps.
	stepSlideDistance float32 = 32
	// desktopCardBreakpoint switches between the centered two-column desktop
	// card and the compact full-bleed mobile layout.
	desktopCardBreakpoint float32 = 760
)

type stepPageKey struct{ index int }

// Preferences reads and writes the settings document. It matches the
// application preferences Service's API, so the composition root hands over
// that service and a step writes through the same tested path the Settings
// window uses instead of keeping a copy of the document.
type Preferences interface {
	Settings() domainpreferences.Settings
	Update(change func(*domainpreferences.Settings)) error
}

// Sync configures a Sync Profile and runs the sync engine. It matches the
// application sync Service's API, so the composition root hands over that
// service and the step configures the profile and runs the first sync through
// the same tested path the Settings window uses. It is nil when the platform
// wires no sync engine, and the step then shows its controls disabled.
type Sync interface {
	// Snapshot reports whether a profile is configured, which provider it
	// uses, and the outcome of the last sync.
	Snapshot() appsync.Snapshot
	// SetPassword stores the master password the profile encrypts with.
	SetPassword(password string) error
	// SetProvider switches the profile to provider, clearing the previous
	// provider's token and merge anchor.
	SetProvider(ctx context.Context, provider string) error
	// Connect authorizes an OAuth provider: GitHub reports its device code
	// through onDevice, a browser provider opens the system browser.
	Connect(ctx context.Context, password string, onDevice func(appsync.DeviceCode)) error
	// ConnectWebDAV connects a WebDAV profile with the entered settings. A
	// plain-HTTP endpoint returns ErrInsecureEndpoint unless the user has
	// seen the warning and confirmInsecure is true.
	ConnectWebDAV(ctx context.Context, password string, settings appsync.WebDAVSettings, confirmInsecure bool) error
	// ConnectS3 connects an S3-compatible profile with the entered settings,
	// under the same plain-HTTP gate as ConnectWebDAV.
	ConnectS3(ctx context.Context, password string, settings appsync.S3Settings, confirmInsecure bool) error
	// Sync runs a sync now and reports its outcome.
	Sync(ctx context.Context, trigger appsync.Trigger) (appsync.Result, error)
}

// Wallpapers is the Wallpaper seam the background step drives. It is
// wallpaper.Controller narrowed to what the step needs: the app-wide block's
// state, the picker-driven import that applies an image, and its removal. The
// composition root hands over the runtime the Settings page edits through, so
// an imported image lands in the same preferences document and render state
// every other surface draws. It is nil when the platform wires no Wallpaper
// runtime, and the step then shows its controls disabled.
type Wallpapers interface {
	// View reports the block and its inline import/load state. The step
	// passes the zero Target: the wizard edits the app-wide block, never a
	// Host override.
	View(target wallpaper.Target) wallpaper.ViewModel
	// Choose opens the native picker and imports the chosen file as the
	// block's media. A cancelled or failed pick leaves the previous
	// Wallpaper in effect.
	Choose(target wallpaper.Target)
	// ClearImage removes the block's media while keeping its display
	// settings.
	ClearImage(target wallpaper.Target)
}

// TerminalSettings is the terminal settings seam the Lens step drives. It
// matches the application terminal settings Service's API, narrowed to the
// current group and the raw terminal toggle, which is the Lens switch's
// inverse. The composition root hands over that service, so the choice
// persists to the same document the Settings window edits. It is nil when the
// platform wires no terminal settings service, and the step then shows its
// controls disabled.
type TerminalSettings interface {
	// Settings returns the current terminal settings group, whose
	// RawTerminalMode is the Lens state the step shows.
	Settings() domainterminal.Settings
	// SetRawTerminalMode controls the inverse of the Lens switch: true
	// disables Lens blocks and shows the raw terminal screen.
	SetRawTerminalMode(enabled bool) error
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
	// RequestLocale shows the whole app in another language, as the Settings
	// window's Language row does. It is nil when the platform wires no locale
	// mechanism.
	RequestLocale func(tag string)
	// Sync configures a Sync Profile and runs the sync engine. It is nil when
	// the platform wires no sync engine.
	Sync Sync
	// Wallpapers is the Wallpaper controller the background step imports and
	// clears the Wallpaper through. It is nil when the platform wires no
	// Wallpaper runtime.
	Wallpapers Wallpapers
	// TerminalSettings is the terminal settings service the Lens step toggles
	// Lens through. It is nil when the platform wires no terminal settings
	// service.
	TerminalSettings TerminalSettings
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

// WithLocaleRequest sets the function the language step calls to show the
// whole app in another language, as the Settings window does. Without it the
// wizard still runs, but the language step shows its controls disabled.
func WithLocaleRequest(fn func(tag string)) Option {
	return func(w *Wizard) { w.requestLocale = fn }
}

// WithSync sets the sync service the sync step configures a Sync Profile and
// the immediate sync through. Without it the wizard still runs, but the sync
// step shows its controls disabled.
func WithSync(sync Sync) Option {
	return func(w *Wizard) { w.sync = sync }
}

// WithWallpapers sets the Wallpaper controller the background step imports
// and clears the Wallpaper through. Without it the wizard still runs, but the
// background step shows its controls disabled.
func WithWallpapers(wallpapers Wallpapers) Option {
	return func(w *Wizard) { w.wallpapers = wallpapers }
}

// WithTerminalSettings sets the terminal settings service the Lens step
// toggles Lens through. Without it the wizard still runs, but the Lens step
// shows its controls disabled.
func WithTerminalSettings(settings TerminalSettings) Option {
	return func(w *Wizard) { w.terminalSettings = settings }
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
	steps            []Step
	index            int
	direction        int
	visible          bool
	preferences      Preferences
	requestLocale    func(tag string)
	sync             Sync
	wallpapers       Wallpapers
	terminalSettings TerminalSettings
	completed        func()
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
	w.direction = 0
}

// Visible reports whether the wizard replaces the surface behind it. The main
// window asks it every frame, so finishing or skipping takes effect on the
// next frame without rebuilding the window.
func (w *Wizard) Visible() bool { return w != nil && w.visible }

// stepTransitionDurationFor resolves the live motion preference and system
// Reduce Motion flag into the duration used for step transitions.
func (w *Wizard) stepTransitionDurationFor(c *ui.Context) (time.Duration, bool) {
	if c.Preferences().ReduceMotion {
		return 0, false
	}
	setting := domainpreferences.Defaults().Appearance.Motion
	if w.preferences != nil {
		setting = w.preferences.Settings().Appearance.Motion
	}
	if !setting.Enabled {
		return 0, false
	}
	return motion.ScaleMotion(stepTransitionDuration, setting.Speed), true
}

// View draws the wizard: its title, how far along the user is, the current
// step, and the navigation. It draws nothing while the wizard is not shown.
func (w *Wizard) View(c *ui.Context) {
	if w == nil || !w.visible || w.index >= len(w.steps) {
		return
	}
	m := locales.In(c.Locale())
	step := w.steps[w.index]
	t := c.Theme()
	ctx := &Context{
		Locale:           m,
		Preferences:      w.preferences,
		RequestLocale:    w.requestLocale,
		Sync:             w.sync,
		Wallpapers:       w.wallpapers,
		TerminalSettings: w.terminalSettings,
		Invalidate:       c.Invalidate,
	}

	width, _ := c.Size()
	safeTop, safeRight, safeBottom, safeLeft := c.SafeArea()

	if width >= desktopCardBreakpoint {
		ui.Column(c).Fill().Background(kit.Muted(t)).
			Padding(24+safeTop, 24+safeRight, 24+safeBottom, 24+safeLeft).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Width(840).MaxWidthPercent(100).Height(580).MaxHeightPercent(100).
				Background(t.Surface).Border(1, t.Border).Radius(16).
				Shadow(0, 12, 32, 0, kit.CardShadow(t)).Clip().Children(func() {
				w.sidebar(c, m, t)
				ui.Box(c).Width(1).FillHeight().Shrink(0).Background(t.Border)
				ui.Column(c).Grow(1).FillHeight().MinWidth(0).Padding(26, 30).Gap(14).Children(func() {
					w.stage(c, ctx, step, m, t, 14)
					ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Border)
					w.footer(c, m)
				})
			})
		})
		return
	}

	pad := float32(20)
	ui.Column(c).Fill().Background(t.Background).
		Padding(pad+safeTop, pad+safeRight, pad+safeBottom, pad+safeLeft).
		Gap(12).Children(func() {
		w.compactHeader(c, m, t)
		w.stage(c, ctx, step, m, t, 12)
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Border)
		w.footer(c, m)
	})
}

func (w *Wizard) sidebar(c *ui.Context, m locales.Messages, t *ui.Theme) {
	accentTint := t.Background.Mix(t.Accent, 0.14)
	ui.Column(c).Width(232).FillHeight().Shrink(0).Background(kit.Muted(t)).
		Padding(26, 16).Gap(18).Children(func() {
		ui.Row(c).FillWidth().Padding(0, 4).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Row(c).Size(36, 36).Radius(10).Background(accentTint).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.IconSized(c, icons.Terminal, 18).TextColor(t.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, m.OnboardingTitle()).FontSize(16).Bold()
				ui.Text(c, m.OnboardingProgress(
					strconv.Itoa(w.index+1), strconv.Itoa(len(w.steps)))).
					FontSize(12).TextColor(t.TextMuted)
			})
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			for i, s := range w.steps {
				active := i == w.index
				completed := i < w.index
				row := ui.ButtonBase(c.Key("onboarding-nav-"+strconv.Itoa(i))).
					Label(s.Title(m)).FillWidth().Padding(8, 10).
					Radius(kit.M(c).Radius.Control).Gap(10).
					Justify(ui.Start).AlignItems(ui.Center)
				switch {
				case active:
					row.Background(accentTint)
				case row.Hovered():
					row.Background(kit.Subtle(t))
				}
				if row.Clicked() && !active {
					if i > w.index {
						w.direction = 1
					} else {
						w.direction = -1
					}
					w.index = i
					c.Invalidate()
				}
				row.Children(func() {
					icon := stepIcon(s)
					badge := ui.Row(c).Size(24, 24).Radius(12).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
					switch {
					case active:
						badge.Background(t.Accent).Children(func() {
							if icon != "" {
								kit.IconSized(c, icon, 13).TextColor(t.AccentText)
							}
						})
					case completed:
						badge.Background(accentTint).Children(func() {
							kit.IconSized(c, icons.Check, 13).TextColor(t.Accent)
						})
					default:
						badge.Background(t.Surface).Border(1, t.Border).Children(func() {
							if icon != "" {
								kit.IconSized(c, icon, 12).TextColor(t.TextMuted)
							}
						})
					}

					label := ui.Text(c, s.Title(m)).FontSize(13)
					switch {
					case active:
						label.Bold().TextColor(t.Text)
					case completed:
						label.TextColor(t.Text)
					default:
						label.TextColor(t.TextMuted)
					}
				})
			}
		})
	})
}

func (w *Wizard) compactHeader(c *ui.Context, m locales.Messages, t *ui.Theme) {
	accentTint := t.Background.Mix(t.Accent, 0.14)
	ui.Column(c).FillWidth().Gap(8).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(30, 30).Radius(8).Background(accentTint).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.IconSized(c, icons.Terminal, 16).TextColor(t.Accent)
			})
			ui.Text(c, m.OnboardingTitle()).FontSize(18).Bold().Grow(1).MinWidth(0)
			ui.Text(c, m.OnboardingProgress(
				strconv.Itoa(w.index+1), strconv.Itoa(len(w.steps)))).
				FontSize(12).TextColor(t.TextMuted).Shrink(0)
		})
		ui.Row(c).FillWidth().Gap(4).Children(func() {
			for i := range w.steps {
				color := kit.Strong(t)
				if i <= w.index {
					color = t.Accent
				}
				ui.Box(c).Grow(1).Height(4).Radius(2).Background(color)
			}
		})
	})
}

func (w *Wizard) stage(c *ui.Context, ctx *Context, step Step, m locales.Messages, t *ui.Theme, gap float32) {
	duration, animate := w.stepTransitionDurationFor(c)
	dir := float32(w.direction)
	stage := ui.Column(c).Key("onboarding-step-stage").Grow(1).FillWidth().MinHeight(0).Clip()
	tr := ui.ElementTransition{
		Duration:     -1,
		ExitDuration: -1,
		Position:     true,
	}
	if animate {
		tr = ui.ElementTransition{
			Duration:     duration,
			ExitDuration: duration,
			Ease:         ui.EaseOut,
			ExitEase:     ui.EaseOut,
			Position:     true,
			Exit:         &ui.Motion{X: -stepSlideDistance},
		}
		if dir != 0 {
			stage.ChildExit(ui.Motion{X: -stepSlideDistance * dir})
			tr.Enter = &ui.Motion{X: stepSlideDistance * dir}
		} else {
			// First frame after Show() appears immediately while keeping
			// Exit ready for the first forward transition.
			tr.Duration = -1
		}
	}
	stage.Children(func() {
		ui.Column(c).Key(stepPageKey{index: w.index}).Absolute().Fill().Gap(gap).Transition(tr).Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
				if icon := stepIcon(step); icon != "" {
					ui.Row(c).Size(40, 40).Radius(10).
						Background(t.Background.Mix(t.Accent, 0.13)).
						Border(1, t.Background.Mix(t.Accent, 0.24)).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.IconSized(c, icon, 20).TextColor(t.Accent)
					})
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, step.Title(m)).FontSize(18).Bold()
					ui.Text(c, step.Description(m)).FontSize(13).TextColor(t.TextMuted)
				})
			})

			ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				step.Body(c, ctx)
			})
		})
	})
}

// footer draws the skip action and the step navigation. Skip and the last
// step's finish both complete the onboarding; the other steps only move.
func (w *Wizard) footer(c *ui.Context, m locales.Messages) {
	ui.Row(c).FillWidth().Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
		if kit.SecondaryButton(c, "", m.OnboardingSkip()).Clicked() {
			w.complete()
			c.Invalidate()
			return
		}
		ui.Box(c).Grow(1)
		if kit.SecondaryButton(c, "", m.OnboardingBack()).Disabled(w.index == 0).Clicked() && w.index > 0 {
			w.direction = -1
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
			w.direction = 1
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
	for _, step := range w.steps {
		if closer, ok := step.(interface{ Close() }); ok {
			closer.Close()
		}
	}
	if w.preferences != nil {
		_ = w.preferences.Update(func(settings *domainpreferences.Settings) {
			settings.Layout.OnboardingCompleted = true
		})
	}
	if w.completed != nil {
		w.completed()
	}
}
