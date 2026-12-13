package onboarding

import (
	"context"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// fakeWallpapers is the Background step's test seam: it serves the current
// app-wide Wallpaper view model and records Choose and ClearImage calls along
// with the targets the step passed.
type fakeWallpapers struct {
	view          wallpaper.ViewModel
	viewTargets   []wallpaper.Target
	chooseTargets []wallpaper.Target
	clearTargets  []wallpaper.Target
	onChoose      func(*fakeWallpapers)
	onClear       func(*fakeWallpapers)
}

func (f *fakeWallpapers) View(target wallpaper.Target) wallpaper.ViewModel {
	f.viewTargets = append(f.viewTargets, target)
	return f.view
}

func (f *fakeWallpapers) Choose(target wallpaper.Target) {
	f.chooseTargets = append(f.chooseTargets, target)
	if f.onChoose != nil {
		f.onChoose(f)
	}
}

func (f *fakeWallpapers) ClearImage(target wallpaper.Target) {
	f.clearTargets = append(f.clearTargets, target)
	if f.onClear != nil {
		f.onClear(f)
	}
}

func openBackgroundStep(t *testing.T, wallpapers Wallpapers, width, height int) (*Wizard, *memoryStore, *ui.Tester) {
	t.Helper()
	store := &memoryStore{settings: domainpreferences.Defaults()}
	prefs := apppreferences.NewService(store)
	if err := prefs.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	opts := []Option{WithPreferences(prefs)}
	if wallpapers != nil {
		opts = append(opts, WithWallpapers(wallpapers))
	}
	wizard := New(opts...)
	wizard.Show()
	tester := ui.NewTester(wizard.View, width, height)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	for !tester.HasText(m.OnboardingBackgroundDescription()) {
		if err := tester.Click(m.OnboardingNext()); err != nil {
			t.Fatalf("advancing to Background section in Appearance step: %v", err)
		}
		tester.Frame()
	}
	return wizard, store, tester
}

// TestBackgroundStepSkipKeepsDefaultBackdrop proves a user who does not choose
// an image sees the default no-image state and can advance or skip without
// touching the Wallpaper port.
func TestBackgroundStepSkipKeepsDefaultBackdrop(t *testing.T) {
	m := locales.In("en")
	fake := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block: domainpreferences.DefaultWallpaper(),
			State: wallpaper.StateOK,
		},
	}

	_, _, tester := openBackgroundStep(t, fake, 1100, 720)

	if !tester.HasText(m.SettingsWallpaperNoImage()) {
		t.Fatalf("background step did not show %q: %v", m.SettingsWallpaperNoImage(), tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose()); !ok {
		t.Fatalf("background step has no %q button", m.SettingsWallpaperChoose())
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperClear()); ok {
		t.Fatalf("Clear button shown before any image is set")
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking %q: %v", m.OnboardingNext(), err)
	}
	tester.Frame()

	if !tester.HasText(m.OnboardingFontsTitle()) {
		t.Fatalf("Next did not advance past Background step: %v", tester.Texts())
	}
	if len(fake.viewTargets) == 0 {
		t.Fatal("background step never queried Wallpapers.View")
	}
	for _, target := range fake.viewTargets {
		if target != (wallpaper.Target{}) {
			t.Fatalf("View target = %+v, want zero app-wide target", target)
		}
	}
	if len(fake.chooseTargets) != 0 || len(fake.clearTargets) != 0 {
		t.Fatalf("skipping background touched wallpaper port: choose=%v clear=%v",
			fake.chooseTargets, fake.clearTargets)
	}
	if fake.view.Block.File != "" {
		t.Fatalf("default backdrop changed to %q", fake.view.Block.File)
	}
}

func solidTestBitmap(width, height int, c color.RGBA) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return ui.NewBitmap(img)
}

// TestBackgroundStepImportShowsAppliedWallpaper proves clicking Choose invokes
// the app-wide Wallpaper import, shows importing and loading states in turn,
// and exposes the applied preview and Clear action once ready.
func TestBackgroundStepImportShowsAppliedWallpaper(t *testing.T) {
	m := locales.In("en")
	fake := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block: domainpreferences.DefaultWallpaper(),
			State: wallpaper.StateOK,
		},
		onChoose: func(f *fakeWallpapers) {
			f.view.State = wallpaper.StateImporting
		},
	}

	_, _, tester := openBackgroundStep(t, fake, 1100, 720)

	if err := tester.Click(m.SettingsWallpaperChoose()); err != nil {
		t.Fatalf("clicking %q: %v", m.SettingsWallpaperChoose(), err)
	}
	tester.Frame()

	if len(fake.chooseTargets) != 1 || fake.chooseTargets[0] != (wallpaper.Target{}) {
		t.Fatalf("Choose targets = %+v, want one zero app-wide target", fake.chooseTargets)
	}
	if !tester.HasText(m.SettingsWallpaperImporting()) {
		t.Fatalf("importing state did not show %q: %v", m.SettingsWallpaperImporting(), tester.Texts())
	}
	if choose, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose()); !ok || !choose.Disabled {
		t.Fatalf("Choose button during import = %+v, %v; want disabled", choose, ok)
	}

	// Import succeeds; bitmap decodes asynchronously (loading state).
	fake.view.Block.File = "0123456789abcdef.png"
	fake.view.State = wallpaper.StateOK
	tester.Frame()

	if !tester.HasText(m.SettingsWallpaperLoading()) {
		t.Fatalf("loading state did not show %q: %v", m.SettingsWallpaperLoading(), tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperClear()); !ok {
		t.Fatalf("Clear button missing after Wallpaper was applied")
	}

	// Bitmap finishes decoding; preview is ready and "No image" / "Loading" are gone.
	fake.view.Preview = solidTestBitmap(4, 4, color.RGBA{R: 120, G: 180, B: 220, A: 255})
	tester.Frame()

	if tester.HasText(m.SettingsWallpaperNoImage()) || tester.HasText(m.SettingsWallpaperLoading()) {
		t.Fatalf("applied Wallpaper still showed placeholder text: %v", tester.Texts())
	}
	wantPreview := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(),
		m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"),
	)
	if _, ok := tester.AccessByRole(ui.RoleButton, wantPreview); !ok {
		t.Fatalf("applied preview button not labelled %q", wantPreview)
	}
}

// TestBackgroundStepClearRemovesImage proves clicking Clear removes the
// app-wide Wallpaper image and returns the step to the default backdrop state.
func TestBackgroundStepClearRemovesImage(t *testing.T) {
	m := locales.In("en")
	block := domainpreferences.DefaultWallpaper()
	block.File = "0123456789abcdef.png"
	fake := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block:   block,
			State:   wallpaper.StateOK,
			Preview: solidTestBitmap(4, 4, color.RGBA{R: 50, G: 100, B: 150, A: 255}),
		},
		onClear: func(f *fakeWallpapers) {
			f.view.Block.File = ""
			f.view.Preview = nil
			f.view.State = wallpaper.StateOK
		},
	}

	_, _, tester := openBackgroundStep(t, fake, 1100, 720)

	if err := tester.Click(m.SettingsWallpaperClear()); err != nil {
		t.Fatalf("clicking %q: %v", m.SettingsWallpaperClear(), err)
	}
	tester.Frame()

	if len(fake.clearTargets) != 1 || fake.clearTargets[0] != (wallpaper.Target{}) {
		t.Fatalf("ClearImage targets = %+v, want one zero app-wide target", fake.clearTargets)
	}
	if !tester.HasText(m.SettingsWallpaperNoImage()) {
		t.Fatalf("after Clear, step did not show %q: %v", m.SettingsWallpaperNoImage(), tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperClear()); ok {
		t.Fatalf("Clear button remained visible after removing the image")
	}
}

// TestBackgroundStepFailedImportShowsErrorAndDoesNotBlockAdvancing proves a
// failed Wallpaper import surfaces its localized error message, keeps Choose
// available to retry, and lets the user continue through the wizard.
func TestBackgroundStepFailedImportShowsErrorAndDoesNotBlockAdvancing(t *testing.T) {
	m := locales.In("en")
	fake := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block: domainpreferences.DefaultWallpaper(),
			State: wallpaper.StateOK,
		},
		onChoose: func(f *fakeWallpapers) {
			f.view.State = wallpaper.StateFailed
			f.view.Problem = wallpaper.ProblemUnsupported
		},
	}

	_, _, tester := openBackgroundStep(t, fake, 1100, 720)

	if err := tester.Click(m.SettingsWallpaperChoose()); err != nil {
		t.Fatalf("clicking %q: %v", m.SettingsWallpaperChoose(), err)
	}
	tester.Frame()

	if !tester.HasText(m.SettingsWallpaperUnsupported()) {
		t.Fatalf("failed import did not show %q: %v", m.SettingsWallpaperUnsupported(), tester.Texts())
	}
	if choose, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose()); !ok || choose.Disabled {
		t.Fatalf("Choose button after failure = %+v, %v; want enabled for retry", choose, ok)
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("failed import blocked %q: %v", m.OnboardingNext(), err)
	}
	tester.Frame()

	if !tester.HasText(m.OnboardingFontsTitle()) {
		t.Fatalf("Next after failed import did not advance to Fonts: %v", tester.Texts())
	}
}

// TestBackgroundStepWithoutWallpapersPortDisablesControls proves the step
// handles a nil Wallpapers port cleanly: controls are disabled, nothing
// panics, and navigation still works.
func TestBackgroundStepWithoutWallpapersPortDisablesControls(t *testing.T) {
	m := locales.In("en")
	_, _, tester := openBackgroundStep(t, nil, 1100, 720)

	choose, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose())
	if !ok {
		t.Fatalf("missing %q button when Wallpapers port is nil", m.SettingsWallpaperChoose())
	}
	if !choose.Disabled {
		t.Fatalf("%q button should be disabled when Wallpapers port is nil", m.SettingsWallpaperChoose())
	}
	preview, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperNoImage())
	if !ok || !preview.Disabled {
		t.Fatalf("preview button = %+v, %v; want disabled when Wallpapers port is nil", preview, ok)
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking %q with nil Wallpapers: %v", m.OnboardingNext(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingFontsTitle()) {
		t.Fatalf("Next did not advance with nil Wallpapers: %v", tester.Texts())
	}
}

// TestBackgroundStepFooterStaysClickableAtMobileSize proves the compact layout
// keeps the wizard navigation footer visible and clickable on a narrow phone
// viewport even when an error message is shown.
func TestBackgroundStepFooterStaysClickableAtMobileSize(t *testing.T) {
	m := locales.In("en")
	fake := &fakeWallpapers{
		view: wallpaper.ViewModel{
			Block:   domainpreferences.DefaultWallpaper(),
			State:   wallpaper.StateFailed,
			Problem: wallpaper.ProblemTooLarge,
		},
	}

	_, _, tester := openBackgroundStep(t, fake, 375, 667)

	if !tester.HasText(m.SettingsWallpaperTooLarge()) {
		t.Fatalf("mobile background step did not show error %q: %v", m.SettingsWallpaperTooLarge(), tester.Texts())
	}
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("clicking %q on mobile viewport: %v", m.OnboardingNext(), err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingFontsTitle()) {
		t.Fatalf("Next did not advance on mobile viewport: %v", tester.Texts())
	}
}
