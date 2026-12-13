package onboarding

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// openAppearanceStep shows the wizard and advances to the Appearance step so
// tests exercise the step inside the real wizard shell.
func openAppearanceStep(t *testing.T, run *harness, width, height int) *ui.Tester {
	t.Helper()
	run.wizard.Show()
	tester := ui.NewTester(run.wizard.View, width, height)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	for step := 0; step < len(steps()); step++ {
		if tester.HasText(m.OnboardingAppearanceDescription()) {
			return tester
		}
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("advancing to appearance step: %v", err)
		}
		tester.Frame()
	}
	t.Fatalf("appearance step never appeared: %v", tester.Texts())
	return nil
}

// TestAppearanceStepThemeChangesApplyImmediately covers choosing light, dark,
// and follow-system themes in the wizard: each click writes through the
// preferences service immediately and persists to the store.
func TestAppearanceStepThemeChangesApplyImmediately(t *testing.T) {
	run := newHarness(t)
	tester := openAppearanceStep(t, run, 1100, 720)
	m := locales.In("en")

	if run.store.settings.Appearance.ThemeMode != domainpreferences.ThemeSystem {
		t.Fatalf("initial theme = %q, want %q", run.store.settings.Appearance.ThemeMode, domainpreferences.ThemeSystem)
	}
	if themeCtrl, ok := tester.AccessByRole(ui.RoleRadioGroup, m.SettingsThemeMode()); !ok || themeCtrl.Bounds.W <= 0 || themeCtrl.Bounds.W > 360 {
		t.Fatalf("theme segmented control should stay compact instead of stretching full-screen: %+v (ok=%v)", themeCtrl.Bounds, ok)
	}
	if !tester.HasText(m.OnboardingBackgroundTitle()) {
		t.Fatalf("merged Appearance step missing Background section %q: %v", m.OnboardingBackgroundTitle(), tester.Texts())
	}

	cases := []struct {
		label string
		want  domainpreferences.ThemeMode
	}{
		{m.SettingsThemeDark(), domainpreferences.ThemeDark},
		{m.SettingsThemeLight(), domainpreferences.ThemeLight},
		{m.SettingsThemeSystem(), domainpreferences.ThemeSystem},
	}
	for i, tc := range cases {
		if err := tester.Click(tc.label); err != nil {
			t.Fatalf("clicking theme %q: %v", tc.label, err)
		}
		tester.Frame()
		if got := run.store.settings.Appearance.ThemeMode; got != tc.want {
			t.Fatalf("after clicking %q: ThemeMode = %q, want %q", tc.label, got, tc.want)
		}
		if run.store.saves != i+1 {
			t.Fatalf("after clicking %q: saves = %d, want %d", tc.label, run.store.saves, i+1)
		}
	}
}

// TestAppearanceStepAccentChangesApplyImmediately covers choosing accent color
// presets in the wizard: picking a swatch switches to custom accent mode with
// that preset's HSL and persists immediately.
func TestAppearanceStepAccentChangesApplyImmediately(t *testing.T) {
	run := newHarness(t)
	tester := openAppearanceStep(t, run, 1100, 720)
	m := locales.In("en")

	if run.store.settings.Appearance.AccentMode != domainpreferences.AccentTheme {
		t.Fatalf("initial AccentMode = %q, want %q", run.store.settings.Appearance.AccentMode, domainpreferences.AccentTheme)
	}

	cases := []struct {
		label string
		hsl   string
	}{
		{m.SettingsAccentAmber(), "38 92% 50%"},
		{m.SettingsAccentEmerald(), "160 84% 39%"},
	}
	for i, tc := range cases {
		if err := tester.Click(tc.label); err != nil {
			t.Fatalf("clicking accent %q: %v", tc.label, err)
		}
		tester.Frame()
		got := run.store.settings.Appearance
		if got.AccentMode != domainpreferences.AccentCustom || got.AccentColor != tc.hsl {
			t.Fatalf("after clicking %q: accent = (%q, %q), want (%q, %q)",
				tc.label, got.AccentMode, got.AccentColor, domainpreferences.AccentCustom, tc.hsl)
		}
		if run.store.saves != i+1 {
			t.Fatalf("after clicking %q: saves = %d, want %d", tc.label, run.store.saves, i+1)
		}
	}

	// Clicking the already-selected accent again makes no redundant write.
	if err := tester.Click(m.SettingsAccentEmerald()); err != nil {
		t.Fatalf("re-clicking accent %q: %v", m.SettingsAccentEmerald(), err)
	}
	tester.Frame()
	if run.store.saves != len(cases) {
		t.Fatalf("re-clicking chosen accent wrote again: saves = %d, want %d", run.store.saves, len(cases))
	}
}

// TestAppearanceStepReflectsSavedPreferences covers starting the onboarding
// from existing settings: the current theme and accent are already selected,
// and changing one preserves the other.
func TestAppearanceStepReflectsSavedPreferences(t *testing.T) {
	initial := domainpreferences.Defaults()
	initial.Appearance.ThemeMode = domainpreferences.ThemeDark
	initial.Appearance.AccentMode = domainpreferences.AccentCustom
	initial.Appearance.AccentColor = "38 92% 50%" // Amber

	store := &memoryStore{settings: initial}
	service := apppreferences.NewService(store)
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := &harness{
		store:  store,
		wizard: newWizard(steps(), WithPreferences(service)),
	}
	tester := openAppearanceStep(t, run, 1100, 720)
	m := locales.In("en")

	// Clicking the already-saved theme and accent does not trigger redundant writes.
	if err := tester.Click(m.SettingsThemeDark()); err != nil {
		t.Fatalf("clicking saved theme %q: %v", m.SettingsThemeDark(), err)
	}
	tester.Frame()
	if err := tester.Click(m.SettingsAccentAmber()); err != nil {
		t.Fatalf("clicking saved accent %q: %v", m.SettingsAccentAmber(), err)
	}
	tester.Frame()
	if store.saves != 0 {
		t.Fatalf("clicking already-saved choices wrote %d times, want 0", store.saves)
	}

	// Changing theme keeps the saved custom accent intact.
	if err := tester.Click(m.SettingsThemeLight()); err != nil {
		t.Fatalf("clicking theme %q: %v", m.SettingsThemeLight(), err)
	}
	tester.Frame()
	if store.settings.Appearance.ThemeMode != domainpreferences.ThemeLight {
		t.Fatalf("ThemeMode = %q, want %q", store.settings.Appearance.ThemeMode, domainpreferences.ThemeLight)
	}
	if store.settings.Appearance.AccentMode != domainpreferences.AccentCustom ||
		store.settings.Appearance.AccentColor != "38 92% 50%" {
		t.Fatalf("changing theme altered accent: %+v", store.settings.Appearance)
	}
}

// TestAppearanceStepHandlesNilPreferences covers running the wizard without a
// preferences port: the step renders without panicking and navigation remains
// usable.
func TestAppearanceStepHandlesNilPreferences(t *testing.T) {
	wizard := newWizard([]Step{&appearanceStep{}})
	wizard.Show()
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	for _, label := range []string{
		m.SettingsThemeMode(),
		m.SettingsThemeSystem(),
		m.SettingsThemeLight(),
		m.SettingsThemeDark(),
		m.SettingsAccentColor(),
		m.OnboardingSkip(),
		m.OnboardingFinish(),
	} {
		if !tester.HasText(label) {
			t.Fatalf("missing %q without preferences: %v", label, tester.Texts())
		}
	}
	// Clicking disabled appearance controls must not panic when no preferences port is wired.
	_ = tester.Click(m.SettingsThemeDark())
	tester.Frame()
	_ = tester.Click(m.SettingsAccentAmber())
	tester.Frame()

	if err := tester.Click(m.OnboardingSkip()); err != nil {
		t.Fatalf("clicking %q without preferences: %v", m.OnboardingSkip(), err)
	}
	tester.Frame()
	if wizard.Visible() {
		t.Fatal("skip did not close wizard without preferences")
	}
}

// TestAppearanceStepKeepsFooterVisibleAcrossSizes verifies the step stays
// compact across desktop and phone viewports in both Interface Styles so Skip,
// Back, and Next remain inside the viewport and clickable.
func TestAppearanceStepKeepsFooterVisibleAcrossSizes(t *testing.T) {
	prevStyle := kit.CurrentStyle()
	t.Cleanup(func() { kit.SetStyle(prevStyle) })

	sizes := [][2]int{
		{1100, 720},
		{390, 844},
		{375, 667},
	}
	for _, style := range []kit.Style{kit.Classic, kit.MacOS} {
		kit.SetStyle(style)
		for _, size := range sizes {
			run := newHarness(t)
			tester := openAppearanceStep(t, run, size[0], size[1])
			m := locales.In("en")

			for _, label := range []string{m.OnboardingSkip(), m.OnboardingBack(), m.OnboardingNext()} {
				rect, ok := tester.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 {
					t.Fatalf("%s %dx%d: footer %q missing: %+v", style.ID(), size[0], size[1], label, rect)
				}
				if rect.X < -0.5 || rect.Y < -0.5 ||
					rect.X+rect.W > float32(size[0])+0.5 || rect.Y+rect.H > float32(size[1])+0.5 {
					t.Fatalf("%s %dx%d: footer %q outside viewport: %+v", style.ID(), size[0], size[1], label, rect)
				}
			}

			if err := tester.Click(m.SettingsThemeDark()); err != nil {
				t.Fatalf("%s %dx%d: click theme: %v", style.ID(), size[0], size[1], err)
			}
			tester.Frame()
			if run.store.settings.Appearance.ThemeMode != domainpreferences.ThemeDark {
				t.Fatalf("%s %dx%d: ThemeMode = %q, want dark",
					style.ID(), size[0], size[1], run.store.settings.Appearance.ThemeMode)
			}

			if err := tester.Click(m.SettingsAccentSky()); err != nil {
				t.Fatalf("%s %dx%d: click accent: %v", style.ID(), size[0], size[1], err)
			}
			tester.Frame()
			if run.store.settings.Appearance.AccentMode != domainpreferences.AccentCustom ||
				run.store.settings.Appearance.AccentColor != "199 89% 48%" {
				t.Fatalf("%s %dx%d: accent = (%q, %q), want custom Sky",
					style.ID(), size[0], size[1],
					run.store.settings.Appearance.AccentMode, run.store.settings.Appearance.AccentColor)
			}

			if err := tester.Click(m.OnboardingNext()); err != nil {
				t.Fatalf("%s %dx%d: click Next: %v", style.ID(), size[0], size[1], err)
			}
			tester.Frame()
			if !tester.HasText(m.OnboardingFontsDescription()) {
				t.Fatalf("%s %dx%d: Next did not advance from appearance step: %v",
					style.ID(), size[0], size[1], tester.Texts())
			}
		}
	}
}
