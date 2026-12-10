package onboarding

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
)

func newStartupStepHarness(t *testing.T, initial domainpreferences.StartupLanding) (*memoryStore, *Wizard) {
	t.Helper()
	settings := domainpreferences.Defaults()
	settings.Layout.StartupLanding = initial
	store := &memoryStore{settings: settings}
	service := apppreferences.NewService(store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	wizard := newWizard([]Step{&startupStep{}}, WithPreferences(service))
	wizard.Show()
	return store, wizard
}

type expectedStartupChoice struct {
	label string
	value domainpreferences.StartupLanding
}

func expectedStartupChoices(m locales.Messages) []expectedStartupChoice {
	return []expectedStartupChoice{
		{m.SettingsStartupVault(), domainpreferences.StartupVault},
		{m.SettingsStartupLast(), domainpreferences.StartupLast},
		{m.SettingsStartupTerminal(), domainpreferences.StartupTerminal},
		{m.SettingsStartupMonitoring(), domainpreferences.StartupMonitoring},
	}
}

// TestStartupStepOffersAndPersistsStartupLanding drives the startup step's
// choices through the headless tester: the saved setting is shown on entry,
// every supported landing surface is offered, and picking another choice
// updates and persists Layout.StartupLanding immediately.
func TestStartupStepOffersAndPersistsStartupLanding(t *testing.T) {
	store, wizard := newStartupStepHarness(t, domainpreferences.StartupLast)
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	// All supported startup-landing options are offered, and the pre-existing
	// saved choice starts selected.
	for _, choice := range expectedStartupChoices(m) {
		info, ok := tester.AccessByRole(ui.RoleRadio, choice.label)
		if !ok {
			t.Fatalf("startup choice %q is missing: %v", choice.label, tester.Texts())
		}
		if info.Disabled {
			t.Fatalf("startup choice %q is unexpectedly disabled", choice.label)
		}
		wantChecked := choice.value == domainpreferences.StartupLast
		if info.Checked != wantChecked {
			t.Fatalf("initial %q checked = %v, want %v", choice.label, info.Checked, wantChecked)
		}
	}

	// Choosing each other option updates and persists Layout.StartupLanding.
	wantSaves := 0
	for _, choice := range []expectedStartupChoice{
		{m.SettingsStartupMonitoring(), domainpreferences.StartupMonitoring},
		{m.SettingsStartupTerminal(), domainpreferences.StartupTerminal},
		{m.SettingsStartupVault(), domainpreferences.StartupVault},
		{m.SettingsStartupLast(), domainpreferences.StartupLast},
	} {
		if err := tester.Click(choice.label); err != nil {
			t.Fatalf("clicking %q: %v", choice.label, err)
		}
		tester.Frame()
		wantSaves++

		if got := store.settings.Layout.StartupLanding; got != choice.value {
			t.Fatalf("after clicking %q, Layout.StartupLanding = %q, want %q",
				choice.label, got, choice.value)
		}
		if store.saves != wantSaves {
			t.Fatalf("after clicking %q, saves = %d, want %d", choice.label, store.saves, wantSaves)
		}
		info, ok := tester.AccessByRole(ui.RoleRadio, choice.label)
		if !ok || !info.Checked {
			t.Fatalf("after clicking %q, radio checked = %v (found=%v), want true",
				choice.label, info.Checked, ok)
		}
	}
}

// TestStartupStepDisablesControlsWithoutPreferences covers a wizard wired
// without a preferences service: the startup step renders without panicking,
// disables its options, and leaves navigation usable.
func TestStartupStepDisablesControlsWithoutPreferences(t *testing.T) {
	wizard := newWizard([]Step{&startupStep{}})
	wizard.Show()
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	defaultChoice := domainpreferences.Defaults().Layout.StartupLanding
	for _, choice := range expectedStartupChoices(m) {
		info, ok := tester.AccessByRole(ui.RoleRadio, choice.label)
		if !ok {
			t.Fatalf("startup choice %q is missing: %v", choice.label, tester.Texts())
		}
		if !info.Disabled {
			t.Fatalf("startup choice %q should be disabled when Preferences is nil", choice.label)
		}
		if info.Checked != (choice.value == defaultChoice) {
			t.Fatalf("%q checked = %v, want %v", choice.label, info.Checked, choice.value == defaultChoice)
		}
	}

	// Clicking a disabled option must not panic or alter selection.
	_ = tester.Click(m.SettingsStartupMonitoring())
	tester.Frame()
	if info, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsStartupMonitoring()); !ok || info.Checked {
		t.Fatalf("disabled option %q changed state on click (found=%v checked=%v)",
			m.SettingsStartupMonitoring(), ok, info.Checked)
	}
}

// TestStartupStepKeepsFooterReachableOnMobile verifies the step stays compact
// enough on a phone viewport for both the startup choices and the wizard's
// Skip/Back/Next footer to remain visible and clickable.
func TestStartupStepKeepsFooterReachableOnMobile(t *testing.T) {
	store := &memoryStore{settings: domainpreferences.Defaults()}
	service := apppreferences.NewService(store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	wizard := newWizard([]Step{&lensStep{}, &startupStep{}, &doneStep{}}, WithPreferences(service))
	wizard.Show()

	tester := ui.NewTester(wizard.View, 390, 667)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	// Advance to the startup step so Skip, Back, and Next are all shown.
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("advance to startup step: %v", err)
	}
	tester.Frame()

	if err := tester.Click(m.SettingsStartupTerminal()); err != nil {
		t.Fatalf("choose %q on mobile viewport: %v", m.SettingsStartupTerminal(), err)
	}
	tester.Frame()
	if got := store.settings.Layout.StartupLanding; got != domainpreferences.StartupTerminal {
		t.Fatalf("Layout.StartupLanding = %q, want %q", got, domainpreferences.StartupTerminal)
	}

	for _, action := range []string{m.OnboardingSkip(), m.OnboardingBack(), m.OnboardingNext()} {
		rect, ok := tester.Find(action)
		if !ok {
			t.Fatalf("footer action %q is missing on mobile viewport: %v", action, tester.Texts())
		}
		if rect.Y+rect.H > 667 {
			t.Fatalf("footer action %q overflows mobile viewport: %+v", action, rect)
		}
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking %q on mobile viewport: %v", m.OnboardingNext(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingDoneTitle()) {
		t.Fatalf("Next did not advance from startup step on mobile: %v", tester.Texts())
	}
}

