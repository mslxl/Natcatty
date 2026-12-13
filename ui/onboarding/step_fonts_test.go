package onboarding

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/internal/styletest"
	"github.com/mslxl/natcatty/ui/locales"
)

func newFontsWizard(t *testing.T, initial domainpreferences.Settings) (*Wizard, *memoryStore) {
	t.Helper()
	store := &memoryStore{settings: initial}
	service := apppreferences.NewService(store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	wizard := newWizard([]Step{&fontsStep{}}, WithPreferences(service))
	wizard.Show()
	return wizard, store
}

// TestFontsStepPersistsInterfaceFont verifies that the interface font control
// starts from the saved setting and persists edits immediately through the
// preferences service.
func TestFontsStepPersistsInterfaceFont(t *testing.T) {
	initial := domainpreferences.Defaults()
	initial.Appearance.UIFont = "Inter"
	wizard, store := newFontsWizard(t, initial)

	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	if !tester.HasText(m.SettingsUIFont()) {
		t.Fatalf("missing interface font label %q: %v", m.SettingsUIFont(), tester.Texts())
	}
	if !tester.HasText("Inter") {
		t.Fatalf("interface font input did not show saved value %q: %v", "Inter", tester.Texts())
	}

	if err := tester.Click(m.SettingsUIFont()); err != nil {
		t.Fatalf("focusing interface font input: %v", err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("IBM Plex Sans")
	tester.Frame()

	if got := store.settings.Appearance.UIFont; got != "IBM Plex Sans" {
		t.Fatalf("UIFont = %q, want %q", got, "IBM Plex Sans")
	}
}

// TestFontsStepPersistsTerminalFont verifies that the terminal font picker
// shows the current catalog font name, persists another catalog selection as
// its catalog ID, and preserves a custom font family without overwriting it.
func TestFontsStepPersistsTerminalFont(t *testing.T) {
	wizard, store := newFontsWizard(t, domainpreferences.Defaults())

	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	if !tester.HasText(m.SettingsTerminalFontFamily()) {
		t.Fatalf("missing terminal font label %q: %v", m.SettingsTerminalFontFamily(), tester.Texts())
	}
	if !tester.HasText(domainpreferences.BundledTerminalFontFamily) {
		t.Fatalf("terminal font picker did not show default %q: %v",
			domainpreferences.BundledTerminalFontFamily, tester.Texts())
	}

	if err := tester.Click(domainpreferences.BundledTerminalFontFamily); err != nil {
		t.Fatalf("opening terminal font picker: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Fira Code"); err != nil {
		t.Fatalf("selecting Fira Code: %v", err)
	}
	tester.Frame()

	if got := store.settings.Appearance.TerminalFontFamily; got != "fira-code" {
		t.Fatalf("TerminalFontFamily = %q, want %q", got, "fira-code")
	}
	if !tester.HasText("Fira Code") {
		t.Fatalf("terminal font picker did not update to %q: %v", "Fira Code", tester.Texts())
	}

	// A custom family typed in Settings stays shown and is never overwritten on render.
	customInitial := domainpreferences.Defaults()
	customInitial.Appearance.TerminalFontFamily = "Custom Mono"
	customWizard, customStore := newFontsWizard(t, customInitial)
	customTester := ui.NewTester(customWizard.View, 1100, 720)
	customTester.SetLocale("en")
	customTester.Frame()

	if !customTester.HasText("Custom Mono") {
		t.Fatalf("custom terminal font was not shown: %v", customTester.Texts())
	}
	if got := customStore.settings.Appearance.TerminalFontFamily; got != "Custom Mono" {
		t.Fatalf("custom terminal font was overwritten to %q", got)
	}
}

// TestFontsStepTogglesLigatures verifies the inverted polarity of
// TerminalFontLigaturesOff: turning ligatures off writes true, turning them
// back on writes false, and an existing off setting starts unchecked and can
// be enabled.
func TestFontsStepTogglesLigatures(t *testing.T) {
	styletest.Each(t, func(t *testing.T) {
		wizard, store := newFontsWizard(t, domainpreferences.Defaults())
		tester := ui.NewTester(wizard.View, 1100, 720)
		tester.SetLocale("en")
		tester.Frame()
		m := locales.In("en")

		if !tester.HasText(m.SettingsTerminalFontLigatures()) {
			t.Fatalf("missing ligatures label %q: %v", m.SettingsTerminalFontLigatures(), tester.Texts())
		}

		// Default is ligatures ON (TerminalFontLigaturesOff == false).
		if err := tester.Click(m.SettingsTerminalFontLigatures()); err != nil {
			t.Fatalf("turning ligatures off: %v", err)
		}
		tester.Frame()
		if !store.settings.Appearance.TerminalFontLigaturesOff {
			t.Fatal("turning ligatures off did not set TerminalFontLigaturesOff = true")
		}

		// Toggling again turns ligatures back ON (TerminalFontLigaturesOff == false).
		if err := tester.Click(m.SettingsTerminalFontLigatures()); err != nil {
			t.Fatalf("turning ligatures back on: %v", err)
		}
		tester.Frame()
		if store.settings.Appearance.TerminalFontLigaturesOff {
			t.Fatal("turning ligatures back on did not set TerminalFontLigaturesOff = false")
		}

		// Starting with ligatures OFF reflects OFF and toggling turns them ON.
		offInitial := domainpreferences.Defaults()
		offInitial.Appearance.TerminalFontLigaturesOff = true
		offWizard, offStore := newFontsWizard(t, offInitial)
		offTester := ui.NewTester(offWizard.View, 1100, 720)
		offTester.SetLocale("en")
		offTester.Frame()

		if err := offTester.Click(m.SettingsTerminalFontLigatures()); err != nil {
			t.Fatalf("enabling ligatures from off state: %v", err)
		}
		offTester.Frame()
		if offStore.settings.Appearance.TerminalFontLigaturesOff {
			t.Fatal("enabling ligatures from off state did not set TerminalFontLigaturesOff = false")
		}
	})
}

// TestFontsStepHandlesNilPreferencesAndFitsDesktopAndMobile verifies that
// running without a preferences service renders disabled controls without
// panicking, and that the step keeps all controls and wizard footer buttons
// visible and clickable at desktop and mobile sizes.
func TestFontsStepHandlesNilPreferencesAndFitsDesktopAndMobile(t *testing.T) {
	m := locales.In("en")

	// Nil preferences renders without panicking and ignores clicks on disabled controls.
	nilWizard := newWizard([]Step{&fontsStep{}})
	nilWizard.Show()
	nilTester := ui.NewTester(nilWizard.View, 1100, 720)
	nilTester.SetLocale("en")
	nilTester.Frame()

	for _, label := range []string{
		m.SettingsUIFont(),
		m.SettingsTerminalFontFamily(),
		m.SettingsTerminalFontLigatures(),
	} {
		if !nilTester.HasText(label) {
			t.Fatalf("nil preferences missing %q: %v", label, nilTester.Texts())
		}
	}
	_ = nilTester.Click(m.SettingsTerminalFontLigatures())
	nilTester.Frame()

	// Full wizard navigated to the Fonts step fits desktop and mobile viewports
	// under every Interface Style, with Skip, Back, and Next visible and clickable.
	styletest.Each(t, func(t *testing.T) {
		for _, size := range [][2]int{{1100, 720}, {390, 667}} {
			run := newHarness(t)
			run.wizard.Show()
			tester := ui.NewTester(run.wizard.View, size[0], size[1])
			tester.SetLocale("en")
			tester.Frame()

			// Advance to the Fonts step.
			for !tester.HasText(m.OnboardingFontsDescription()) {
				if err := tester.Click(m.OnboardingNext()); err != nil {
					t.Fatalf("%dx%d: advancing to Fonts step: %v", size[0], size[1], err)
				}
				tester.Frame()
			}

			for _, label := range []string{
				m.SettingsUIFont(),
				m.SettingsTerminalFontFamily(),
				domainpreferences.BundledTerminalFontFamily,
				m.SettingsTerminalFontLigatures(),
				"$ ssh prod@natcatty.dev --port 22",
				m.OnboardingSkip(),
				m.OnboardingBack(),
				m.OnboardingNext(),
			} {
				rect, ok := tester.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 {
					t.Fatalf("%dx%d: %q not laid out: %+v (ok=%v)", size[0], size[1], label, rect, ok)
				}
				if rect.X < -0.5 || rect.Y < -0.5 ||
					rect.X+rect.W > float32(size[0])+0.5 || rect.Y+rect.H > float32(size[1])+0.5 {
					t.Fatalf("%dx%d: %q clipped outside viewport: %+v", size[0], size[1], label, rect)
				}
			}

			if err := tester.Click(m.OnboardingNext()); err != nil {
				t.Fatalf("%dx%d: clicking Next from Fonts step: %v", size[0], size[1], err)
			}
			tester.Frame()
			if !tester.HasText(m.OnboardingLensDescription()) {
				t.Fatalf("%dx%d: Next did not advance past Fonts step: %v", size[0], size[1], tester.Texts())
			}
		}
	})
}
