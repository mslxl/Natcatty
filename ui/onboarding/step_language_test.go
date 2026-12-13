package onboarding

import (
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

func assertInViewport(t *testing.T, tester *ui.Tester, text string, width, height int) {
	t.Helper()
	rect, ok := tester.Find(text)
	if !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("%dx%d: %q is missing or not laid out (%+v): %v",
			width, height, text, rect, tester.Texts())
	}
	if rect.X < -0.5 || rect.Y < -0.5 ||
		rect.X+rect.W > float32(width)+0.5 || rect.Y+rect.H > float32(height)+0.5 {
		t.Fatalf("%dx%d: %q overflows viewport: %+v", width, height, text, rect)
	}
}

// TestLanguageStepListsAvailableLanguages verifies that the Language step
// lists every shipped language by its autonym, marks the active language
// selected, and keeps the wizard footer visible at both desktop and mobile
// viewport sizes.
func TestLanguageStepListsAvailableLanguages(t *testing.T) {
	for _, size := range [][2]int{{1100, 720}, {390, 844}} {
		wizard := New(WithLocaleRequest(func(string) {}))
		wizard.Show()
		tester := ui.NewTester(wizard.View, size[0], size[1])
		tester.SetLocale("en")
		tester.Frame()

		m := locales.In("en")
		for _, tag := range locales.Tags() {
			label := i18n.Autonym(tag)
			assertInViewport(t, tester, label, size[0], size[1])
			info, ok := tester.AccessByRole(ui.RoleRadio, label)
			if !ok {
				t.Fatalf("%dx%d: no radio control for %q (%s)", size[0], size[1], label, tag)
			}
			wantChecked := tag == "en"
			if info.Checked != wantChecked {
				t.Fatalf("%dx%d: %q Checked = %v, want %v",
					size[0], size[1], label, info.Checked, wantChecked)
			}
			if info.Disabled {
				t.Fatalf("%dx%d: %q unexpectedly disabled", size[0], size[1], label)
			}
		}

		assertInViewport(t, tester, m.OnboardingSkip(), size[0], size[1])
		assertInViewport(t, tester, m.OnboardingNext(), size[0], size[1])
	}
}

// TestLanguageStepPickingLanguageSwitchesAppAndOnboarding covers choosing
// another language: RequestLocale is called immediately with the chosen tag,
// applying the locale updates the onboarding's own strings and radio selection,
// and clicking the already-active language does not trigger a redundant switch.
func TestLanguageStepPickingLanguageSwitchesAppAndOnboarding(t *testing.T) {
	var requested []string
	wizard := New(WithLocaleRequest(func(tag string) {
		requested = append(requested, tag)
	}))
	wizard.Show()
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	// Clicking the already-active language is a no-op.
	if err := tester.Click(i18n.Autonym("en")); err != nil {
		t.Fatalf("clicking active language: %v", err)
	}
	tester.Frame()
	if len(requested) != 0 {
		t.Fatalf("clicking active language requested %v, want no call", requested)
	}

	sequence := []string{"es", "ru", "zh-CN", "zh-TW", "en"}
	for _, wantTag := range sequence {
		before := len(requested)
		label := i18n.Autonym(wantTag)
		if err := tester.Click(label); err != nil {
			t.Fatalf("clicking %q (%s): %v", label, wantTag, err)
		}
		tester.Frame()

		if len(requested) != before+1 || requested[before] != wantTag {
			t.Fatalf("after clicking %s, requested = %v, want new entry %q",
				wantTag, requested, wantTag)
		}

		// Simulate mygo.App.SetLocale delivering the new locale to the window.
		tester.SetLocale(wantTag)
		tester.Frame()

		m := locales.In(wantTag)
		for _, text := range []string{
			m.OnboardingTitle(),
			m.OnboardingLanguageTitle(),
			m.OnboardingLanguageDescription(),
			m.OnboardingSkip(),
			m.OnboardingNext(),
		} {
			if !tester.HasText(text) {
				t.Fatalf("after switching to %s, onboarding missing %q: %v",
					wantTag, text, tester.Texts())
			}
		}

		for _, tag := range locales.Tags() {
			info, ok := tester.AccessByRole(ui.RoleRadio, i18n.Autonym(tag))
			if !ok {
				t.Fatalf("after switching to %s, radio %q missing", wantTag, i18n.Autonym(tag))
			}
			if info.Checked != (tag == wantTag) {
				t.Fatalf("after switching to %s, radio %s Checked = %v, want %v",
					wantTag, tag, info.Checked, tag == wantTag)
			}
		}
	}
}

// TestLanguageStepPersistsChoiceThroughLocaleMechanism proves the language
// chosen in onboarding is handed to the locale mechanism (which persists it
// for future launches) and that starting a wizard with a saved locale —
// including a regional/script variant — reflects that saved language.
func TestLanguageStepPersistsChoiceThroughLocaleMechanism(t *testing.T) {
	persistedLocale := "en"
	first := New(WithLocaleRequest(func(tag string) {
		persistedLocale = tag
	}))
	first.Show()
	firstTester := ui.NewTester(first.View, 1100, 720)
	firstTester.SetLocale(persistedLocale)
	firstTester.Frame()

	if err := firstTester.Click(i18n.Autonym("zh-CN")); err != nil {
		t.Fatalf("clicking zh-CN: %v", err)
	}
	firstTester.Frame()
	if persistedLocale != "zh-CN" {
		t.Fatalf("persistedLocale = %q, want %q", persistedLocale, "zh-CN")
	}

	// A fresh wizard started with the persisted locale starts in that language.
	second := New(WithLocaleRequest(func(tag string) {
		persistedLocale = tag
	}))
	second.Show()
	secondTester := ui.NewTester(second.View, 1100, 720)
	secondTester.SetLocale(persistedLocale)
	secondTester.Frame()

	m := locales.In("zh-CN")
	if !secondTester.HasText(m.OnboardingTitle()) {
		t.Fatalf("reopened wizard did not render in persisted locale: %v", secondTester.Texts())
	}
	info, ok := secondTester.AccessByRole(ui.RoleRadio, i18n.Autonym("zh-CN"))
	if !ok || !info.Checked {
		t.Fatalf("persisted locale radio not checked: ok=%v info=%+v", ok, info)
	}

	// Regional/script tags and empty locale resolve to their matching shipped tag.
	for _, tc := range []struct {
		locale  string
		wantTag string
	}{
		{"zh-Hans", "zh-CN"},
		{"en-US", "en"},
		{"", "en"},
	} {
		w := New(WithLocaleRequest(func(string) {}))
		w.Show()
		tt := ui.NewTester(w.View, 1100, 720)
		tt.SetLocale(tc.locale)
		tt.Frame()
		got, ok := tt.AccessByRole(ui.RoleRadio, i18n.Autonym(tc.wantTag))
		if !ok || !got.Checked {
			t.Fatalf("locale %q: want %s checked, got ok=%v info=%+v",
				tc.locale, tc.wantTag, ok, got)
		}
	}
}

// TestLanguageStepDisablesControlsWithoutLocalePort covers running the wizard
// without a locale request port (or preferences): the language controls render
// disabled, clicking them is safe and ignored, and wizard navigation still
// advances normally.
func TestLanguageStepDisablesControlsWithoutLocalePort(t *testing.T) {
	wizard := New()
	wizard.Show()
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	for _, tag := range locales.Tags() {
		label := i18n.Autonym(tag)
		info, ok := tester.AccessByRole(ui.RoleRadio, label)
		if !ok {
			t.Fatalf("radio %q missing when RequestLocale is nil", label)
		}
		if !info.Disabled {
			t.Fatalf("radio %q Disabled = false, want true when RequestLocale is nil", label)
		}
	}

	// Clicking a disabled radio does not panic and leaves the selection unchanged.
	_ = tester.Click(i18n.Autonym("es"))
	tester.Frame()
	if info, ok := tester.AccessByRole(ui.RoleRadio, i18n.Autonym("en")); !ok || !info.Checked {
		t.Fatalf("disabled click changed selection: ok=%v info=%+v", ok, info)
	}

	m := locales.In("en")
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking %q with nil RequestLocale: %v", m.OnboardingNext(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingSyncTitle()) {
		t.Fatalf("wizard did not advance past disabled language step: %v", tester.Texts())
	}
}
