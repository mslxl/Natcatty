package onboarding

import (
	"context"
	"fmt"
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appsync "github.com/mslxl/natcatty/application/sync"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// openDoneStep shows the wizard at the given viewport size and walks forward
// to the Done step.
func openDoneStep(t *testing.T, wizard *Wizard, width, height int, locale string) *ui.Tester {
	t.Helper()
	wizard.Show()
	tester := ui.NewTester(wizard.View, width, height)
	tester.SetLocale(locale)
	tester.Frame()

	m := locales.In(locale)
	for range steps() {
		if tester.HasText(m.OnboardingDoneTitle()) {
			return tester
		}
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("advancing to Done step: %v", err)
		}
		tester.Frame()
	}
	t.Fatalf("shipped wizard never reached %q: %v", m.OnboardingDoneTitle(), tester.Texts())
	return nil
}

// TestDoneStepShowsDefaultRecapWithoutOptionalPorts proves the Done step
// displays all seven recap items with sensible default values even when
// optional service ports (preferences, sync, wallpapers, terminal settings)
// are nil.
func TestDoneStepShowsDefaultRecapWithoutOptionalPorts(t *testing.T) {
	wizard := New()
	tester := openDoneStep(t, wizard, 1100, 720, "en")
	m := locales.In("en")

	wantLabels := []string{
		m.OnboardingLanguageTitle(),
		m.OnboardingSyncTitle(),
		m.OnboardingAppearanceTitle(),
		m.OnboardingBackgroundTitle(),
		m.OnboardingFontsTitle(),
		m.OnboardingLensTitle(),
		m.OnboardingStartupTitle(),
	}
	for _, label := range wantLabels {
		if !tester.HasText(label) {
			t.Fatalf("recap missing label %q: %v", label, tester.Texts())
		}
	}

	wantValues := []string{
		"English",
		m.OnboardingRecapNotConfigured(),
		m.SettingsThemeSystem() + " · " + m.OnboardingRecapDefault(),
		m.SettingsWallpaperNoImage(),
		m.OnboardingRecapDefault() + " · " + domainpreferences.BundledTerminalFontFamily + " · " + m.OnboardingRecapLigaturesOn(),
		m.OnboardingRecapEnabled(),
		m.SettingsStartupVault(),
	}
	for _, value := range wantValues {
		if !tester.HasText(value) {
			t.Fatalf("recap missing default value %q: %v", value, tester.Texts())
		}
	}
}

// TestDoneStepRecapsChoicesAcrossAllSevenStepsAndUpdatesOnBack walks the full
// shipped wizard, configures every single step through its real UI controls,
// verifies the Done recap reflects all seven choices in the newly selected
// language, navigates Back to change a setting, confirms the recap updates
// dynamically, and finishes via "Start using".
func TestDoneStepRecapsChoicesAcrossAllSevenStepsAndUpdatesOnBack(t *testing.T) {
	store := &memoryStore{settings: domainpreferences.Defaults()}
	prefs := apppreferences.NewService(store)
	if err := prefs.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	termService, termStore := newTerminalSettingsService(t, domainterminal.Defaults())
	syncPort := &fakeSync{
		snapshot: appsync.Snapshot{
			Connected:   true,
			Provider:    appsync.ProviderGitHub,
			Login:       "octocat",
			HasPassword: true,
			Status:      appsync.StatusSynced,
		},
	}
	wallpapers := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block: domainpreferences.DefaultWallpaper(),
			State: wallpaper.StateOK,
		},
		onChoose: func(f *fakeWallpapers) {
			f.view.Block.File = "0123456789abcdef.png"
			f.view.State = wallpaper.StateOK
		},
	}

	var tester *ui.Tester
	completions := 0
	wizard := New(
		WithPreferences(prefs),
		WithLocaleRequest(func(tag string) {
			if tester != nil {
				tester.SetLocale(tag)
			}
		}),
		WithSync(syncPort),
		WithWallpapers(wallpapers),
		WithTerminalSettings(termService),
		WithCompletion(func() { completions++ }),
	)
	wizard.Show()

	tester = ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	// Step 1: Language -> switch to Spanish.
	spanish := i18n.Autonym("es")
	if err := tester.Click(spanish); err != nil {
		t.Fatalf("selecting %q: %v", spanish, err)
	}
	tester.Frame()
	m := locales.In("es")

	advance := func(stepName string) {
		t.Helper()
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("advancing past %s: %v", stepName, err)
		}
		tester.Frame()
	}
	advance("Language")

	// Step 2: Sync -> already connected as GitHub / octocat; advance.
	if !tester.HasText(m.OnboardingSyncTitle()) {
		t.Fatalf("expected Sync step, got: %v", tester.Texts())
	}
	advance("Sync")

	// Step 3: Appearance -> Dark theme + Amber accent.
	if err := tester.Click(m.SettingsThemeDark()); err != nil {
		t.Fatalf("choosing Dark theme: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.SettingsAccentAmber()); err != nil {
		t.Fatalf("choosing Amber accent: %v", err)
	}
	tester.Frame()
	advance("Appearance")

	// Step 4: Background -> import a wallpaper image.
	if err := tester.Click(m.SettingsWallpaperChoose()); err != nil {
		t.Fatalf("choosing wallpaper image: %v", err)
	}
	tester.Frame()
	advance("Background")

	// Step 5: Fonts -> UI font "Inter", terminal font "Fira Code", ligatures off.
	if err := tester.Click(m.SettingsUIFont()); err != nil {
		t.Fatalf("focusing interface font: %v", err)
	}
	tester.Type("Inter")
	tester.Frame()
	if err := tester.Click(domainpreferences.BundledTerminalFontFamily); err != nil {
		t.Fatalf("opening terminal font picker: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Fira Code"); err != nil {
		t.Fatalf("choosing Fira Code: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.SettingsTerminalFontLigatures()); err != nil {
		t.Fatalf("toggling ligatures off: %v", err)
	}
	tester.Frame()
	advance("Fonts")

	// Step 6: Lens -> turn Lens off (RawTerminalMode = true).
	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatalf("turning Lens off: %v", err)
	}
	tester.Frame()
	if !termStore.settings.RawTerminalMode {
		t.Fatal("Lens toggle did not persist RawTerminalMode = true")
	}
	advance("Lens")

	// Step 7: Startup -> choose Monitoring.
	if err := tester.Click(m.SettingsStartupMonitoring()); err != nil {
		t.Fatalf("choosing Monitoring startup landing: %v", err)
	}
	tester.Frame()
	advance("Startup")

	// Step 8: Done -> verify all seven chosen values appear in the recap.
	if !tester.HasText(m.OnboardingDoneTitle()) {
		t.Fatalf("expected Done step, got: %v", tester.Texts())
	}
	wantRecap := []string{
		spanish,
		m.SettingsSyncProviderGitHub() + " · octocat",
		m.SettingsThemeDark() + " · " + m.SettingsAccentAmber(),
		m.OnboardingRecapWallpaperSet(),
		"Inter · Fira Code · " + m.OnboardingRecapLigaturesOff(),
		m.OnboardingRecapDisabled(),
		m.SettingsStartupMonitoring(),
	}
	for _, want := range wantRecap {
		if !tester.HasText(want) {
			t.Fatalf("recap missing chosen value %q: %v", want, tester.Texts())
		}
	}

	// Going Back, changing Startup to Terminal, and returning to Done must
	// update the recap dynamically.
	if err := tester.Click(m.OnboardingBack()); err != nil {
		t.Fatalf("clicking Back from Done: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.SettingsStartupTerminal()); err != nil {
		t.Fatalf("changing Startup to Terminal: %v", err)
	}
	tester.Frame()
	advance("Startup (after Back)")

	if !tester.HasText(m.SettingsStartupTerminal()) {
		t.Fatalf("recap did not update Startup to %q: %v", m.SettingsStartupTerminal(), tester.Texts())
	}
	if tester.HasText(m.SettingsStartupMonitoring()) {
		t.Fatalf("recap still showed stale Startup %q: %v", m.SettingsStartupMonitoring(), tester.Texts())
	}

	// Clicking "Start using" finishes onboarding, persists the flag, hides
	// the wizard, and invokes the completion callback.
	if err := tester.Click(m.OnboardingFinish()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingFinish(), err)
	}
	tester.Frame()

	if wizard.Visible() {
		t.Fatal("wizard stayed visible after clicking Start using")
	}
	if !store.settings.Layout.OnboardingCompleted {
		t.Fatal("Start using did not persist Layout.OnboardingCompleted = true")
	}
	if completions != 1 {
		t.Fatalf("completions = %d, want 1", completions)
	}
	if tester.HasText(m.OnboardingDoneTitle()) {
		t.Fatalf("wizard still rendered after completion: %v", tester.Texts())
	}
}

// TestDoneStepRecapsSyncProvidersAndBackgroundStates verifies the Done step
// formats WebDAV/S3 endpoints and wallpaper states cleanly without panicking
// or exposing internal storage hashes.
func TestDoneStepRecapsSyncProvidersAndBackgroundStates(t *testing.T) {
	m := locales.In("en")

	cases := []struct {
		name           string
		snapshot       appsync.Snapshot
		wallpaperView  wallpaper.ViewModel
		wantSync       string
		wantBackground string
	}{
		{
			name: "webdav endpoint and animated wallpaper",
			snapshot: appsync.Snapshot{
				Connected:      true,
				Provider:       appsync.ProviderWebDAV,
				WebDAVEndpoint: "https://dav.example.com/vault",
			},
			wallpaperView: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "hash.gif"},
				Kind:  wallpaper.MediaAnimated,
				State: wallpaper.StateOK,
			},
			wantSync:       m.SettingsSyncProviderWebDAV() + " · https://dav.example.com/vault",
			wantBackground: m.SettingsWallpaperAnimated(),
		},
		{
			name: "s3 endpoint and video wallpaper",
			snapshot: appsync.Snapshot{
				Connected:  true,
				Provider:   appsync.ProviderS3,
				S3Endpoint: "https://s3.example.com",
				S3Bucket:   "vault-bucket",
			},
			wallpaperView: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "hash.mp4"},
				Kind:  wallpaper.MediaVideo,
				State: wallpaper.StateOK,
			},
			wantSync:       m.SettingsSyncProviderS3() + " · https://s3.example.com",
			wantBackground: m.SettingsWallpaperVideo(),
		},
		{
			name: "s3 bucket fallback and missing wallpaper",
			snapshot: appsync.Snapshot{
				Connected: true,
				Provider:  appsync.ProviderS3,
				S3Bucket:  "vault-bucket",
			},
			wallpaperView: wallpaper.ViewModel{
				Block: domainpreferences.Wallpaper{File: "missing.png"},
				State: wallpaper.StateMissing,
			},
			wantSync:       m.SettingsSyncProviderS3() + " · vault-bucket",
			wantBackground: m.SettingsWallpaperMissing(),
		},
		{
			name: "disconnected sync and cleared wallpaper",
			snapshot: appsync.Snapshot{
				Connected: false,
				Provider:  appsync.ProviderGitHub,
			},
			wallpaperView: wallpaper.ViewModel{
				Block: domainpreferences.DefaultWallpaper(),
				State: wallpaper.StateOK,
			},
			wantSync:       m.OnboardingRecapNotConfigured(),
			wantBackground: m.SettingsWallpaperNoImage(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wizard := newWizard([]Step{&doneStep{}},
				WithSync(&fakeSync{snapshot: tc.snapshot}),
				WithWallpapers(&fakeWallpapers{view: tc.wallpaperView}),
			)
			wizard.Show()
			tester := ui.NewTester(wizard.View, 1100, 720)
			tester.SetLocale("en")
			tester.Frame()

			if !tester.HasText(tc.wantSync) {
				t.Fatalf("sync recap missing %q: %v", tc.wantSync, tester.Texts())
			}
			if !tester.HasText(tc.wantBackground) {
				t.Fatalf("background recap missing %q: %v", tc.wantBackground, tester.Texts())
			}
		})
	}
}

type closingProbeStep struct {
	closed int
}

func (*closingProbeStep) Title(locales.Messages) string       { return "probe" }
func (*closingProbeStep) Description(locales.Messages) string { return "" }
func (*closingProbeStep) Body(*ui.Context, *Context)          {}
func (s *closingProbeStep) Close()                            { s.closed++ }

// TestDoneStepStartUsingInvokesStepCloseHooks proves finishing from the Done
// step closes stateful steps (such as syncStep's credential store and workers),
// persists OnboardingCompleted, and runs the completion callback.
func TestDoneStepStartUsingInvokesStepCloseHooks(t *testing.T) {
	store := &memoryStore{settings: domainpreferences.Defaults()}
	prefs := apppreferences.NewService(store)
	if err := prefs.Load(context.Background()); err != nil {
		t.Fatal(err)
	}

	probe := &closingProbeStep{}
	completions := 0
	wizard := newWizard([]Step{probe, &doneStep{}},
		WithPreferences(prefs),
		WithCompletion(func() { completions++ }),
	)
	wizard.Show()
	tester := ui.NewTester(wizard.View, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("advancing to Done step: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.OnboardingFinish()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingFinish(), err)
	}
	tester.Frame()

	if probe.closed != 1 {
		t.Fatalf("step Close() called %d times, want 1", probe.closed)
	}
	if !store.settings.Layout.OnboardingCompleted {
		t.Fatal("Start using did not persist Layout.OnboardingCompleted")
	}
	if completions != 1 {
		t.Fatalf("completions = %d, want 1", completions)
	}
}

// TestDoneStepFitsDesktopAndMobileViewports verifies the Done step's recap and
// the wizard's Skip / Back / Start using footer stay inside bounds and
// clickable across desktop and compact phone viewports.
func TestDoneStepFitsDesktopAndMobileViewports(t *testing.T) {
	viewports := []struct {
		width  int
		height int
	}{
		{1100, 720},
		{390, 844},
		{375, 667},
	}

	m := locales.In("en")
	for _, vp := range viewports {
		t.Run(fmt.Sprintf("%dx%d", vp.width, vp.height), func(t *testing.T) {
			settings := domainpreferences.Defaults()
			settings.Appearance.ThemeMode = domainpreferences.ThemeDark
			settings.Appearance.AccentMode = domainpreferences.AccentCustom
			settings.Appearance.AccentColor = "160 84% 39%" // Emerald
			settings.Appearance.UIFont = "IBM Plex Sans"
			settings.Appearance.TerminalFontFamily = "fira-code"
			settings.Appearance.TerminalFontLigaturesOff = true
			settings.Layout.StartupLanding = domainpreferences.StartupTerminal

			store := &memoryStore{settings: settings}
			prefs := apppreferences.NewService(store)
			if err := prefs.Load(context.Background()); err != nil {
				t.Fatal(err)
			}
			termService, _ := newTerminalSettingsService(t, domainterminal.Settings{RawTerminalMode: true})

			completions := 0
			wizard := New(
				WithPreferences(prefs),
				WithSync(&fakeSync{snapshot: appsync.Snapshot{
					Connected:      true,
					Provider:       appsync.ProviderWebDAV,
					WebDAVEndpoint: "https://dav.example.com/natcatty/vault",
				}}),
				WithWallpapers(&fakeWallpapers{view: wallpaper.ViewModel{
					Block: domainpreferences.Wallpaper{File: "custom.png"},
					State: wallpaper.StateOK,
				}}),
				WithTerminalSettings(termService),
				WithCompletion(func() { completions++ }),
			)
			tester := openDoneStep(t, wizard, vp.width, vp.height, "en")

			for _, want := range []string{
				m.OnboardingLanguageTitle(),
				m.OnboardingSyncTitle(),
				m.OnboardingAppearanceTitle(),
				m.OnboardingBackgroundTitle(),
				m.OnboardingFontsTitle(),
				m.OnboardingLensTitle(),
				m.OnboardingStartupTitle(),
				"IBM Plex Sans · Fira Code · " + m.OnboardingRecapLigaturesOff(),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing recap content %q at %dx%d: %v", want, vp.width, vp.height, tester.Texts())
				}
			}

			for _, action := range []string{m.OnboardingSkip(), m.OnboardingBack(), m.OnboardingFinish()} {
				rect, ok := tester.Find(action)
				if !ok {
					t.Fatalf("footer action %q missing at %dx%d: %v", action, vp.width, vp.height, tester.Texts())
				}
				if rect.X < 0 || rect.Y < 0 || rect.X+rect.W > float32(vp.width) || rect.Y+rect.H > float32(vp.height) {
					t.Fatalf("footer action %q out of viewport %dx%d: %+v", action, vp.width, vp.height, rect)
				}
			}

			if err := tester.Click(m.OnboardingFinish()); err != nil {
				t.Fatalf("clicking %q at %dx%d: %v", m.OnboardingFinish(), vp.width, vp.height, err)
			}
			tester.Frame()

			if wizard.Visible() {
				t.Fatalf("wizard stayed visible after Finish at %dx%d", vp.width, vp.height)
			}
			if !store.settings.Layout.OnboardingCompleted {
				t.Fatalf("OnboardingCompleted not saved at %dx%d", vp.width, vp.height)
			}
			if completions != 1 {
				t.Fatalf("completions = %d at %dx%d, want 1", completions, vp.width, vp.height)
			}
		})
	}
}
