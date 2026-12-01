package store

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appkeybindings "github.com/mslxl/natcatty/application/keybindings"
	apppreferences "github.com/mslxl/natcatty/application/preferences"
	domainkeybindings "github.com/mslxl/natcatty/domain/keybindings"
	moshmodel "github.com/mslxl/natcatty/domain/model/mosh"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

func TestKeyBindingsStoreRoundTripsAndToleratesBadFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	store := OpenKeyBindings(path)

	state, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Scheme != "" || len(state.Overrides) != 0 {
		t.Fatalf("missing file = %+v", state)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, err = store.Load(context.Background()); err != nil || len(state.Overrides) != 0 {
		t.Fatalf("malformed file = %+v, err = %v", state, err)
	}

	want := appkeybindings.State{
		Scheme: domainkeybindings.SchemePC,
		Overrides: domainkeybindings.Overrides{
			string(domainkeybindings.SchemePC): {"open-local": "Ctrl + Shift + L"},
		},
		SuppressedMenus: []string{"menu.quit"},
	}
	if err := store.Save(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Scheme != want.Scheme || got.Overrides[string(domainkeybindings.SchemePC)]["open-local"] != "Ctrl + Shift + L" {
		t.Fatalf("loaded = %+v, want %+v", got, want)
	}
	if len(got.SuppressedMenus) != 1 || got.SuppressedMenus[0] != "menu.quit" {
		t.Fatalf("suppressed = %v", got.SuppressedMenus)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

// TestPreferencesStoreUpgradesTerminalFollowing keeps the original's upgrade:
// a profile that predates following keeps a scheme its user picked, one still
// on the default follows the app, and a stored answer is kept as written.
func TestPreferencesStoreUpgradesTerminalFollowing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	store := OpenPreferences(path)
	cases := []struct {
		document string
		want     bool
	}{
		{`{"version":1,"appearance":{"terminalTheme":"dracula"}}`, false},
		{`{"version":1,"appearance":{"terminalTheme":"netcatty-dark"}}`, true},
		{`{"version":1,"layout":{"showSftpTab":false}}`, true},
		{`{"version":1,"appearance":{"terminalTheme":"dracula","followAppTerminalTheme":true}}`, true},
		{`{"version":1,"appearance":{"followAppTerminalTheme":false}}`, false},
	}
	for _, c := range cases {
		if err := os.WriteFile(path, []byte(c.document), 0o600); err != nil {
			t.Fatal(err)
		}
		settings, err := store.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if settings.Appearance.FollowAppTerminalTheme != c.want {
			t.Errorf("%s: following = %v, want %v", c.document, settings.Appearance.FollowAppTerminalTheme, c.want)
		}
	}
}

func TestPreferencesStoreOverlaysPartialFilesOnDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	store := OpenPreferences(path)

	settings, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !domainpreferences.Equal(settings, domainpreferences.Defaults()) {
		t.Fatalf("missing file = %+v", settings)
	}
	if settings.Layout.RestorePreviousSession {
		t.Error("a missing preferences file enabled session restore")
	}

	loadDocument := func(document string) domainpreferences.Settings {
		t.Helper()
		if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
		settings, err := store.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}

	// An older or hand-edited document must keep the defaults for every
	// field it does not mention.
	settings = loadDocument(`{"version":1,"layout":{"showSftpTab":false}}`)
	if settings.Layout.ShowSFTPTab {
		t.Error("showSftpTab override was not loaded")
	}
	if !settings.Layout.ShowHostTreeSidebar || settings.Layout.RestorePreviousSession {
		t.Errorf("absent booleans lost their defaults: %+v", settings.Layout)
	}
	if settings.Appearance.TerminalFontSize != domainpreferences.DefaultTerminalFontSize {
		t.Errorf("absent appearance lost its default: %+v", settings.Appearance)
	}

	// Restore is opt-in: an explicit true in the file is honored, and a file
	// that omits the field keeps the off default (asserted above).
	settings = loadDocument(`{"version":1,"layout":{"restorePreviousSession":true}}`)
	if !settings.Layout.RestorePreviousSession {
		t.Error("explicit restorePreviousSession true was not loaded")
	}

	if err := store.Save(context.Background(), domainpreferences.Defaults()); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !domainpreferences.Equal(loaded, domainpreferences.Defaults()) {
		t.Fatalf("round trip = %+v", loaded)
	}
}

// TestPreferencesStoreOverlaysMotionOnDefaults proves motion needs no
// migration: a document written before the block existed loads with motion on,
// and a partial block overrides only the keys it names.
func TestPreferencesStoreOverlaysMotionOnDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	store := OpenPreferences(path)
	loadDocument := func(document string) domainpreferences.Settings {
		t.Helper()
		if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
		settings, err := store.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}

	defaults := domainpreferences.Defaults().Appearance.Motion
	// An older version-1 document has no motion object at all.
	settings := loadDocument(`{"version":1,"appearance":{"terminalFontSize":15}}`)
	if !reflect.DeepEqual(settings.Appearance.Motion, defaults) {
		t.Fatalf("an old document loaded motion %+v, want the defaults %+v",
			settings.Appearance.Motion, defaults)
	}

	// A partial object keeps every key it omits at its default.
	settings = loadDocument(`{"version":1,"appearance":{"motion":{"enabled":false,"tabSwitch":false,"speed":"fast"}}}`)
	want := defaults
	want.Enabled = false
	want.TabSwitch = false
	want.Speed = domainpreferences.MotionFast
	if !reflect.DeepEqual(settings.Appearance.Motion, want) {
		t.Fatalf("a partial motion object = %+v, want %+v", settings.Appearance.Motion, want)
	}

	// An unknown style normalizes to its default without disturbing the
	// booleans, including an explicit false beside it.
	settings = loadDocument(`{"version":1,"appearance":{"motion":{"paneClose":false,"openStyle":"bounce","speed":"instant"}}}`)
	want = defaults
	want.PaneClose = false
	if !reflect.DeepEqual(settings.Appearance.Motion, want) {
		t.Fatalf("an unknown style = %+v, want %+v", settings.Appearance.Motion, want)
	}
}

// TestPreferencesStoreDefaultsTerminalCursorWithoutMigration proves an old
// document, written before the cursor animation block existed, loads its
// defaults, and a partial block overrides only the keys it names.
func TestPreferencesStoreDefaultsTerminalCursorWithoutMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	store := OpenPreferences(path)
	loadDocument := func(document string) domainpreferences.Settings {
		t.Helper()
		if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
		settings, err := store.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}

	settings := loadDocument(`{"version":2,"appearance":{"terminalFontSize":22}}`)
	got := settings.Appearance.Motion.TerminalCursor
	want := domainpreferences.TerminalCursorMotion{Enabled: true, Length: 0.15, TrailSize: 1.0}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("an old document loaded the cursor animation %+v, want %+v", got, want)
	}

	settings = loadDocument(`{"version":2,"appearance":{"motion":{"terminalCursor":{"enabled":false,"vfxModes":["ripple","bogus","ripple"]}}}}`)
	got = settings.Appearance.Motion.TerminalCursor
	want = domainpreferences.TerminalCursorMotion{
		Enabled:   false,
		Length:    0.15,
		TrailSize: 1.0,
		VfxModes:  []string{domainpreferences.CursorVfxRipple},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("a partial cursor animation = %+v, want %+v", got, want)
	}
}

// TestSFTPTransferSettingsSurviveRestart proves the three transfer settings,
// including compressed upload's default-on state, are saved and read back by a
// new service over the same preferences file after a restart.
func TestSFTPTransferSettingsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	ctx := context.Background()

	first := apppreferences.NewService(OpenPreferences(path))
	if err := first.Load(ctx); err != nil {
		t.Fatal(err)
	}
	defaults := first.Settings().SFTPEditor
	if !defaults.UseCompressedUpload {
		t.Errorf("compressed upload is not on by default: %+v", defaults)
	}
	if defaults.AutoSync || defaults.FollowTerminalCwd {
		t.Errorf("auto-sync and follow-cwd are not off by default: %+v", defaults)
	}

	if err := first.Update(func(settings *domainpreferences.Settings) {
		settings.SFTPEditor.UseCompressedUpload = false
		settings.SFTPEditor.AutoSync = true
		settings.SFTPEditor.FollowTerminalCwd = true
	}); err != nil {
		t.Fatal(err)
	}

	second := apppreferences.NewService(OpenPreferences(path))
	if err := second.Load(ctx); err != nil {
		t.Fatal(err)
	}
	got := second.Settings().SFTPEditor
	if got.UseCompressedUpload || !got.AutoSync || !got.FollowTerminalCwd {
		t.Fatalf("SFTP transfer settings after restart = %+v", got)
	}
}

// TestPreferencesStoreIgnoresTheRemovedTransportChoice proves a document from
// an older build, which still carries the transport implementation keys, loads
// without a migration and keeps the Mosh prediction setting. The stale keys are
// dropped on the next save.
func TestPreferencesStoreIgnoresTheRemovedTransportChoice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	ctx := context.Background()
	document := `{"version":2,"transport":{"implementation":"bundled",` +
		`"implementationExplicit":true,"moshPredictionDisplay":"always"}}`
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	store := OpenPreferences(path)
	settings, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Transport.MoshPredictionDisplay; got != moshmodel.PredictionAlways {
		t.Fatalf("prediction display = %q, want always", got)
	}
	if err := store.Save(ctx, settings); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "implementation") {
		t.Fatalf("the removed transport choice was saved again:\n%s", data)
	}
}

// TestAppearanceSelectionSurvivesRestart proves the Appearance document is
// saved before it is published and reads back as the same selection after a
// new service over the same file starts.
func TestAppearanceSelectionSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	ctx := context.Background()

	wantWallpaper := domainpreferences.Wallpaper{
		File: strings.Repeat("d", 64) + ".png", Opacity: 0.35,
		Fill: domainpreferences.WallpaperFillPlain, Anchor: domainpreferences.WallpaperAnchorTop,
		FlipH: true,
	}
	first := apppreferences.NewService(OpenPreferences(path))
	if err := first.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := first.Update(func(settings *domainpreferences.Settings) {
		appearance := &settings.Appearance
		appearance.ThemeMode = domainpreferences.ThemeDark
		appearance.LightTheme = "ivory"
		appearance.DarkTheme = "vscode"
		appearance.AccentMode = domainpreferences.AccentCustom
		appearance.AccentColor = "48 96% 53%"
		appearance.AppIcon = "rainbow"
		appearance.WindowOpacity = 0.7
		appearance.TerminalTheme = "custom-imported"
		appearance.Wallpaper = wantWallpaper
	}); err != nil {
		t.Fatal(err)
	}

	second := apppreferences.NewService(OpenPreferences(path))
	if err := second.Load(ctx); err != nil {
		t.Fatal(err)
	}
	got := second.Settings().Appearance
	if got.ThemeMode != domainpreferences.ThemeDark || got.LightTheme != "ivory" ||
		got.DarkTheme != "vscode" || got.AccentMode != domainpreferences.AccentCustom ||
		got.AccentColor != "48 96% 53%" || got.AppIcon != "rainbow" ||
		got.WindowOpacity != 0.7 || got.TerminalTheme != "custom-imported" ||
		got.Wallpaper != wantWallpaper {
		t.Fatalf("appearance after restart = %+v", got)
	}
}

// TestPreferencesStoreAddsWallpaperWithoutVersionBump proves a version-2
// document written before the Wallpaper block existed loads its defaults and
// saves them back without changing the version.
func TestPreferencesStoreAddsWallpaperWithoutVersionBump(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	ctx := context.Background()
	if err := os.WriteFile(path,
		[]byte(`{"version":2,"appearance":{"terminalFontSize":22}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	store := OpenPreferences(path)
	settings, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Appearance.Wallpaper; got != domainpreferences.DefaultWallpaper() {
		t.Fatalf("absent Wallpaper loaded as %+v, want the defaults", got)
	}
	if err := store.Save(ctx, settings); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 2`) {
		t.Fatalf("save changed the document version:\n%s", data)
	}
	if !strings.Contains(string(data), `"wallpaper"`) {
		t.Fatalf("save omitted the Wallpaper block:\n%s", data)
	}

	reloaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Appearance.Wallpaper; got != domainpreferences.DefaultWallpaper() {
		t.Fatalf("reloaded Wallpaper = %+v, want the defaults", got)
	}
}
