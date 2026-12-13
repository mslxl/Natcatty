package onboarding

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	appterminalsettings "github.com/mslxl/natcatty/application/terminalsettings"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/locales"
)

// memoryTerminalStore backs the real terminal settings Service in tests, so
// assertions observe what the service persisted rather than a fake's copy.
type memoryTerminalStore struct {
	settings domainterminal.Settings
	err      error
	saves    int
}

func (s *memoryTerminalStore) Load(context.Context) (domainterminal.Settings, error) {
	return s.settings, nil
}

func (s *memoryTerminalStore) Save(_ context.Context, settings domainterminal.Settings) error {
	if s.err != nil {
		return s.err
	}
	s.settings = settings
	s.saves++
	return nil
}

func newTerminalSettingsService(t *testing.T, initial domainterminal.Settings) (*appterminalsettings.Service, *memoryTerminalStore) {
	t.Helper()
	store := &memoryTerminalStore{settings: initial}
	service := appterminalsettings.NewService(store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return service, store
}

// openLensStep opens the shipped wizard at the given viewport size and walks
// forward to the Lens step.
func openLensStep(t *testing.T, width, height int, opts ...Option) (*Wizard, *ui.Tester) {
	t.Helper()
	wizard := New(opts...)
	wizard.Show()
	tester := ui.NewTester(wizard.View, width, height)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	for range steps() {
		if tester.HasText(m.OnboardingLensDescription()) {
			return wizard, tester
		}
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("advancing to Lens step: %v", err)
		}
		tester.Frame()
	}
	t.Fatalf("shipped wizard never reached %q: %v", m.OnboardingLensTitle(), tester.Texts())
	return nil, nil
}

// TestLensStepTogglesLensOffAndOn covers turning Lens off (RawTerminalMode = true)
// and back on (RawTerminalMode = false) through the terminal settings service.
func TestLensStepTogglesLensOffAndOn(t *testing.T) {
	service, store := newTerminalSettingsService(t, domainterminal.Defaults())
	_, tester := openLensStep(t, 1100, 720, WithTerminalSettings(service))
	m := locales.In("en")

	box, ok := tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled())
	if !ok {
		t.Fatalf("Lens step does not show checkbox %q: %v", m.SettingsRawTerminalModeEnabled(), tester.Texts())
	}
	if !box.Checked || store.settings.RawTerminalMode {
		t.Fatalf("Lens should start enabled (checked=%v, raw=%v)", box.Checked, store.settings.RawTerminalMode)
	}

	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatalf("turning Lens off: %v", err)
	}
	tester.Frame()

	if !store.settings.RawTerminalMode || !service.Settings().RawTerminalMode {
		t.Fatal("turning Lens off did not persist RawTerminalMode = true")
	}
	if store.saves != 1 {
		t.Fatalf("saves = %d, want 1", store.saves)
	}
	if box, _ = tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled()); box.Checked {
		t.Fatal("Lens checkbox stayed checked after turning Lens off")
	}

	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatalf("turning Lens back on: %v", err)
	}
	tester.Frame()

	if store.settings.RawTerminalMode || service.Settings().RawTerminalMode {
		t.Fatal("turning Lens back on did not persist RawTerminalMode = false")
	}
	if store.saves != 2 {
		t.Fatalf("saves = %d, want 2", store.saves)
	}
	if box, _ = tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled()); !box.Checked {
		t.Fatal("Lens checkbox did not check after turning Lens back on")
	}

	// Clicking the visual Terminal mode card also turns Lens off.
	if err := tester.Click(m.SettingsStartupTerminal()); err != nil {
		t.Fatalf("clicking Terminal mode card: %v", err)
	}
	tester.Frame()
	if !store.settings.RawTerminalMode {
		t.Fatal("clicking Terminal mode card did not persist RawTerminalMode = true")
	}
	if box, _ = tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled()); box.Checked {
		t.Fatal("Lens checkbox stayed checked after selecting Terminal mode card")
	}
}

// TestLensStepStartsFromExistingSetting verifies that the Lens step reflects a
// profile whose RawTerminalMode is already true and lets the user turn Lens on.
func TestLensStepStartsFromExistingSetting(t *testing.T) {
	initial := domainterminal.Defaults()
	initial.RawTerminalMode = true
	service, store := newTerminalSettingsService(t, initial)
	_, tester := openLensStep(t, 1100, 720, WithTerminalSettings(service))
	m := locales.In("en")

	box, ok := tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled())
	if !ok {
		t.Fatalf("Lens step does not show checkbox %q", m.SettingsRawTerminalModeEnabled())
	}
	if box.Checked {
		t.Fatal("Lens checkbox started checked while RawTerminalMode = true")
	}

	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatalf("turning Lens on: %v", err)
	}
	tester.Frame()

	if store.settings.RawTerminalMode || service.Settings().RawTerminalMode {
		t.Fatal("turning Lens on did not persist RawTerminalMode = false")
	}
	if store.saves != 1 {
		t.Fatalf("saves = %d, want 1", store.saves)
	}
}

// TestLensStepHandlesNilTerminalSettingsAndFitsViewport covers a platform that
// wires no terminal settings service: controls are disabled without panicking
// and the wizard footer remains visible and clickable at desktop and mobile sizes.
func TestLensStepHandlesNilTerminalSettingsAndFitsViewport(t *testing.T) {
	m := locales.In("en")
	for _, size := range [][2]int{{1100, 720}, {390, 844}} {
		_, tester := openLensStep(t, size[0], size[1])

		box, ok := tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled())
		if !ok {
			t.Fatalf("%dx%d: Lens checkbox not found: %v", size[0], size[1], tester.Texts())
		}
		if !box.Disabled {
			t.Fatalf("%dx%d: Lens checkbox should be disabled when TerminalSettings is nil", size[0], size[1])
		}
		if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
			t.Fatalf("%dx%d: clicking disabled Lens checkbox: %v", size[0], size[1], err)
		}
		tester.Frame()

		const epsilon = 0.5
		for _, label := range []string{m.OnboardingSkip(), m.OnboardingBack(), m.OnboardingNext()} {
			rect, found := tester.Find(label)
			if !found {
				t.Fatalf("%dx%d: footer button %q not visible", size[0], size[1], label)
			}
			if rect.X < -epsilon || rect.Y < -epsilon ||
				rect.X+rect.W > float32(size[0])+epsilon || rect.Y+rect.H > float32(size[1])+epsilon {
				t.Fatalf("%dx%d: footer button %q clipped outside viewport: %+v", size[0], size[1], label, rect)
			}
		}

		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("%dx%d: clicking Next from Lens step: %v", size[0], size[1], err)
		}
		tester.Frame()
		if !tester.HasText(m.OnboardingStartupTitle()) {
			t.Fatalf("%dx%d: Next did not advance past Lens step: %v", size[0], size[1], tester.Texts())
		}
	}
}

// TestLensStepReportsSaveFailureWithoutBlockingWizard verifies that a storage
// error surfaces feedback, leaves the setting unchanged, and lets the user move on.
func TestLensStepReportsSaveFailureWithoutBlockingWizard(t *testing.T) {
	service, store := newTerminalSettingsService(t, domainterminal.Defaults())
	store.err = errors.New("disk full")
	_, tester := openLensStep(t, 1100, 720, WithTerminalSettings(service))
	m := locales.In("en")

	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatalf("clicking Lens toggle: %v", err)
	}
	tester.Frame()

	if !tester.HasText(m.SettingsTerminalSaveFailed()) {
		t.Fatalf("save failure message not shown: %v", tester.Texts())
	}
	if service.Settings().RawTerminalMode {
		t.Fatal("failed save changed RawTerminalMode")
	}
	if box, _ := tester.AccessByRole(ui.RoleCheckBox, m.SettingsRawTerminalModeEnabled()); !box.Checked {
		t.Fatal("checkbox did not remain synced with unchanged persisted setting after failed save")
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking Next after save error: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingStartupTitle()) {
		t.Fatalf("save error blocked advancing past Lens step: %v", tester.Texts())
	}
}
