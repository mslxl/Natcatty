package onboarding

import (
	"context"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appsync "github.com/mslxl/natcatty/application/sync"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// memoryStore is the preferences document's storage. The wizard writes through
// the real application preferences Service, so a test asserts the value the
// service saved rather than one a fake invented.
type memoryStore struct {
	settings domainpreferences.Settings
	saves    int
}

func (s *memoryStore) Load(context.Context) (domainpreferences.Settings, error) {
	return s.settings, nil
}

func (s *memoryStore) Save(_ context.Context, settings domainpreferences.Settings) error {
	s.settings = settings
	s.saves++
	return nil
}

// harness is a wizard over the shipped steps, wired to a real preferences
// service over an in-memory document, plus how often the composition root's
// completion hook ran.
type harness struct {
	wizard      *Wizard
	store       *memoryStore
	completions int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	run := &harness{store: &memoryStore{settings: domainpreferences.Defaults()}}
	service := apppreferences.NewService(run.store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	run.wizard = newWizard(steps(),
		WithPreferences(service),
		WithCompletion(func() { run.completions++ }))
	return run
}

func (h *harness) tester(t *testing.T) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(h.wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	return tester
}

// TestWizardIsHiddenUntilItIsShown covers a device that has completed the
// onboarding: nothing of the wizard is drawn until the launch decision asks
// for it.
func TestWizardIsHiddenUntilItIsShown(t *testing.T) {
	run := newHarness(t)
	tester := run.tester(t)
	m := locales.In("en")

	if run.wizard.Visible() {
		t.Fatal("a new wizard is visible before it is shown")
	}
	if tester.HasText(m.OnboardingTitle()) {
		t.Fatalf("the wizard drew itself while hidden: %v", tester.Texts())
	}

	run.wizard.Show()
	tester.Frame()
	if !run.wizard.Visible() {
		t.Fatal("Show did not make the wizard visible")
	}
	if !tester.HasText(m.OnboardingTitle()) {
		t.Fatalf("the shown wizard drew no title: %v", tester.Texts())
	}
}

// TestWizardWalksEveryStepInOrder drives the shipped wizard through its
// navigation and pins the step order and the count the progress line reports.
// The order is the onboarding's documented flow, so a change here is a change
// to what a new user walks through.
func TestWizardWalksEveryStepInOrder(t *testing.T) {
	run := newHarness(t)
	run.wizard.Show()
	tester := run.tester(t)
	m := locales.In("en")

	list := steps()
	want := []struct {
		title string
		desc  string
	}{
		{m.OnboardingLanguageTitle(), m.OnboardingLanguageDescription()},
		{m.OnboardingSyncTitle(), m.OnboardingSyncDescription()},
		{m.OnboardingAppearanceTitle(), m.OnboardingAppearanceDescription()},
		{m.OnboardingFontsTitle(), m.OnboardingFontsDescription()},
		{m.OnboardingLensTitle(), m.OnboardingLensDescription()},
		{m.OnboardingStartupTitle(), m.OnboardingStartupDescription()},
		{m.OnboardingDoneTitle(), m.OnboardingDoneDescription()},
	}
	if len(list) != len(want) {
		t.Fatalf("the wizard lists %d steps, want %d", len(list), len(want))
	}
	// Every sidebar step title must align on the same left X coordinate.
	firstSidebarTitle, ok := tester.Find(want[0].title)
	if !ok {
		t.Fatalf("sidebar missing %q", want[0].title)
	}
	for _, item := range want[1:] {
		r, ok := tester.Find(item.title)
		if !ok {
			t.Fatalf("sidebar missing %q", item.title)
		}
		if math.Abs(float64(r.X-firstSidebarTitle.X)) > 0.5 {
			t.Fatalf("sidebar item %q left X = %v, want aligned with %q at %v",
				item.title, r.X, want[0].title, firstSidebarTitle.X)
		}
	}
	for index, step := range want {
		if !tester.HasText(m.OnboardingProgress(strconv.Itoa(index+1), strconv.Itoa(len(want)))) {
			t.Fatalf("step %d reports the wrong progress: %v", index+1, tester.Texts())
		}
		if !tester.HasText(step.title) {
			t.Fatalf("step %d shows no %q: %v", index+1, step.title, tester.Texts())
		}
		if !tester.HasText(step.desc) {
			t.Fatalf("step %d shows no description %q: %v", index+1, step.desc, tester.Texts())
		}
		backInfo, ok := tester.Access(m.OnboardingBack())
		if !ok {
			t.Fatalf("step %d is missing %q button: %v", index+1, m.OnboardingBack(), tester.Texts())
		}
		if wantDisabled := index == 0; backInfo.Disabled != wantDisabled {
			t.Fatalf("step %d %q disabled = %v, want %v", index+1, m.OnboardingBack(), backInfo.Disabled, wantDisabled)
		}
		if index == len(want)-1 {
			break
		}
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("clicking %q on step %d: %v", m.OnboardingNext(), index+1, err)
		}
		tester.Frame()
	}

	// Back returns to the previous step, so a choice made earlier can change.
	if err := tester.Click(m.OnboardingBack()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingBack(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingProgress(strconv.Itoa(len(want)-1), strconv.Itoa(len(want)))) {
		t.Fatalf("Back did not return to the previous step: %v", tester.Texts())
	}

	// Clicking a step in the desktop sidebar jumps directly to that step.
	if err := tester.Click(m.OnboardingAppearanceTitle()); err != nil {
		t.Fatalf("clicking sidebar step %q: %v", m.OnboardingAppearanceTitle(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingAppearanceDescription()) {
		t.Fatalf("sidebar click did not jump to Appearance step: %v", tester.Texts())
	}
}

// TestWizardSkipCompletesTheOnboarding covers the skip action: it ends the
// wizard, saves the device-local flag through the preferences service, and
// hands control back so the normal landing surface shows.
func TestWizardSkipCompletesTheOnboarding(t *testing.T) {
	run := newHarness(t)
	run.wizard.Show()
	tester := run.tester(t)
	m := locales.In("en")

	if err := tester.Click(m.OnboardingSkip()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingSkip(), err)
	}
	tester.Frame()

	if run.wizard.Visible() {
		t.Fatal("skipping left the wizard on screen")
	}
	if !run.store.settings.Layout.OnboardingCompleted {
		t.Fatal("skipping did not save the onboarding flag")
	}
	if run.store.saves != 1 {
		t.Fatalf("saves = %d, want the flag written once", run.store.saves)
	}
	if run.completions != 1 {
		t.Fatalf("completions = %d, want the landing surface handed back once", run.completions)
	}
	if tester.HasText(m.OnboardingTitle()) {
		t.Fatalf("the wizard drew after it was skipped: %v", tester.Texts())
	}
}

// TestWizardFinishCompletesTheOnboarding covers the last step's finish
// action: reaching the end and starting to use the app does the same to the
// flag as skipping does.
func TestWizardFinishCompletesTheOnboarding(t *testing.T) {
	run := newHarness(t)
	run.wizard.Show()
	tester := run.tester(t)
	m := locales.In("en")

	for range steps()[1:] {
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("clicking %q: %v", m.OnboardingNext(), err)
		}
		tester.Frame()
	}
	if err := tester.Click(m.OnboardingFinish()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingFinish(), err)
	}
	tester.Frame()

	if run.wizard.Visible() {
		t.Fatal("finishing left the wizard on screen")
	}
	if !run.store.settings.Layout.OnboardingCompleted {
		t.Fatal("finishing did not save the onboarding flag")
	}
	if run.completions != 1 {
		t.Fatalf("completions = %d, want the landing surface handed back once", run.completions)
	}
}

// probeStep stands in for a configured step: it records the Context the
// wizard hands a step, so a test can assert the ports the composition root
// installed arrive where a step reads them.
type probeStep struct {
	got *Context
}

func (*probeStep) Title(locales.Messages) string       { return "probe" }
func (*probeStep) Description(locales.Messages) string { return "" }

func (s *probeStep) Body(_ *ui.Context, ctx *Context) { s.got = ctx }

// probeSync, probeWallpapers, and probeTerminal are the ports' no-op fakes:
// the wizard only carries them to a step, so a plumbing test needs their
// identity, not their behavior.
type probeSync struct{}

func (*probeSync) Snapshot() appsync.Snapshot                { return appsync.Snapshot{} }
func (*probeSync) SetPassword(string) error                  { return nil }
func (*probeSync) SetProvider(context.Context, string) error { return nil }
func (*probeSync) Connect(context.Context, string, func(appsync.DeviceCode)) error {
	return nil
}
func (*probeSync) ConnectWebDAV(context.Context, string, appsync.WebDAVSettings, bool) error {
	return nil
}
func (*probeSync) ConnectS3(context.Context, string, appsync.S3Settings, bool) error {
	return nil
}
func (*probeSync) Sync(context.Context, appsync.Trigger) (appsync.Result, error) {
	return appsync.Result{}, nil
}

type probeWallpapers struct{}

func (*probeWallpapers) View(wallpaper.Target) wallpaper.ViewModel { return wallpaper.ViewModel{} }
func (*probeWallpapers) Choose(wallpaper.Target)                   {}
func (*probeWallpapers) ClearImage(wallpaper.Target)               {}

type probeTerminal struct{}

func (*probeTerminal) Settings() domainterminal.Settings { return domainterminal.Defaults() }
func (*probeTerminal) SetRawTerminalMode(bool) error     { return nil }

// TestWizardHandsTheServicePortsToSteps proves the ports the composition root
// installs reach the step's Context, and that the locale hook is the one the
// root installed. A step reaches the services it configures only through the
// Context, so this is the seam every step's own tests drive.
func TestWizardHandsTheServicePortsToSteps(t *testing.T) {
	step := &probeStep{}
	var localeTags []string
	sync := &probeSync{}
	wallpapers := &probeWallpapers{}
	terminal := &probeTerminal{}
	wizard := newWizard([]Step{step},
		WithLocaleRequest(func(tag string) { localeTags = append(localeTags, tag) }),
		WithSync(sync),
		WithWallpapers(wallpapers),
		WithTerminalSettings(terminal))
	wizard.Show()

	tester := ui.NewTester(wizard.View, 900, 620)
	tester.SetLocale("en")
	tester.Frame()

	if step.got == nil {
		t.Fatal("the wizard handed its step no Context")
	}
	if step.got.Sync != sync {
		t.Fatalf("the Context carried %v, want the installed sync port", step.got.Sync)
	}
	if step.got.Wallpapers != wallpapers {
		t.Fatalf("the Context carried %v, want the installed Wallpaper port", step.got.Wallpapers)
	}
	if step.got.TerminalSettings != terminal {
		t.Fatalf("the Context carried %v, want the installed terminal settings port",
			step.got.TerminalSettings)
	}
	step.got.RequestLocale("de")
	if len(localeTags) != 1 || localeTags[0] != "de" {
		t.Fatalf("the locale hook reached %v, want [de]", localeTags)
	}
}

// TestWizardRunsWithoutServicePorts covers a platform that wires no service
// port: the wizard still draws and its step still runs, seeing nil ports it
// can disable its controls for.
func TestWizardRunsWithoutServicePorts(t *testing.T) {
	step := &probeStep{}
	wizard := newWizard([]Step{step})
	wizard.Show()

	tester := ui.NewTester(wizard.View, 900, 620)
	tester.SetLocale("en")
	tester.Frame()

	if step.got == nil {
		t.Fatal("the wizard handed its step no Context")
	}
	if step.got.RequestLocale != nil || step.got.Sync != nil ||
		step.got.Wallpapers != nil || step.got.TerminalSettings != nil {
		t.Fatal("a wizard wired without ports still carried one")
	}
}

// TestWizardStepTransitionAnimatesByDirectionAndRespectsMotion covers the
// subtle slide+fade transition between steps: Next glides in from the right,
// Back glides in from the left, and Reduce Motion or disabled motion settles
// immediately without offsetting the step.
func TestWizardStepTransitionAnimatesByDirectionAndRespectsMotion(t *testing.T) {
	run := newHarness(t)
	run.wizard.Show()
	tester := run.tester(t)
	m := locales.In("en")

	// Initial Show places step 0's stage content at its resting X immediately.
	// Use step descriptions (rendered only inside the animated stage, never in
	// the static desktop sidebar) so Find measures the transitioning page.
	restRect, ok := tester.Find(m.OnboardingLanguageDescription())
	if !ok {
		t.Fatalf("step 0 description not found: %v", tester.Texts())
	}
	restX := restRect.X

	// Next: step 1 enters from the right (X > restX) and settles at restX.
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking Next: %v", err)
	}
	tester.Advance(50 * time.Millisecond)
	midForward, ok := tester.Find(m.OnboardingSyncDescription())
	if !ok {
		t.Fatalf("step 1 description not found mid-forward transition: %v", tester.Texts())
	}
	if midForward.X <= restX+1 {
		t.Fatalf("mid-forward X = %v, want > %v (gliding in from the right)", midForward.X, restX)
	}
	tester.Advance(250 * time.Millisecond)
	settledForward, ok := tester.Find(m.OnboardingSyncDescription())
	if !ok {
		t.Fatalf("step 1 description not found after settling: %v", tester.Texts())
	}
	if math.Abs(float64(settledForward.X-restX)) > 0.5 {
		t.Fatalf("settled forward X = %v, want %v", settledForward.X, restX)
	}

	// Back: step 0 enters from the left and settles at restRect. Because the
	// stage clips at its left edge, the visible right edge (X+W) is left of
	// restRect's right edge while gliding in, then settles back.
	if err := tester.Click(m.OnboardingBack()); err != nil {
		t.Fatalf("clicking Back: %v", err)
	}
	tester.Advance(50 * time.Millisecond)
	midBack, ok := tester.Find(m.OnboardingLanguageDescription())
	if !ok {
		t.Fatalf("step 0 description not found mid-back transition: %v", tester.Texts())
	}
	restRight := restRect.X + restRect.W
	if midRight := midBack.X + midBack.W; midRight >= restRight-1 {
		t.Fatalf("mid-back right edge = %v, want < %v (gliding in from the left)", midRight, restRight)
	}
	tester.Advance(250 * time.Millisecond)
	settledBack, ok := tester.Find(m.OnboardingLanguageDescription())
	if !ok {
		t.Fatalf("step 0 description not found after settling back: %v", tester.Texts())
	}
	if math.Abs(float64((settledBack.X+settledBack.W)-restRight)) > 0.5 {
		t.Fatalf("settled back right edge = %v, want %v", settledBack.X+settledBack.W, restRight)
	}

	// Reduce Motion disables the glide so step 1 lands at restX immediately.
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking Next with ReduceMotion: %v", err)
	}
	tester.Frame()
	reducedRect, ok := tester.Find(m.OnboardingSyncDescription())
	if !ok {
		t.Fatalf("step 1 description not found with ReduceMotion: %v", tester.Texts())
	}
	if math.Abs(float64(reducedRect.X-restX)) > 0.5 {
		t.Fatalf("ReduceMotion X = %v, want immediate %v", reducedRect.X, restX)
	}

	// Turning off the Motion preference also lands Back at restX immediately.
	tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	if err := run.wizard.preferences.Update(func(s *domainpreferences.Settings) {
		s.Appearance.Motion.Enabled = false
	}); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click(m.OnboardingBack()); err != nil {
		t.Fatalf("clicking Back with Motion disabled: %v", err)
	}
	tester.Frame()
	disabledRect, ok := tester.Find(m.OnboardingLanguageDescription())
	if !ok {
		t.Fatalf("step 0 description not found with Motion disabled: %v", tester.Texts())
	}
	if math.Abs(float64((disabledRect.X+disabledRect.W)-restRight)) > 0.5 {
		t.Fatalf("Motion disabled right edge = %v, want immediate %v", disabledRect.X+disabledRect.W, restRight)
	}
}
