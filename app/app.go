//go:build !ios && !android

// Package app is the composition root: it constructs the windows, the shell
// state, the command registry, and the native menu, and wires MyGo's
// application lifecycle to them. It is the only package besides main that
// knows the whole application graph.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/mslxl/natcatty/ui/terminal"

	fileapplock "github.com/mslxl/natcatty/adapters/applock"
	adapteratuinimport "github.com/mslxl/natcatty/adapters/atuinimport"
	adapteret "github.com/mslxl/natcatty/adapters/et"
	adaptergdrive "github.com/mslxl/natcatty/adapters/gdrive"
	adaptergithub "github.com/mslxl/natcatty/adapters/github"
	"github.com/mslxl/natcatty/adapters/histfile"
	adapterslaunch "github.com/mslxl/natcatty/adapters/launch"
	"github.com/mslxl/natcatty/adapters/localpty"
	adapteronedrive "github.com/mslxl/natcatty/adapters/onedrive"
	adapterpluginaudit "github.com/mslxl/natcatty/adapters/pluginaudit"
	adapterplugindirectory "github.com/mslxl/natcatty/adapters/plugindirectory"
	adapterplugini18n "github.com/mslxl/natcatty/adapters/plugini18n"
	adapterplugininstall "github.com/mslxl/natcatty/adapters/plugininstall"
	adapterpluginmanifest "github.com/mslxl/natcatty/adapters/pluginmanifest"
	adapterpluginpackage "github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterpluginscheduler "github.com/mslxl/natcatty/adapters/pluginscheduler"
	adapterpluginsettings "github.com/mslxl/natcatty/adapters/pluginsettings"
	adapters3 "github.com/mslxl/natcatty/adapters/s3"
	adapterserial "github.com/mslxl/natcatty/adapters/serial"
	adaptersftp "github.com/mslxl/natcatty/adapters/sftp"
	"github.com/mslxl/natcatty/adapters/shellhook"
	sshadapter "github.com/mslxl/natcatty/adapters/ssh"
	"github.com/mslxl/natcatty/adapters/store"
	adaptersyncbackup "github.com/mslxl/natcatty/adapters/syncbackup"
	adaptersyncedsettings "github.com/mslxl/natcatty/adapters/syncedsettings"
	adaptersyncstore "github.com/mslxl/natcatty/adapters/syncstore"
	adaptersyncvault "github.com/mslxl/natcatty/adapters/syncvault"
	adapterstnet "github.com/mslxl/natcatty/adapters/telnet"
	"github.com/mslxl/natcatty/adapters/textcodec"
	adapterbackup "github.com/mslxl/natcatty/adapters/vaultbackup"
	adaptervnc "github.com/mslxl/natcatty/adapters/vnc"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
	adapterwebdav "github.com/mslxl/natcatty/adapters/webdav"
	appapplock "github.com/mslxl/natcatty/application/applock"
	"github.com/mslxl/natcatty/application/autocomplete"
	"github.com/mslxl/natcatty/application/command"
	appconnection "github.com/mslxl/natcatty/application/connection"
	appdesktop "github.com/mslxl/natcatty/application/desktop"
	appfileopen "github.com/mslxl/natcatty/application/fileopen"
	appforwarding "github.com/mslxl/natcatty/application/forwarding"
	apphistory "github.com/mslxl/natcatty/application/history"
	historysync "github.com/mslxl/natcatty/application/historysync"
	apphostatuin "github.com/mslxl/natcatty/application/hostatuin"
	appkeybindings "github.com/mslxl/natcatty/application/keybindings"
	appmcp "github.com/mslxl/natcatty/application/mcp"
	appmonitor "github.com/mslxl/natcatty/application/monitor"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/application/session/autologin"
	appsync "github.com/mslxl/natcatty/application/sync"
	appsysmanager "github.com/mslxl/natcatty/application/sysmanager"
	appterminalsettings "github.com/mslxl/natcatty/application/terminalsettings"
	appthemes "github.com/mslxl/natcatty/application/themes"
	apptransfer "github.com/mslxl/natcatty/application/transfer"
	appvault "github.com/mslxl/natcatty/application/vault"
	appbackup "github.com/mslxl/natcatty/application/vaultbackup"
	appview "github.com/mslxl/natcatty/application/view"
	appworkspace "github.com/mslxl/natcatty/application/workspace"
	domainhistory "github.com/mslxl/natcatty/domain/history"
	domainkeybindings "github.com/mslxl/natcatty/domain/keybindings"
	"github.com/mslxl/natcatty/domain/model"
	domainserial "github.com/mslxl/natcatty/domain/model/serial"
	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	"github.com/mslxl/natcatty/internal/adapters/mcprpc"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
	platformsecrets "github.com/mslxl/natcatty/platform/secrets"
	uiapplock "github.com/mslxl/natcatty/ui/applock"
	editorui "github.com/mslxl/natcatty/ui/editor"
	uiforwarding "github.com/mslxl/natcatty/ui/forwarding"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	logsui "github.com/mslxl/natcatty/ui/logs"
	uimonitoring "github.com/mslxl/natcatty/ui/monitoring"
	uionboarding "github.com/mslxl/natcatty/ui/onboarding"
	quakeui "github.com/mslxl/natcatty/ui/quake"
	uisearch "github.com/mslxl/natcatty/ui/search"
	serialui "github.com/mslxl/natcatty/ui/serial"
	sessionui "github.com/mslxl/natcatty/ui/session"
	"github.com/mslxl/natcatty/ui/settings"
	"github.com/mslxl/natcatty/ui/shell"
	"github.com/mslxl/natcatty/ui/shell/state"
	uisysmanager "github.com/mslxl/natcatty/ui/sysmanager"
	transferui "github.com/mslxl/natcatty/ui/transfer"
	transferstate "github.com/mslxl/natcatty/ui/transfer/state"
	vaultui "github.com/mslxl/natcatty/ui/vault"
	vaultsection "github.com/mslxl/natcatty/ui/vault/section"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
	vncui "github.com/mslxl/natcatty/ui/vnc"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// Run starts Natcatty and blocks until the application quits.
func Run() error {
	// A development build keeps its Vault and secrets in the working
	// directory, never in the real profile or the OS credential store.
	if mygo.IsDev() {
		return runDevProfile()
	}
	return run(runOptions{})
}

// runOptions are the composition-root decisions that must be made before the
// stores and services are built. They are explicit arguments, never globals.
type runOptions struct {
	// devProfile keeps a development build on a throwaway profile in the
	// working directory. Run sets it only when MyGo reports a development
	// build, so a production build never sees it.
	devProfile bool
	// secrets, when set, replaces the OS credential store outright. Debug
	// harnesses pass an in-memory store so an unattended run never reaches
	// the keychain or waits on its permission prompt.
	secrets platformsecrets.Store
	// userDataRoot, when set, isolates every store under one temporary
	// profile. The launch smoke uses it so per-user app-directory approval
	// state never touches the real profile.
	userDataRoot string
	// resourcesRoot, when set, replaces mygo.PathResources before discovery.
	// The launch smoke uses a temporary resource tree so its app-directory
	// package is discovered without modifying the working tree.
	resourcesRoot string
}

// isolated reports whether the process must stay away from the user's real
// data and machine integration. The dev profile qualifies; the normal app
// does not.
func (o runOptions) isolated() bool { return o.devProfile }

// suppressesDesktopIntegration reports whether the process must not touch the
// tray, global hotkeys, login items, notifications, or the Dock icon. The dev
// profile suppresses them; the packaged smoke keeps its normal wiring.
func (o runOptions) suppressesDesktopIntegration() bool { return o.devProfile }

// importsShellHistory reports whether the composition root may read the real
// shell history files. An isolated run keeps the real ~/.zsh_history and
// friends out of the throwaway profile.
func (o runOptions) importsShellHistory() bool { return !o.isolated() }

// registersURLScheme reports whether the app may claim the OS ssh handler. An
// isolated run must not switch the user's real handler to a temporary build.
func (o runOptions) registersURLScheme() bool { return !o.isolated() }

// run is the composition root proper.
func run(options runOptions) error {
	var windows *windowManager
	var mainWindow hostWindow
	var gate *uiapplock.Gate
	var settingsState *settings.AppLockState
	var desktopState *settings.DesktopState
	var terminalState *settings.TerminalState
	var desktopService *appdesktop.Service
	var terminalService *appterminalsettings.Service
	var preferenceService *apppreferences.Service
	var wallpaperRT *wallpaperRuntime
	var wallpaperManager *wallpaper.Manager
	var themeService *appthemes.Service
	var themesState *settings.ThemesState
	var licensesState *settings.LicensesState
	var currentTerminalTheme func() domaintheme.TerminalTheme
	var keybindingService *appkeybindings.Service
	var transferState *transferstate.State
	var filesState *transferstate.State
	var fileOpenService *appfileopen.Service
	var editorState *editorui.State
	var associationsState *settings.AssociationsState
	var shellState *state.State
	var quakeState *quakeui.State
	// dispatcher is built after the shell state, whose surfaces resolve the
	// host-list chord through it. The closure below only runs during frames.
	var dispatcher *bindingDispatcher
	var preferencesState *settings.PreferencesState
	var shortcutsState *settings.ShortcutsState
	var searchState *settings.SearchState
	var syncService *appsync.Service
	var vaultState *vaultstate.State
	var syncState *settings.SyncState
	var registry *command.Registry
	var pluginSurfaceState *pluginSurface
	var pluginManager *appplugin.Manager
	var pluginDevelopmentCancel context.CancelFunc
	var pluginSettingsState *settings.PluginsState
	var currentMenu *mygo.Menu
	var historyService *apphistory.Service
	var appLock *appapplock.Service
	var atuinState *settings.AtuinState
	var logsState *logsui.State
	var sessions *appsession.Service
	// scriptTriggers is built after the Session service (it needs the runtime
	// and the MCP mode) and is read through the connect hook registered below.
	var scriptTriggers *onConnectTriggers
	var externalMCPRuntime *externalMCPEndpoints
	var desktopCtl *desktopController
	var ready bool
	var focusRequested bool

	// The plugin sandbox scheme is process-wide and must exist before any
	// window is created: MyGo snapshots custom schemes when a window starts.
	// The handler resolves the manager lazily, so a window opened before
	// plugin restore still serves nothing rather than another plugin's assets.
	// Plugin pages are untrusted and reach the host only through the
	// same-origin bridge endpoint, so no MyGo binding is registered.
	webviewRouter := newPluginWebviewRouter()
	webviewPort := newMygoWebviewPort(webviewRouter)
	if err := installPluginWebviewScheme(func() *appplugin.Manager { return pluginManager },
		webviewRouter); err != nil {
		return err
	}

	// A later launch hands its command line to the running instance and exits.
	// Focus the existing main window and open any Host target it carried; a
	// URL is delivered separately to OnOpenURL. If readiness has not run yet,
	// the target is queued.
	secondInstance := func(args []string, _ string) {
		if !ready {
			focusRequested = true
		} else if windows != nil {
			windows.SecondInstance()
		}
		if desktopCtl != nil {
			desktopCtl.HandleLaunchArgs(args)
		}
	}
	if !options.isolated() && !singleInstancePrimary(mygoInstanceLock{}, secondInstance) {
		return nil
	}
	registerBundledFonts()

	invalidate := func() {
		if windows != nil {
			windows.InvalidateAll()
		} else if mainWindow != nil && !mainWindow.IsDestroyed() {
			mainWindow.Invalidate()
		}
		if desktopCtl != nil {
			desktopCtl.ScheduleSync()
		}
	}

	// notifySyncLocalChange feeds portable-setting writes into the same
	// debounced automatic sync as Vault writes. The sync service ignores the
	// call while stopped or while auto-sync is off.
	notifySyncLocalChange := func() {
		if syncService != nil {
			syncService.NotifyLocalChange()
		}
	}

	// openSettings is provided by the window manager below: one Settings
	// window per app, as ADR 0006 requires.

	userData, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return err
	}
	if err := setupBrowserStores(userData); err != nil {
		return err
	}
	browserBookmarks.Subscribe(notifySyncLocalChange)

	// Desktop integration lives in a versioned JSON file beside App Lock. The
	// OS login-item state is refreshed once the application is ready; MyGo's
	// native APIs cannot answer before Run. A development profile injects no
	// ports, so it never claims a global accelerator, rewrites the real login
	// item, or shows a system notification.
	var hotkeys appdesktop.Hotkeys
	var autoStart appdesktop.AutoLauncher
	var notifier appdesktop.Notifier
	if !options.suppressesDesktopIntegration() {
		hotkeys = hotkeyRegistrar{}
		autoStart = autoLauncher{}
		notifier = &nativeNotifier{
			locale: func() string { return mygo.App.Locale() },
			// The request carries the Session the event belongs to, so a click
			// lands on the window and Tab that own it: the main window for a
			// shell Session, the Dropdown Panel for a Quake Session.
			onClick: func(request appdesktop.Notification) {
				if desktopCtl != nil {
					desktopCtl.HandleNotificationClick(request)
				}
			},
		}
	}
	desktopService = appdesktop.NewService(
		store.OpenDesktop(filepath.Join(userData, "desktop-settings.json")),
		hotkeys,
		autoStart,
		notifier,
		appdesktop.WithGOOS(runtime.GOOS),
	)
	if err := desktopService.Load(context.Background()); err != nil {
		return err
	}
	desktopState = settings.NewDesktopState(desktopService,
		settings.WithDesktopRedrawRequest(invalidate))

	// Terminal behavior settings live beside the desktop settings. A missing
	// file is the original defaults; a malformed one also loads as defaults so
	// it cannot stop the app from starting.
	terminalService = appterminalsettings.NewService(
		store.OpenTerminalSettings(filepath.Join(userData, "terminal-settings.json")),
		appterminalsettings.WithChangeHook(func(current domainterminal.Settings) {
			invalidate()
			// A lowered Connection Log retention limit takes effect
			// immediately instead of waiting for the next recorded command.
			if historyService != nil {
				_, _ = historyService.Prune(context.Background())
			}
			// The original's OSC 52 handler read Settings on every request.
			// Apply a change to live Sessions as well as future ones.
			if sessions != nil {
				sessions.SetClipboardPolicy(current.OSC52)
				sessions.SetHighlightPolicy(current.KeywordHighlightEnabled,
					current.KeywordHighlightRules)
			}
			notifySyncLocalChange()
		}),
	)
	_ = terminalService.Load(context.Background())
	terminalState = settings.NewTerminalState(terminalService,
		settings.WithTerminalRedrawRequest(invalidate))

	// Non-AI preferences and the keyboard-binding document live beside the
	// terminal settings. Both load before the shell exists, so a new Session
	// reads the current font and key bindings. The service's change hook is
	// installed with SetChangeHook once the runtime it publishes to exists;
	// that call replaces any hook given here, so it must not be relied on.
	preferenceService = apppreferences.NewService(
		store.OpenPreferences(filepath.Join(userData, "preferences.json")))
	loadErr := preferenceService.Load(context.Background())
	// Wallpaper media lives beside the preferences. The runtime holds the
	// loaded global reference, serves the rendering core, and sweeps crash
	// leftovers; the manager is the per-window render state the main window
	// binds below. A failed load returns before anything uses the defaults.
	wallpaperRT, wallpaperManager = startWallpaper(loadErr, userData, preferenceService,
		mygo.RunOnMain, invalidate)
	if loadErr != nil {
		return loadErr
	}
	// Animated Wallpapers hold while the system sleeps or locks and resume on
	// wake or unlock, like the window hiding and focusing rules.
	watchWallpaperPower(wallpaperManager)

	preferencesState = settings.NewPreferencesState(preferenceService,
		settings.WithPreferencesRedrawRequest(invalidate),
		settings.WithLocaleRequest(func(tag string) { mygo.App.SetLocale(tag) }),
		settings.WithIconArtwork(appIconPNG),
		// The Vault state is built later; resolve it when the row renders so
		// Profiles saved or deleted afterwards appear without a restart.
		settings.WithProxyProfiles(func() []settings.ProxyProfileChoice {
			if vaultState == nil {
				return nil
			}
			profiles := vaultState.ProxyProfiles()
			choices := make([]settings.ProxyProfileChoice, 0, len(profiles))
			for _, profile := range profiles {
				choices = append(choices, settings.ProxyProfileChoice{
					ID:    profile.ID,
					Label: profile.Label,
				})
			}
			return choices
		}))

	// File associations and the default opener live in the same preferences
	// document. The launch adapter is the only platform-aware piece. The
	// internal editor and the external-edit observer are wired after the
	// service is built because the editor writes through it.
	fileOpenService = appfileopen.New(preferenceService, adapterslaunch.New())
	editorState = editorui.NewState(fileOpenService,
		editorui.WithRedrawRequest(invalidate))
	fileOpenService.SetEditor(editorState)
	fileOpenService.SetObserver(editorState.Notify)
	// A previous process may have left a materialized remote copy behind. Sweep
	// before the first open so it cannot accumulate across restarts.
	if _, err := fileOpenService.SweepTemp(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "natcatty: editor temp sweep:", err)
	}
	associationsState = settings.NewAssociationsState(preferenceService,
		settings.WithApplicationPicker(chooseOpenApplication),
		settings.WithAssociationsRedrawRequest(invalidate))

	// Imported terminal color schemes live beside the preferences. The
	// preference stores only the scheme ID, so an import is a second document
	// that must load before a Session resolves its colors.
	themeService = appthemes.NewService(
		store.OpenThemes(filepath.Join(userData, "themes.json")),
		appthemes.WithChangeHook(func([]domaintheme.TerminalTheme) {
			invalidate()
			notifySyncLocalChange()
		}))
	_ = themeService.Load(context.Background())
	themePicker := themeFilePicker{locale: func() string { return mygo.App.Locale() }}
	themesState = settings.NewThemesState(themeService,
		settings.WithThemeImportRequest(func() {
			name, data, err := themePicker.Pick()
			if name == "" && err == nil {
				return
			}
			themesState.Import(name, data, err)
			invalidate()
		}),
		settings.WithThemeImported(func(theme domaintheme.TerminalTheme) bool {
			err := preferenceService.Update(func(next *domainpreferences.Settings) {
				next.Appearance.TerminalTheme = theme.ID
				// An imported scheme is a choice the terminal must show, so
				// it stops following the app.
				next.Appearance.FollowAppTerminalTheme = false
			})
			return err == nil
		}),
		settings.WithThemesRedrawRequest(invalidate),
	)

	keybindingService = appkeybindings.NewService(
		store.OpenKeyBindings(filepath.Join(userData, "keybindings.json")),
		appkeybindings.WithGOOS(runtime.GOOS),
		appkeybindings.WithChangeHook(func(appkeybindings.State) {
			invalidate()
			notifySyncLocalChange()
		}))
	if err := keybindingService.Load(context.Background()); err != nil {
		return err
	}
	shortcutsState = settings.NewShortcutsState(keybindingService,
		settings.WithBindingAvailability(catalogBindingAvailable),
		// Conflict detection reads the menu the user actually sees, so a
		// binding never silently shadows a foreign accelerator.
		settings.WithMenuShortcuts(func() []domainkeybindings.MenuShortcut {
			return menuShortcuts(currentMenu)
		}),
		settings.WithShortcutsRedrawRequest(invalidate))
	searchState = settings.NewSearchState()

	database, err := store.Open(context.Background(), filepath.Join(userData, "natcatty.db"))
	if err != nil {
		return err
	}
	defer database.Close()
	pluginStore := adapterplugininstall.Open(userData)
	// Legacy Vault Notes move into the Note plugin's private storage before
	// backup, sync, the Vault service, or plugin activation can observe them.
	// A failure keeps the old tables and leaves the plugin unavailable until a
	// later launch retries.
	legacyNoteMigrationErr := migrateLegacyNotes(
		context.Background(), database, pluginStore)
	reportLegacyNoteMigrationError(legacyNoteMigrationErr)

	// Connection logs and Command History share the Vault database. Only
	// Connection Log retention is configurable; Command History is never
	// pruned automatically. The limit is read live from Settings on every
	// record and prune, so a change applies without rebuilding the service.
	historyService = apphistory.NewService(database,
		apphistory.WithRetention(func() apphistory.Retention {
			current := terminalService.Settings()
			return apphistory.Retention{
				Logs: domainhistory.Retention{
					Count:  current.ConnectionLogRetentionCount,
					MaxAge: time.Duration(current.ConnectionLogRetentionDays) * 24 * time.Hour,
				},
			}
		}),
	)
	// Apply Connection Log retention once at startup so a lowered limit takes
	// effect even before the next record arrives.
	_, _ = historyService.Prune(context.Background())

	// Command History is the only autocomplete source. The local shell history
	// files are imported once into that journal; they are never queried live.
	// Both the History surface and autocomplete read the same per-execution
	// rows, so the two views never fork the records.
	home, _ := os.UserHomeDir()
	shellHistory := histfile.Default(home)
	// The packaged smoke skips the real shell files: its result must not
	// depend on, or copy, the user's history.
	if options.importsShellHistory() {
		importShellHistory(context.Background(), historyService, shellHistory,
			resolveCommandLocalIdentity())
		// The one-time cleanup of rows the capture wrote before the tap's
		// untraceable-edit stop-loss. It belongs with the import: both are
		// journal migrations that run before autocomplete loads its snapshot
		// below, and both are durable no-ops after the first completed
		// attempt. A failure leaves the marker unset so the next startup
		// retries.
		_, _ = historyService.CleanCorruptedRows(context.Background())
	}
	autocompleteService := autocomplete.NewService(
		historyService,
		func() autocomplete.Config {
			current := terminalService.Settings()
			return autocomplete.Config{
				Enabled:        current.AutocompleteEnabled,
				MinChars:       current.AutocompleteMinChars,
				MaxSuggestions: current.AutocompleteMaxSuggestions,
				DebounceMs:     current.AutocompleteDebounceMs,
				Scope:          current.AutocompleteHistoryScope,
			}
		},
		// The catalog annotates rows after ranking, never reorders them. It is
		// looked up through the live locale, so a language switch changes the
		// next annotation without rebuilding the service.
		autocomplete.WithCommandDescriptions(func(command string) string {
			return locales.CommandDescription(locales.In(i18n.Locale()), command)
		}),
		// Snippets are read lazily from the Vault state, which is built later
		// and reloaded after storage opens. At a program input prompt the
		// autocomplete popup offers them beside the journal rows.
		autocomplete.WithSnippets(func() []autocomplete.Snippet {
			if vaultState == nil {
				return nil
			}
			snippets := vaultState.Snippets()
			result := make([]autocomplete.Snippet, 0, len(snippets))
			for _, snippet := range snippets {
				result = append(result, autocomplete.Snippet{
					Label:   snippet.Label,
					Command: snippet.Command,
					Tags:    append([]string(nil), snippet.Tags...),
					Package: snippet.Package,
				})
			}
			return result
		}),
	)
	autocompleteService.Load(context.Background())
	// A Host-Atuin Session captures commands transiently: they feed this
	// Session's suggestions from memory and never reach the journal.
	transientRegistry := newTransientCommands()

	secretBackend := platformsecrets.Store(platformsecrets.System{})
	if options.secrets != nil {
		secretBackend = options.secrets
	}

	// Host credentials live in the field-secret store. It reports OS,
	// passphrase, or session mode; it never falls back to plaintext.
	secretStore, err := store.OpenSecretStore(context.Background(), database, secretBackend)
	if err != nil {
		return err
	}
	defer secretStore.Close()

	// App Lock is a UI gate backed by its own versioned verifier file. It is
	// loaded before the sync engine starts so a locked app never opens a
	// remote on startup.
	appLock = appapplock.NewService(
		fileapplock.Open(filepath.Join(userData, "app-lock-settings.json")),
		appapplock.WithRedrawRequest(invalidate),
	)
	// A malformed file means the fail-safe defaults inside the adapter. An
	// IO failure must not silently disable a security control.
	if err := appLock.Load(context.Background()); err != nil {
		return err
	}

	// The single Atuin account lives beside the Vault. Its token and master
	// key use the dedicated field-secret entity, never the Vault sync payload.
	// One real HTTP factory from the pinned Atuin adapter is shared by the
	// account and sync services, so production reaches the configured server
	// instead of failing every operation as unavailable. The background engine
	// owns scheduling, download/apply, upload, and retry; capture only signals
	// it, and App Lock pauses sync without blocking the local write.
	historySecrets := store.OpenHistorySecrets(secretStore)
	historyAccountService, historySyncService := newHistorySyncServices(
		preferenceService, historySecrets, database, database,
		func() bool { return appLock.Snapshot().Locked },
		historysync.WithSyncApplied(historySyncApplied(historyService, autocompleteService)))
	historySyncService.Start(context.Background())
	defer historySyncService.Stop()
	historySyncService.Subscribe(invalidate)
	historyService.SubscribeLocal(func() { historySyncService.NotifyLocalChange() })
	atuinState = settings.NewAtuinState(historyAccountService,
		settings.WithAtuinRedrawRequest(invalidate),
		settings.WithAtuinConfigurationChanged(historySyncService.NotifyConfigurationChanged),
		settings.WithAtuinSyncStatus(historySyncService.Status),
		settings.WithAtuinSyncNow(func() {
			// A manual run must not block the UI thread. Concurrent triggers
			// coalesce inside the engine, and its status drives the redraw.
			go func() { _, _ = historySyncService.SyncNow(context.Background()) }()
		}))

	// Local backups snapshot the Vault after committed changes. The store keeps
	// its own keychain key, separate from the field-secret key, so a backup can
	// be written even when credential support is in session-only mode.
	backupStore := adapterbackup.Open(
		filepath.Join(userData, "vault-backups"), secretBackend)
	backupService := appbackup.NewService(database, backupStore,
		appbackup.WithRetentionStore(backupStore))
	backupService.Start()
	defer backupService.Stop()
	// One committed Vault write feeds both the local backup queue and the
	// cloud automatic sync debounce. Neither hook may block the write.
	database.SetChangeHook(func() {
		backupService.NotifyVaultChanged()
		if syncService != nil {
			syncService.NotifyLocalChange()
		}
	})

	// Embedded Network Providers keep per-Profile runtime state here. The path
	// is inside the app's user data, never a system Tailscale directory, and is
	// deliberately not part of the SQLite Vault that backup and sync carry.
	networkStateBase := filepath.Join(userData, "network-providers")
	// Profile edits and deletes must retire the live Provider and its idle
	// Connections. The Vault service is built first, so the runtime is bound to
	// the registry and Manager once they exist.
	networkRuntime := &networkProfileRuntime{}
	vaultService := appvault.NewService(
		database,
		appvault.WithSecrets(secretStore),
		appvault.WithKeys(database),
		appvault.WithIdentities(database),
		appvault.WithGroups(database),
		appvault.WithProxyProfiles(database),
		appvault.WithNetworkProfiles(database),
		appvault.WithNetworkProfileStateCleaner(networkStateCleaner{base: networkStateBase}),
		appvault.WithNetworkProfileChanged(networkRuntime.InvalidateProfile),
		appvault.WithKnownHosts(database),
		appvault.WithSnippets(database),
		appvault.WithKeyInspector(sshadapter.KeyParser{}),
		appvault.WithImportStore(database),
		appvault.WithImportFiles(importFileReader{}),
		appvault.WithApplyBarrier(func(ctx context.Context) error {
			_, err := backupService.CreateProtective(ctx)
			return err
		}),
		appvault.WithHistoryReader(historyService),
		// A JSON export carries provider-owned profile records verbatim,
		// including each record's pluginData map. The export never loads a
		// provider or resolves a secret reference.
		appvault.WithDataProfiles(store.NewDataProfiles(database)),
	)

	// Cloud sync: the Vault adapter reads the SQLite records and decrypts field
	// credentials for the encrypted payload; applying a payload re-encrypts them
	// under this device's key. Both GitHub base URLs are injectable so GUI
	// acceptance can point the whole device flow and Gist surface at a local
	// fake server without touching the real network.
	syncConfigStore := adaptersyncstore.OpenConfig(filepath.Join(userData, "cloud-sync.json"))
	syncProfile, _ := syncConfigStore.Load(context.Background())
	deviceID := syncProfile.DeviceID
	if deviceID == "" {
		deviceID = newSyncDeviceID()
	}
	deviceName, _ := os.Hostname()
	version := mygo.App.Version()
	if version == "" {
		version = "dev"
	}
	githubClient := adaptergithub.New(adaptergithub.Options{
		APIBase:  os.Getenv("NATCATTY_GITHUB_API_BASE"),
		AuthBase: syncGitHubAuthBase(),
		ClientID: os.Getenv("NATCATTY_GITHUB_CLIENT_ID"),
	})
	// Google Drive uses an authorization-code grant in the system browser.
	// The NATCATTY_GDRIVE_* overrides point the whole app at the local fake for
	// acceptance runs; production leaves them empty.
	googleClient := adaptergdrive.New(adaptergdrive.OptionsFromEnv())
	// OneDrive uses the same installed-app shape against Microsoft's consumer
	// tenant. NATCATTY_ONEDRIVE_* overrides point the whole app at the local
	// fake for acceptance runs; production leaves them empty.
	oneDriveClient := adapteronedrive.New(adapteronedrive.OptionsFromEnv())
	// WebDAV has no OAuth endpoints: the user supplies the collection URL and
	// a Basic, Digest, or bearer credential. The adapter never disables TLS
	// verification and refuses unsafe redirects.
	webDAVClient := adapterwebdav.New(adapterwebdav.Options{})
	// S3-compatible storage is addressed path-style with SigV4. The signer is
	// in-house; certificates are never skipped, and a wrong-region redirect is
	// reported rather than followed.
	s3Client := adapters3.New(adapters3.Options{})
	// The global SFTP bookmark list is portable, so it is both the transfer
	// service's repository and a cloud-sync document. The wrapper reports only
	// global saves; local-pane bookmarks stay device-local.
	sftpBookmarks := notifyingSFTPBookmarks{
		BookmarkRepository: adaptersftp.NewBookmarks(
			filepath.Join(userData, "sftp-bookmarks.json"),
			filepath.Join(userData, "sftp-local-bookmarks.json"),
		),
		notify: notifySyncLocalChange,
	}
	syncedSettings := adaptersyncedsettings.New(
		preferenceService, terminalService, keybindingService, themeService,
		sftpBookmarks, browserBookmarks,
	)
	syncService = appsync.NewService(
		githubClient,
		adaptersyncvault.New(database, secretStore, adaptersyncvault.WithSettings(syncedSettings)),
		syncConfigStore,
		adaptersyncstore.NewTokenStore(secretBackend),
		appsync.WithDevice(deviceID, deviceName, version),
		appsync.WithRemote(appsync.ProviderGoogleDrive, googleClient),
		appsync.WithRemote(appsync.ProviderOneDrive, oneDriveClient),
		appsync.WithRemote(appsync.ProviderWebDAV, webDAVClient),
		appsync.WithRemote(appsync.ProviderS3, s3Client),
		appsync.WithBrowserOpener(mygo.Shell.OpenExternal),
		appsync.WithRedrawRequest(invalidate),
		// Protective restore points come from the same local backup service
		// the Vault editor already uses, including its retention policy.
		appsync.WithBackups(adaptersyncbackup.New(backupService)),
		// A downloaded cloud copy rewrites the Vault families. Mark the live
		// Vault state stale so its lists refresh on the next frame without a
		// restart. The callback resolves vaultState lazily because the state is
		// built below; it runs on the sync goroutine and only sets the guarded
		// stale flag and requests a redraw.
		appsync.WithAppliedSnapshot(appliedSnapshotRefresh(func() *vaultstate.State {
			return vaultState
		})),
	)
	if err := syncService.Load(context.Background()); err != nil {
		return err
	}
	defer syncService.Stop()
	syncState = settings.NewSyncState(syncService, settings.WithSyncRedrawRequest(invalidate))

	// App Lock was loaded before the sync engine so the startup run could
	// already honor it; the gate and panel state wrap the same service.
	gate = uiapplock.NewGate(appLock, uiapplock.WithRedrawRequest(invalidate))
	settingsState = settings.NewAppLockState(appLock, settings.WithAppLockRedrawRequest(invalidate))

	// The trust prompt is both the Manager's Prompter and the shell's modal.
	// It bridges the dial goroutine, which blocks on the user's decision, and
	// the UI thread.
	trustPrompt := sessionui.NewTrustPrompt(sessionui.WithTrustRedrawRequest(invalidate))
	authPrompt := sessionui.NewAuthPrompt(sessionui.WithAuthPromptRedrawRequest(invalidate))
	// The unencrypted-VNC confirmation is both the transport factory's
	// post-negotiation gate and the shell modal that answers it.
	plaintextPrompt := sessionui.NewVNCPlaintextPrompt(sessionui.WithVNCPlaintextRedrawRequest(invalidate))
	// The grant consent and picker prompts bridge a blocking plugin host-service
	// call and the UI thread. A timeout is a denial; the guest cannot answer.
	grantPrompt := sessionui.NewGrantPrompt(
		sessionui.WithGrantPromptRedrawRequest(invalidate))
	grantPicker := sessionui.NewGrantPicker(
		sessionui.WithGrantPickerRedrawRequest(invalidate),
		sessionui.WithGrantPickerHosts(func() []sessionui.GrantPickerHost {
			hosts, err := vaultService.List(context.Background())
			if err != nil {
				return nil
			}
			out := make([]sessionui.GrantPickerHost, 0, len(hosts))
			for _, host := range hosts {
				detail := host.Hostname
				if host.Username != "" && host.Hostname != "" {
					detail = host.Username + "@" + host.Hostname
				}
				if host.Port > 0 && host.Hostname != "" {
					detail = fmt.Sprintf("%s:%d", detail, host.Port)
				}
				out = append(out, sessionui.GrantPickerHost{
					ID:       string(host.ID),
					Label:    host.Label,
					Detail:   detail,
					Protocol: string(host.Protocol),
					Group:    host.Group,
				})
			}
			return out
		}),
	)

	// A persisted host-key trust decision marks the Vault's Known Host list
	// stale through this pointer, which is declared with the app's other
	// surface states so the sync service above can resolve it lazily.

	// One SSH Connection per Session. The lease seam is what tickets 08 and 09
	// extend into jump chains and a shared pool. Hardware security keys go
	// through the same system OpenSSH agent as ordinary agent identities.
	securityKeys := sshadapter.NewSecurityKeyAgent()
	// One in-process Network Provider per Network Profile, started lazily.
	// The factory dispatches on the Profile's kind: Tailscale Net uses the
	// embedded tsnet adapter and WireGuard Net the in-process wireguard-go
	// netstack device. Neither creates a TUN interface or needs root. A Provider
	// failure is reported as KindProvider and never becomes a direct dial. The
	// state directory lives under this app's user data, isolated per Profile;
	// no system tailscaled state or root access is used.
	networkStatusSink := &networkProviderStatusSink{
		// vaultState is assigned later; resolve it when a status arrives.
		vault:   func() networkStatusPoster { return vaultState },
		history: historyService,
	}
	networkProviderFactory := &networkProviderFactory{
		vault:            vaultService,
		stateBase:        networkStateBase,
		observe:          networkStatusSink.Observe,
		observeWireGuard: networkStatusSink.ObserveWireGuard,
	}
	networkProviders := appconnection.NewNetworkProviderRegistry(networkProviderFactory)
	// The Vault's interactive-login actions drive the same registry without a
	// Host dial. Starting here keeps the Auth URL flow independent of any one
	// connection attempt; cancel/retry act on this profile's node only.
	networkProviderControl := &networkProviderController{
		vault:    vaultService,
		registry: networkProviders,
	}
	// Registry shutdown rides on connections.CloseAll.
	connections := appconnection.NewManager(
		sshadapter.NewDialer(sshadapter.WithSecurityKeyAgent(securityKeys)),
		vaultPasswords{vault: vaultService},
		database,
		appconnection.WithNetworkProviders(networkProviders),
		appconnection.WithPrompter(trustPrompt),
		appconnection.WithKnownHostsChanged(func() {
			if vaultState != nil {
				vaultState.InvalidateKnownHosts()
			}
		}),
		appconnection.WithAuthSource(vaultAuthSource{
			vault:    vaultService,
			defaults: newSSHDefaultKeys(),
		}),
		appconnection.WithAuthPrompter(authPrompt),
		appconnection.WithAuthMethodCache(
			appconnection.NewAuthMethodCache(appconnection.MaxAuthMethodCacheEntries)),
	)
	networkRuntime.providers = networkProviders
	networkRuntime.connections = connections
	// A Provider that stops, fails, or loses authorization makes every parked
	// transport for its Profile unusable. Drop those idle Connections now; an
	// active lease keeps its transport and fails typed on its next I/O.
	networkStatusSink.onPhase = networkRuntime.PhaseChanged

	// The Vault starts from the database. A read failure leaves the surface
	// empty and shows the localized internal-error message rather than
	// preventing the app from starting.
	routes := vaultRoutes{vault: vaultService, preferences: preferenceService,
		terminalSettings: terminalService}

	// SFTP reuses the Vault's routes and the same connection manager as a
	// terminal Session. The local pane and the global bookmark file belong to
	// the same service, so both panes share one copy engine. The same opener
	// serves the read-only Host Atuin probe.
	remoteOpener := &sftpRemoteOpener{manager: connections, routes: routes, vault: vaultService,
		terminalSettings: terminalService}
	hostAtuinService := apphostatuin.New(
		apphostatuin.WithRemote(atuinRemoteSource{opener: remoteOpener}),
		apphostatuin.WithDatabase(adapteratuinimport.Reader{}),
		apphostatuin.WithRecorder(atuinHistoryRecorder{
			history: historyService,
			// Newly imported Host rows become suggestions without a restart.
			reload: func() { autocompleteService.Load(context.Background()) },
		}),
	)
	transferService := apptransfer.NewService(
		adaptersftp.NewLocal(),
		remoteOpener,
		apptransfer.WithHosts(sftpHostSource{vault: vaultService}),
		apptransfer.WithBookmarks(sftpBookmarks),
	)
	// The global Transfer queue schedules every pane copy, enforces the
	// per-resource limit, and persists terminal history under the same user
	// data directory. A malformed history starts empty instead of blocking the
	// window; the load error is reported and the damaged file is left in place
	// rather than overwritten with the empty result.
	transferQueue := apptransfer.NewQueue(
		transferService,
		apptransfer.WithQueueRepository(adaptersftp.NewTransferQueue(
			filepath.Join(userData, "sftp-transfer-queue.json"),
		)),
	)
	if err := transferQueue.Start(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "natcatty: transfer history:", err)
	}
	transferOptions := []transferstate.Option{
		transferstate.WithQueue(transferQueue),
		transferstate.WithRedrawRequest(invalidate),
		transferstate.WithKeybindings(keybindingService),
		// The SFTP surface reads the live settings, so a toggled auto-sync,
		// follow-cwd, or compressed upload applies without reopening the pane.
		transferstate.WithPreferences(func() domainpreferences.SFTPEditor {
			return preferenceService.Settings().SFTPEditor
		}),
		transferstate.WithFocusedSession(func() model.SessionID {
			focused, _ := shellState.FocusedSessionID()
			return focused
		}),
		// Opening a file resolves its association at call time, so a Settings
		// change applies without reopening the pane.
		transferstate.WithFileOpener(fileOpenService.Open),
		// An external application's edit is watched through its pane's Tab, so
		// closing the Tab releases the session and its materialized copy.
		transferstate.WithFileSessionCloser(fileOpenService.Close),
	}
	transferState = transferstate.NewState(transferService, transferOptions...)
	// A Session Tab's SFTP panel browses its Host on a state of its own, so
	// the SFTP Tab's two panes keep what the user chose there.
	filesState = transferstate.NewState(transferService, transferOptions...)

	// Port Forwarding Rules reuse the same Vault routes and connection pool as
	// a Session. Runtime state is owned by this manager and never persisted.
	forwardingManager := appforwarding.NewManager(database, forwardingConnector{
		vault:       vaultService,
		routes:      routes,
		connections: connections,
	})
	forwardingState := uiforwarding.NewState(
		forwardingManager,
		vaultService,
		uiforwarding.WithRedrawRequest(invalidate),
	)

	// Monitoring samples Hosts through the same Connection Manager and route
	// source as a Session, so a Host's key must be trusted before its first
	// metric command. Started panels keep sampling in the background across
	// navigation until the user stops them or App Lock engages; the service
	// owns every sampler goroutine.
	monitorService := appmonitor.NewService(monitorConnector{
		routes:      routes,
		connections: connections,
	})
	monitorState := uimonitoring.NewState(
		monitorService,
		vaultService,
		preferenceService,
		func(host domainvault.Host) error {
			if shellState == nil {
				return errors.New("monitoring: the shell is not ready")
			}
			return shellState.OpenHost(host)
		},
		uimonitoring.WithRedrawRequest(invalidate),
	)
	unsubMonitorLock := appLock.OnLock(monitorState.StopAll)

	// The side panel's System tool samples and acts on the focused Session's
	// Host (or this computer for a local Session) through the same Connection
	// Manager and route source as a Session. Every exec and every confirmed
	// kill or systemctl call opens a trusted channel lease, so a Host's key
	// must be accepted before any system command runs.
	//
	// The System panel coordinator owns the host-owned Extensions tab of the
	// side tool. Its snapshot service is a separate sampler over the same
	// fixed collector templates, so opening a plugin section never disturbs a
	// built-in tab's lease.
	panelSnapshotService := appsysmanager.NewService(sysmanagerConnector{
		routes:      routes,
		connections: connections,
	})
	systemPanel := appplugin.NewSystemPanel(appplugin.PanelDeps{
		Source: systemPanelSnapshotSource{
			service: panelSnapshotService,
			host: func(ctx context.Context, id string) (domainvault.Host, error) {
				return vaultService.Get(ctx, model.HostID(id))
			},
		},
		// Snapshot sections follow the same configured collector cadence as
		// the built-in System tabs. Reading the preferences on every call
		// makes an interval change take effect without restarting the panel.
		Cadence: func(collector domainplugin.PanelCollector) time.Duration {
			seconds := preferenceService.Settings().SysManager.Interval(
				domainpreferences.SysManagerTab(collector))
			return time.Duration(seconds) * time.Second
		},
	})
	// The side panel's System tool samples the Session's own Host, so it has
	// a sampler apart from the plugin panel snapshot service, which keeps its
	// own leases.
	sideSystemService := appsysmanager.NewService(sysmanagerConnector{
		routes:      routes,
		connections: connections,
	})
	sideSystemState := uisysmanager.NewState(
		sideSystemService,
		withThisComputer{vaultService},
		preferenceService,
		uisysmanager.WithRedrawRequest(invalidate),
		uisysmanager.WithExtensions(systemPanel),
		// tmux attach opens a terminal Tab against the same Host and sends
		// the attach command once the Session is connected.
		uisysmanager.WithTerminalOpener(func(host domainvault.Host, command string) error {
			if shellState == nil {
				return errors.New("sysmanager: the shell is not ready")
			}
			preview := appsession.TransformCompose(command, appsession.ComposeOptions{})
			return shellState.OpenHostWithStartup(host, state.StartupInput{Chunks: preview.Chunks})
		}),
	)

	vaultState = vaultstate.NewState(
		vaultService,
		// Removing a Host also removes its memory-only Wallpaper override and
		// releases the media it referenced.
		vaultstate.WithHostDeleted(func(id model.HostID) {
			if wallpaperRT != nil {
				wallpaperRT.RemoveHost(id)
			}
		}),
		vaultstate.WithSecrets(vaultService),
		vaultstate.WithKeys(vaultService),
		vaultstate.WithIdentities(vaultService),
		vaultstate.WithGroups(vaultService),
		vaultstate.WithProxyProfiles(vaultService),
		vaultstate.WithNetworkProfiles(vaultService),
		vaultstate.WithNetworkProviderActions(networkProviderControl),
		vaultstate.WithNetworkProfileRuntimeUsage(func(profileID string) bool {
			// Neither the Session service nor the Connection Manager exists when
			// the Vault state is built; both are resolved at call time.
			var live liveSessionLister
			if sessions != nil {
				live = sessions
			}
			return networkProfileRuntimeInUse(context.Background(), profileID,
				live, routes, connections)
		}),
		vaultstate.WithKnownHosts(vaultService),
		vaultstate.WithHostCredentials(vaultService),
		vaultstate.WithSnippets(vaultService),
		vaultstate.WithImports(vaultService),
		vaultstate.WithImportPicker(importFilePicker{locale: func() string { return mygo.App.Locale() }}),
		vaultstate.WithWireGuardConfPicker(wireguardConfPicker{locale: func() string { return mygo.App.Locale() }}),
		vaultstate.WithTOTPQRPicker(totpQRPicker{locale: func() string { return mygo.App.Locale() }}),
		vaultstate.WithExports(vaultService),
		vaultstate.WithExportWriter(exportFileWriter{}),
		vaultstate.WithBackups(backupService),
		vaultstate.WithBackupAfterRestore(func() { _ = forwardingState.Reload() }),
		vaultstate.WithSnippetRunner(snippetRunner{
			// The runner resolves both pointers lazily: vaultState is built
			// before the Session service and shell state exist.
			shell:    func() *state.State { return shellState },
			sessions: func() *appsession.Service { return sessions },
		}),
		vaultstate.WithRedrawRequest(invalidate),
		vaultstate.WithConnect(func(host domainvault.Host) {
			if shellState != nil {
				_ = shellState.OpenHost(host)
			}
		}),
		vaultstate.WithConnectionTest(func(ctx context.Context, host domainvault.Host) error {
			return testConnection(ctx, connections, routes, host)
		}),
		vaultstate.WithSecurityKeyProbe(func(ctx context.Context) appconnection.SecurityKeySummary {
			// Listing identities is not a device operation; three seconds is
			// enough for a healthy agent, and a stuck agent must not pin the
			// probe goroutine forever.
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return appconnection.SecurityKeyService{Agent: securityKeys}.Summary(probeCtx)
		}),
	)
	_ = vaultState.Reload()
	// A malformed stored rule is dropped by the repository; a read failure
	// leaves the section empty and shows its localized internal problem.
	_ = forwardingState.Reload()

	terminalLogDefaults := func(label string) appsession.LogOptions {
		current := terminalService.Settings()
		return appsession.LogOptions{
			Directory:  current.LogDirectory,
			Format:     current.LogFormat,
			Timestamps: current.LogTimestamps,
			Label:      label,
		}
	}

	// The onOutput trigger coordinator is constructed after the Session
	// service and the script runtime. The hooks below run only after the app
	// is ready, so the late assignment is safe.
	var outputTriggers *outputTriggerCoordinator
	// One provider registry is shared by the Session factory and the plugin
	// runtime: protocol resolution and claim ownership stay the same set.
	providerRegistry := appsession.NewProviderRegistry()
	sessions = appsession.NewService(newTransportFactory(
		localpty.Factory{}, adapterserial.Factory{},
		newTelnetFactory(adapterstnet.Factory{}, routes, networkProviders, connections), connections, routes,
	).withVNC(newVNCFactory(adaptervnc.Factory{}, routes, networkProviders, connections).
		withVNCPasswords(vaultService).
		withPlaintextWarnings(vaultService).
		withPlaintextPrompt(plaintextPrompt)).withInProcess(
		newMoshFactory(connections, routes, networkProviders),
		adapteret.InProcessFactory{
			Manager:  connections,
			Routes:   routes,
			Sessions: adapteret.SecretSessionStore{Secrets: secretStore},
		},
	).withPreferences(preferenceService).withTerminalSettings(terminalService).
		withProviders(providerRegistry).
		withDistroSink(func(id model.HostID, distro string) {
			if vaultState == nil {
				return
			}
			if err := vaultService.SetHostDistro(context.Background(), id, distro); err == nil {
				vaultState.InvalidateLists()
			}
		}),
		// Every transport activation is a connect for automation purposes. The
		// coordinator is built after this service, so the hook tolerates the
		// brief nil window; no Session opens during construction.
		appsession.WithConnectHook(func(event appsession.ConnectEvent) {
			if scriptTriggers == nil {
				return
			}
			scriptTriggers.Observe(scriptConnectEvent{
				SessionID:       string(event.SessionID),
				HostID:          string(event.HostID),
				Status:          appsession.StatusRunning,
				Connection:      appsession.ConnectionStatusActive,
				ManualReconnect: event.ManualReconnect,
			})
		}),
		// Automatic logging starts with the Session, as the original's
		// configured log did. An empty directory keeps it off.
		appsession.WithAutoLogging(func(spec appsession.StartSpec) *appsession.LogOptions {
			current := terminalService.Settings()
			if !current.LoggingEnabled || current.LogDirectory == "" {
				return nil
			}
			label := spec.Label
			if label == "" {
				label = string(spec.Kind)
			}
			options := terminalLogDefaults(label)
			return &options
		}),
		appsession.WithClipboardPolicy(func() domainterminal.ClipboardAccess {
			return terminalService.Settings().OSC52
		}),
		// The session-scoped shell hook raises POSIX local and SSH Sessions to
		// Tier 1. It contains no binary, reads the user's startup files without
		// editing them, and is skipped when the setting is off or the transport
		// owns shell startup.
		// The custom shell is resolved before the capture hook plans, so a
		// restored, split, or retried local Session starts the configured
		// shell too. The Tab action still passes its own resolver through
		// state.WithLocalShell for the visible missing-path warning.
		appsession.WithLocalShell(func() []string {
			command, _ := preferenceService.Settings().Appearance.LocalShell.Command(appsession.LocalShellExists)
			return command
		}),
		appsession.WithCaptureHook(shellhook.NewPlanner(
			shellhook.WithEnabled(func() bool {
				return terminalService.Settings().HistoryCaptureHookEnabled
			}),
		)),
		// A Host that already runs Atuin is detected before the terminal
		// opens. Its history is imported read-only and the Netcatty hook is
		// skipped for that Session. The tap still captures typed commands as
		// transient suggestions that are never journaled or synced.
		appsession.WithHostAtuin(atuinHostPolicy{service: hostAtuinService}),
		// A new Session inherits the encoding remembered for its Host, or the
		// global default. The terminal surface applies live changes and
		// persists them through the same Settings service.
		appsession.WithEncodingResolver(func(spec appsession.StartSpec) domainterminal.Encoding {
			return terminalService.EncodingFor(spec.EncodingScope)
		}),
		// The legacy charset tables are an adapter; the Session service sees
		// only its Codec port.
		appsession.WithCodecFactory(func(encoding domainterminal.Encoding) appsession.Codec {
			return textcodec.New(encoding)
		}),
		// Typed input that passed a Session's tap fans out to the selected
		// broadcast targets. shellState is assigned after this service; the
		// closure reads it only when input arrives.
		appsession.WithInputHook(func(id model.SessionID, data []byte) {
			if shellState != nil {
				// State ignores a source outside the main window and only
				// delivers to main-window recipients, so detached windows
				// need no window-focus special case here.
				shellState.NoteSessionInput(id, data)
			}
			// Local keystrokes are remembered so their echo is not mistaken
			// for server output by an onOutput trigger.
			if outputTriggers != nil {
				outputTriggers.NoteInput(string(id), data)
			}
		}),
		// Every Session's decoded output feeds the onOutput trigger scanner.
		appsession.WithOutputHook(func(id model.SessionID, data []byte) {
			if outputTriggers != nil {
				outputTriggers.ObserveOutput(string(id), data)
			}
		}),
		// Every connect attempt, successful or failed, becomes one connection
		// log row. Failures record the error so the Logs surface can explain
		// them; local attempts keep an empty Host identity.
		appsession.WithConnectionHook(func(event appsession.ConnectionEvent) {
			// A successful open is the Vault's Recently Connected fact. It is
			// device-local telemetry, so the list is only invalidated here; the
			// UI thread reloads it before the next frame. This covers every
			// connect path, including the palette and a restored Workspace,
			// which never pass through the Vault's own button.
			if event.Err == nil && !event.UnsavedHost && event.HostID != "" && vaultState != nil {
				if err := vaultService.MarkConnected(context.Background(), event.HostID); err == nil {
					vaultState.InvalidateLists()
				}
			}
			if historyService == nil {
				return
			}
			_ = historyService.RecordConnection(context.Background(),
				connectionLogFromEvent(event))
		}),
		// A command reaches history only when it finishes or its Session ends.
		// RecordEntry updates autocomplete's aggregation and forwards the same
		// per-execution row to the shared history journal, so one event is
		// persisted exactly once and autocomplete reads the same row. A
		// transient Host-Atuin capture stays in memory for suggestions only.
		appsession.WithCommandCompletionHook(
			commandCompletionHook(autocompleteService, resolveCommandLocalIdentity(),
				transientRegistry)),
		// A BEL marks the Session active, matching the original's tab badge.
		// The notification mode is applied separately by the notification hook.
		// A terminal BEL in the Quake workspace has no shell Tab to mark, so the
		// router also hands it to the Quake strip.
		appsession.WithBellHook(func(id model.SessionID) {
			bellRouter{shell: shellState, quake: quakeState}.terminal(id)
		}),
		appsession.WithHighlightPolicy(func() (bool, []domainterminal.KeywordHighlightRule) {
			current := terminalService.Settings()
			return current.KeywordHighlightEnabled, current.KeywordHighlightRules
		}),
		// The app applies the notification mode and window focus before
		// showing an OS notification.
		appsession.WithNotificationHook(func(id model.SessionID, notification appsession.TerminalNotification) {
			// A development profile never reaches the system notification
			// center; OSC 9/777/99 is a real desktop side effect.
			if options.suppressesDesktopIntegration() {
				return
			}
			mode := terminalService.Settings().OSCNotifications
			deliverProgramNotification(mode, notification, func() bool {
				if mainWindow == nil || mainWindow.IsDestroyed() {
					return false
				}
				return mainWindow.IsVisible() && mainWindow.IsFocused()
			}, func() {
				// A Quake Session's OSC notification must land on the Panel,
				// exactly as a tray or desktop-notification click does.
				if desktopCtl != nil {
					desktopCtl.FocusSession(id)
					return
				}
				if windows != nil {
					windows.FocusMain()
				}
			})
		}),
	)
	// The external MCP listener publishes an authenticated loopback pointer so
	// the natcatty-mcp stdio process can reach the same application services.
	// Every request is forced into the synthetic external scope, constrained by
	// the session allowlist, and evaluated against the discovery-backed
	// permission mode before any read runs or any action starts. A bind or
	// discovery failure is reported without blocking startup.
	mcpBridge := newMCPReadBridge(vaultService, forwardingManager, sessions, transferService)
	// Script runs execute in a supervised worker process re-executing this
	// executable; the app performs every Session write the worker asks for.
	// nct.dialog is a modal in the native shell, bridged to the blocking host
	// call the same way the host-key prompt is.
	scriptDialogHost := sessionui.NewScriptDialogHost(
		sessionui.WithScriptDialogRedrawRequest(invalidate),
		sessionui.WithScriptDialogWindow(func() bool {
			return mainWindow != nil && !mainWindow.IsDestroyed()
		}),
	)
	scriptRuntime := nctruntime.New(nctruntime.Options{
		Host: newScriptScreenHost(sessions, scriptDialogHost),
	})
	mcpBridge.SetScriptRuntime(scriptRuntime)
	mcpMode := newMCPModeState(externalMCPDiscoveryPath(userData))
	// onConnect triggers resolve the Vault sequence when a Session reaches
	// connected and run it through the same Session FIFO. They read the stored
	// MCP permission mode, so an observer-mode connection does not get direct
	// user auto behavior.
	scriptTriggers = newOnConnectTriggers(scriptRuntime, vaultService, mcpMode.Get,
		onConnectOptions{})
	// onOutput triggers scan Session output in the app process and launch
	// matching scripts through the same Session FIFO as manual runs. They use
	// the stored MCP permission mode, so observer mode also blocks automated
	// writes.
	outputTriggers = newOutputTriggerCoordinator(context.Background(), sessions,
		vaultService, scriptRuntime, mcpMode.Get, realOutputTriggerClock{})
	// The live-Session scope mirrors the original useExternalMcpSessionSync:
	// every Session the shell has open is shared while the External MCP
	// sharing switch is on. The launch-time NETCATTY_MCP_SESSION_IDS value, when
	// present, narrows that set instead of replacing it.
	mcpLive := newMCPLiveSessions(sessions, userData, invalidate)
	allowlist, allowlistSet := mcpSessionAllowlist()
	mcpPolicy := appmcp.NewService(appmcp.Config{
		ForcedChatSessionID: mcprpc.ExternalScope,
		Allowlist:           allowlist,
		AllowlistSet:        allowlistSet,
		Sessions:            mcpLive,
		Mode:                mcpMode.Get,
		Redraw:              invalidate,
	})
	mcpHandler := newMCPPolicyHandler(mcpBridge, mcpPolicy, sessions, sessions, nil)
	mcpSettingsState := settings.NewMCPState(&mcpSettingsController{
		policy: mcpPolicy, mode: mcpMode, sessions: mcpLive,
		preferences: preferenceService,
	})
	// The listeners follow the External MCP master switch: they stay closed
	// until the preferences enable them, and the change hook below starts or
	// stops them without a restart. A dev or smoke profile never opens them.
	if !options.isolated() {
		logMCP := func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
		externalMCPRuntime = newExternalMCPEndpoints(context.Background(), mcpBridge,
			mcpHandler, mcpMode, externalMCPDiscoveryPath(userData), logMCP)
		// The Streamable HTTP endpoint reuses the loopback transport's bearer
		// token and the same policy handler. It is a second opt-in beneath the
		// master switch.
		externalMCPRuntime.SetHTTP(newExternalMCPHTTP(mcpHandler,
			externalMCPRuntime.Token, logMCP))
	}
	// The Workspace restores Tabs, splits, and working directories at startup
	// and persists them after every structural change. Output is never stored.
	workspaceService := appworkspace.NewService(database.Workspace())
	logsState = logsui.NewState(historyService, terminalActionsFunc(func(
		sessionID model.SessionID, hostID model.HostID) error {
		if shellState == nil {
			return state.ErrNoSessions
		}
		err := shellState.OpenHistoryTarget(sessionID, hostID)
		if errors.Is(err, state.ErrHostUnavailable) {
			return logsui.ErrHostMissing
		}
		return err
	}), logsui.WithRefreshRequest(invalidate),
		logsui.WithMutationHook(func() {
			// Autocomplete aggregates the same journal; a deleted, pruned, or
			// cleared row must stop being suggested without a restart. The
			// reload replaces the service's view; open popups cache their own
			// rows, so they are invalidated to recompute on the next frame.
			autocompleteService.Load(context.Background())
			if shellState != nil {
				shellState.InvalidateSuggestions()
			}
		}),
		logsui.WithAccountPanel(func() {
			// The account panel is part of the Logs settings area. Selecting
			// the area before opening makes the entry point go straight to it
			// whether Settings is new or already open on another page.
			searchState.SetArea(settings.AreaLogs)
			invalidate()
			if windows != nil {
				windows.OpenSettings()
			}
		}),
		// Insert is always an explicit row action. It writes the command to
		// the focused Session's line editor without submitting it. The
		// surface refuses a multi-line command when the shell did not enable
		// bracketed paste, rather than typing newlines that would run it.
		logsui.WithCommandActions(commandActionsFunc(func(command string) error {
			if shellState == nil {
				return logsui.ErrNoActiveSession
			}
			err := shellState.InsertIntoFocused(command)
			if errors.Is(err, sessionui.ErrInsertUnsafe) {
				return logsui.ErrInsertUnsafe
			}
			if err != nil {
				return logsui.ErrNoActiveSession
			}
			return nil
		})))
	// The Quick Switcher and command palette read live Vault and Tab state.
	// Their closures resolve the shell and registry lazily, as both are
	// assigned below, and the records rerun on every frame.
	paletteSource := &palette{
		vault:    vaultState,
		shell:    func() *state.State { return shellState },
		registry: func() *command.Registry { return registry },
		bindings: keybindingService,
	}
	overlayState := uisearch.New(
		uisearch.WithSource(paletteSource.records),
		uisearch.WithOpen(paletteSource.open),
		uisearch.WithSection(searchSection),
	)
	// The serial dialog enumerates with the same adapter that opens the port, so
	// the names it offers are the names the transport accepts. The opener
	// closure resolves the shell lazily, as the dialog is built just before it.
	serialDialog := serialui.NewState(
		adapterserial.Factory{}.ListPorts,
		func(cfg domainserial.Config) error {
			return shellState.OpenSerial(cfg)
		},
		serialui.WithRedraw(invalidate),
		serialui.WithSecretStore(serialSecrets{store: secretStore}),
	)
	// The side panel's Scripts, History, Theme, and Notes read the states of
	// the pages they mirror; each keeps its own search.
	vaultSide := vaultui.NewSidePanels(vaultState, func(page vaultsection.Section) {
		if shellState != nil {
			shellState.ShowVaultSection(page)
		}
	})
	historyPanel := logsui.NewHistoryPanel(logsState, func(command string, run bool) bool {
		return shellState != nil && shellState.SendToFocused(command, run)
	})
	themePanel := settings.NewThemePanel(themesState, preferenceService)
	// newSessionSurface builds the one MyGo terminal surface every Session
	// uses. The main shell and the Quake workspace share it, so Command
	// History, cwd, notifications, theme, font, cursor, and terminal behavior
	// are identical in both windows.
	newSessionSurface := func(s *appsession.Session) (*sessionui.Surface, error) {
		// Transient commands end with their Session. Watch is idempotent
		// because this factory may run more than once for one Session.
		transientRegistry.Watch(s.ID(), s.Done())
		options := []sessionui.Option{
			sessionui.WithLogDefaults(func() appsession.LogOptions {
				return terminalLogDefaults(s.Label())
			}),
			// The log path is a local file the app already owns; the
			// platform launcher opens it with the associated application.
			sessionui.WithLogOpener(func(path string) {
				_ = adapterslaunch.New().OpenSystem(context.Background(), path)
			}),
			sessionui.WithRedraw(invalidate),
			// The Session menu's Host Wallpaper item edits the memory-only
			// override; the controller resolves the Session's own Host.
			sessionui.WithWallpaper(wallpaperRT),
			sessionui.WithPastePolicy(terminalService.PasteConfirmation),
			// Copy on select is read while a Pane renders, so turning it on
			// applies to open Sessions without reopening them.
			sessionui.WithCopyOnSelect(func() bool {
				return terminalService.Settings().CopyOnSelect
			}),
			sessionui.WithHistoryBudget(func() int64 {
				return terminalService.Settings().HistoryBudgetBytes
			}),
			sessionui.WithDropAction(func() domainterminal.DropAction {
				return terminalService.Settings().DropAction
			}),
			sessionui.WithEncodingChange(func(encoding domainterminal.Encoding) {
				_ = terminalService.SetEncodingFor(s.EncodingScope(), encoding)
			}),
			// Suggestions and counters read Settings on each frame, so a
			// Settings change applies to open Sessions without reopening.
			// A Host-Atuin Session adds its transient memory rows, which
			// are suggestible under its own captured scope.
			sessionui.WithSuggestions(func(input, scope, cwd string) []autocomplete.Suggestion {
				return autocompleteService.SuggestionsInWith(input, scope, cwd,
					transientRegistry.Entries(s.ID()))
			},
				func() (bool, bool) {
					current := terminalService.Settings()
					return current.AutocompletePopupMenu, current.AutocompleteGhostText
				}),
			// At a program input prompt the Vault Snippets join the rows;
			// the same transient commands still apply. The shell prompt
			// path above stays history-only.
			sessionui.WithPromptSuggestions(func(input, scope, cwd string, program bool) []autocomplete.Suggestion {
				kind := autocomplete.PromptShell
				if program {
					kind = autocomplete.PromptProgram
				}
				return autocompleteService.SuggestionsAtPrompt(input, scope, cwd, kind,
					transientRegistry.Entries(s.ID()))
			}),
			sessionui.WithAutocompleteDelay(func() int {
				return terminalService.Settings().AutocompleteDebounceMs
			}),
			// The terminal font and its catalog bindings are read when a
			// terminal is created; an Appearance change restyles open
			// terminals through the state setters.
			sessionui.WithTerminalFont(func() terminal.Font {
				appearance := preferenceService.Settings().Appearance
				return terminal.Font{
					Family:   domainpreferences.TerminalFontFamily(appearance.TerminalFontFamily),
					Size:     float32(appearance.TerminalFontSize),
					Features: domainpreferences.TerminalFontFeatures(!appearance.TerminalFontLigaturesOff),
				}
			}),
			sessionui.WithTerminalCursor(func() (domainpreferences.CursorStyle, bool) {
				appearance := preferenceService.Settings().Appearance
				return appearance.TerminalCursorStyle, !appearance.TerminalCursorSteady
			}),
			// Shift+Enter is read on each press, so toggling the Settings
			// preference applies to open terminals without reopening them.
			sessionui.WithShiftEnterNewline(func() bool {
				return !preferenceService.Settings().Appearance.TerminalShiftEnterPlain
			}),
			sessionui.WithTerminalTheme(currentTerminalTheme),
			sessionui.WithTerminalKeybinds(func() []terminal.Keybind {
				return terminalKeybinds(keybindingService)
			}),
			sessionui.WithRawTerminal(func() bool {
				return terminalService.Settings().RawTerminalMode
			}),
			// Reconnect is the original's manual retry: it abandons the
			// current transport and dials again without the policy delay.
			sessionui.WithReconnect(func() { s.ReconnectNow() }, s.CanReconnect),
		}
		// An SSH Session with a saved Host routes its browser through the
		// Host, and a local Session reaches this computer directly. Serial,
		// Telnet, Mosh, and ET Sessions leave the menu item disabled
		// instead of offering a route that cannot exist.
		switch {
		case s.Snapshot().Kind == appsession.KindLocal:
			options = append(options, sessionui.WithBrowser(
				func(onClose func()) (sessionui.BrowserPanel, error) {
					return openSessionBrowser(s, windows, localBrowserConnector{}, invalidate, onClose)
				}))
		case s.Snapshot().Kind == appsession.KindSSH && s.HostID() != "":
			options = append(options, sessionui.WithBrowser(
				func(onClose func()) (sessionui.BrowserPanel, error) {
					return openSessionBrowser(s, windows, browserConnector{
						vault:       vaultService,
						routes:      routes,
						connections: connections,
					}, invalidate, onClose)
				}))
		}
		surface, err := sessionui.New(s, options...)
		if err != nil {
			return nil, err
		}
		// New starts from terminal.DefaultCursorAnimation, so the saved setting
		// has to reach the Surface before its first frame; a later change still
		// arrives through the shell and Quake state setters.
		surface.SetTerminalCursorAnimation(cursorAnimationFrom(
			preferenceService.Settings().Appearance.Motion.TerminalCursor))
		return surface, nil
	}
	// newSurface chooses the surface a Session's kind owns. A VNC Session
	// renders pixels in the viewer; every byte-stream kind keeps the terminal
	// surface and its full chrome.
	newSurface := func(s *appsession.Session) (state.Surface, error) {
		if s.Snapshot().Kind == appsession.KindVNC {
			return vncui.New(s,
				vncui.WithRedraw(invalidate),
				// Fullscreen is resolved at invocation time, so the action
				// targets the host window showing this Pane: the main window
				// or a detached window. The Dropdown Panel uses the embedded
				// toolbar, which omits fullscreen. It is injectable so an
				// offscreen test never drives a real window.
				vncui.WithFullscreen(func() {
					if windows != nil {
						windows.ToggleFocusedFullScreen()
					}
				}),
				// A remote bell reuses the app's Session bell path with the
				// Session ID, so a focused main Pane and a detached window get
				// a visible cue. The same router reaches the Quake workspace,
				// whose Sessions own their own Tab strip. The Session's own
				// bell hook also fires, and both markers are idempotent.
				vncui.WithBell(func() {
					bellRouter{shell: shellState, quake: quakeState}.viewer(s.ID())
				}),
			)
		}
		return newSessionSurface(s)
	}
	// The View registry is shared by the plugin surface (which registers each
	// View Contribution) and the shell (which opens a Pane for one). The
	// surface factory resolves the plugin's live native UI session lazily,
	// because the plugin manager is created after the shell.
	pluginViewRegistry := appview.NewRegistry()
	shellState = state.NewState(
		state.WithLocaleRequest(func(tag string) {
			mygo.App.SetLocale(tag)
		}),
		state.WithSettingsRequest(func() {
			if windows != nil {
				windows.OpenSettings()
			}
		}),
		state.WithBrandMark(func() *ui.Bitmap {
			return brandMarkBitmap(preferenceService.Settings().Appearance.AppIcon)
		}),
		// Opening and closing a Tab changes the shell's structure; ask for the
		// frame that shows the new tab strip or Vault placeholder. Every
		// window redraws so a lock or unlock propagates.
		state.WithRedrawRequest(invalidate),
		// The host-list toggle is registered by the terminal Panes and the
		// Vault list, not at window scope, so text fields keep the chord. The
		// dispatcher resolves the live binding and the user's overrides.
		state.WithHostListChord(func() (ui.Modifiers, ui.Key, bool) {
			return dispatcher.hostListChord()
		}),
		// Tab titles follow the shell-reported OSC 0/2 title according to the
		// live setting, and a Host rename reaches its already-open Tabs.
		state.WithDynamicTabTitleMode(func() domainterminal.DynamicTabTitleMode {
			return terminalService.Settings().DynamicTabTitleMode
		}),
		// A local shell's normal exit closes its Tab by default. The live
		// setting is read on every frame, so turning it on also closes an
		// ended local Tab that a previous keep choice left on screen.
		state.WithLocalAutoCloseOnExit(func() bool {
			return terminalService.Settings().LocalAutoCloseOnExit
		}),
		// The Pane and Tab motion preferences are pulled on every layout
		// event, so a Settings change reaches the main window, Follow and
		// Detach, which all render this one shell state.
		state.WithMotion(func() domainpreferences.Motion {
			return preferenceService.Settings().Appearance.Motion
		}),
		state.WithHostLabel(func(id model.HostID) (string, bool) {
			if vaultState == nil {
				return "", false
			}
			host, ok := vaultState.EffectiveHost(id)
			if !ok {
				return "", false
			}
			return host.Label, true
		}),
		// A local Tab starts the custom shell when one is configured and
		// usable, and warns when the configured path is gone.
		state.WithLocalShell(func() ([]string, bool) {
			return preferenceService.Settings().Appearance.LocalShell.Command(appsession.LocalShellExists)
		}),
		// The Host toolbar resolves contributions at draw time, so an action
		// added, relabeled, or disabled by a plugin activation reaches the open
		// Host Tab without rebuilding it. The surface is assigned after the
		// shell, hence the lazy nil check.
		state.WithHostActions(func(id model.HostID) []state.HostAction {
			if vaultState == nil || pluginSurfaceState == nil {
				return nil
			}
			host, ok := vaultState.EffectiveHost(id)
			if !ok {
				return nil
			}
			contributions := pluginSurfaceState.HostActions(host)
			actions := make([]state.HostAction, 0, len(contributions))
			for _, action := range contributions {
				actions = append(actions, state.HostAction{
					ID: action.ID, Label: action.Label, Icon: action.Icon,
					Enabled: action.Enabled, Run: action.Run,
				})
			}
			return actions
		}),
		state.WithViews(pluginViewRegistry, func(instance *appview.Instance) (state.Surface, error) {
			return newPluginViewSurface(instance,
				func() *appplugin.Manager { return pluginManager },
				pluginViewHost{
					// The environment follows the live accelerator tables, so a
					// plugin view knows every chord the window would claim.
					Environment: pluginViewEnvironment(func() []domainnativeui.Shortcut {
						if windows == nil {
							return nil
						}
						return windows.HostShortcuts()
					}),
					// A host shortcut routed to the view runs the same action
					// the window accelerator would.
					RunCommand: func(command string) {
						if windows != nil {
							windows.RunHostShortcut(command)
						}
					},
					Poll: pluginViewPoll(func() *appplugin.Manager { return pluginManager }, instance.ViewID()),
					// One UISession serves every View of a plugin (ticket 11).
					// The session may only reset when this was the plugin's last
					// live instance, so closing one multi-instance View cannot
					// tear down another's tree.
					ResetOnClose: func() bool {
						return !anotherInstanceOfSamePluginLive(pluginViewRegistry, instance)
					},
					// Standalone webview Views and embedded nodes live in the
					// main window's native surface. A nil window keeps them
					// unavailable during headless startup.
					Window: func() any {
						if windows == nil {
							return nil
						}
						return windows.Main()
					},
				},
				invalidate)
		}),
		state.WithSessions(sessions, newSurface),
		// A serial Session's saved profile and a Telnet Host's Vault login
		// become the console's expect engine. The password is read from the
		// encrypted field-secret store on the open goroutine and never enters
		// a workspace descriptor.
		state.WithSerialAutoLogin(func(ctx context.Context, cfg domainserial.Config) *autologin.Options {
			return serialAutoLoginOptions(ctx, serialSecrets{store: secretStore}, cfg)
		}),
		state.WithTelnetAutoLogin(func(ctx context.Context, host domainvault.Host, password string) *autologin.Options {
			return telnetAutoLoginOptions(ctx, vaultService, host, password)
		}),
		state.WithVault(vaultui.View(vaultState, vaultui.WithForwarding(forwardingState),
			// The Hosts page's view and sort switches are this device's
			// layout; the preference service persists them.
			vaultui.WithLayout(
				func() domainpreferences.Layout { return preferenceService.Settings().Layout },
				func(change func(*domainpreferences.Layout)) {
					_ = preferenceService.Update(func(next *domainpreferences.Settings) {
						change(&next.Layout)
					})
				},
			),
			// Dual-pane SFTP and the Host browser open from a Host card. Both
			// actions resolve against the live state, so they are wired lazily.
			vaultui.WithOpenSFTP(func(host domainvault.Host) {
				if transferState != nil {
					transferState.OpenRemote(transferstate.Left, host.ID, host.Label)
				}
				if shellState != nil {
					shellState.ShowSFTP()
				}
			}, func() bool {
				return preferenceService.Settings().Layout.ShowSFTPTab
			}),
			vaultui.WithOpenBrowser(func(host domainvault.Host) {
				if shellState != nil {
					_ = shellState.OpenHostBrowser(host)
				}
			}),
			// Plugin Host actions and children are resolved per Host at draw
			// time, so a label or enable-state change needs no page rebuild. The
			// surface stays nil until it is created below.
			vaultui.WithHostActions(func(host domainvault.Host) []vaultui.HostContribution {
				if pluginSurfaceState == nil {
					return nil
				}
				return pluginSurfaceState.HostActions(host)
			}),
			vaultui.WithHostItems(func(host domainvault.Host) []vaultui.HostContribution {
				if pluginSurfaceState == nil {
					return nil
				}
				return pluginSurfaceState.HostItems(host)
			}),
			vaultui.WithSection(func() vaultsection.Section {
				if shellState == nil {
					return vaultsection.Hosts
				}
				return shellState.VaultSection()
			}),
			// The Host and Host Group editors are side panels; their drawer
			// follows the same motion switches and speed as the terminal's
			// Panes.
			vaultui.WithMotion(func() domainpreferences.Motion {
				return preferenceService.Settings().Appearance.Motion
			}),
			// The host list registers the toggle on its own focus subtree, so
			// the search field above it keeps the chord for typing. Showing
			// the Vault through the chord also asks the list for the keyboard,
			// which makes the same chord hide it again without a click.
			vaultui.WithHostListToggle(
				func() (ui.Modifiers, ui.Key, bool) { return dispatcher.hostListChord() },
				func() bool {
					if shellState == nil {
						return false
					}
					return shellState.ToggleHostList()
				},
				func() bool {
					if shellState == nil {
						return false
					}
					return shellState.ConsumeHostListFocus()
				},
			),
			vaultui.WithLocalTerminal(func() {
				if shellState != nil {
					_ = shellState.NewTab()
				}
			}),
			vaultui.WithSerial(func() {
				if shellState != nil {
					shellState.RequestSerial()
				}
			}))),
		state.WithMonitor(uimonitoring.View(monitorState),
			monitorState.Activate, monitorState.RunningCount),
		state.WithLogs(logsui.View(logsState)),
		state.WithSFTP(transferui.View(transferState)),
		state.WithSFTPTabShown(func() bool {
			return preferenceService.Settings().Layout.ShowSFTPTab
		}),
		state.WithAutoOpenSidePanel(func() bool {
			return preferenceService.Settings().SFTPEditor.AutoOpenSidebar
		}),
		// Quick Connect's jump chain may borrow any saved SSH Host's endpoint
		// and credentials. The resolver reads the Vault on every frame, so a
		// Host created or removed while the dialog is open shows correctly.
		state.WithQuickConnectJumpHosts(func() []domainvault.Host {
			if vaultState == nil {
				return nil
			}
			return vaultState.EffectiveItems()
		}),
		state.WithFilesPanel(state.FilesPanel{
			View: func(width float32) func(*ui.Context) { return transferui.SidePanel(filesState, width) },
			ShowRemote: func(target state.FilesTarget) {
				filesState.ShowTarget(transferstate.Left, apptransfer.RemoteTarget{
					HostID:   target.HostID,
					Label:    target.Label,
					Hostname: target.Hostname,
					Port:     target.Port,
					Username: target.Username,
					Password: target.Password,
					Jumps:    remoteJumps(target.Jumps),
				})
			},
			ShowLocal: func() { filesState.ShowLocal(transferstate.Left) },
			Dock: func() state.PanelDock {
				return state.PanelDock(preferenceService.Settings().Layout.SidePanelDock)
			},
			SetDock: func(dock state.PanelDock) {
				_ = preferenceService.Update(func(next *domainpreferences.Settings) {
					next.Layout.SidePanelDock = domainpreferences.SidePanelDock(dock)
				})
			},
		}),
		// The side panel's other tools, in the original's order.
		state.WithSideTools(
			state.SideTool{ID: state.SideScripts, View: func(state.SideTarget, float32) func(*ui.Context) {
				return vaultSide.Scripts()
			}},
			state.SideTool{ID: state.SideHistory, View: func(target state.SideTarget, _ float32) func(*ui.Context) {
				return historyPanel.View(target.Host)
			}},
			state.SideTool{ID: state.SideTheme, View: func(state.SideTarget, float32) func(*ui.Context) {
				return themePanel.View()
			}},
			state.SideTool{ID: state.SideSystem,
				View: func(target state.SideTarget, _ float32) func(*ui.Context) {
					// A local Session's panel samples this computer.
					host := string(target.Host)
					if host == "" {
						host = thisComputerID
					}
					sideSystemState.ShowHost(host)
					return uisysmanager.SideView(sideSystemState)
				},
				Hide: sideSystemState.Hide},
		),
		state.WithEditor(editorui.View(editorState)),
		state.WithSearch(overlayState),
		state.WithSerialDialog(serialui.View(serialDialog), serialDialog.Show),
		state.WithTrustPrompt(trustPrompt),
		state.WithAuthPrompt(authPrompt),
		state.WithVNCPlaintextPrompt(plaintextPrompt),
		state.WithScriptDialog(scriptDialogHost),
		state.WithGrantPrompt(grantPrompt),
		state.WithGrantPicker(grantPicker),
		// The shell clears a stale ET pair when no live Session owns it: a
		// restored Pane a legacy server refuses to reattach, or one closed
		// while its Open never produced a Session.
		state.WithETResumeStore(adapteret.SecretSessionStore{Secrets: secretStore}),
		state.WithWorkspace(workspaceService, func(ctx context.Context, id model.HostID) (domainvault.Host, bool) {
			host, err := vaultService.Get(ctx, id)
			if err != nil {
				return domainvault.Host{}, false
			}
			return host, true
		}),
		// Detached Tabs get a real window; moving one back closes that window.
		state.WithDetachHandler(func(id model.TabID) {
			if windows != nil {
				windows.OpenDetached(id)
			}
		}),
		state.WithDetachReattachHandler(func(id model.TabID) {
			if windows != nil {
				windows.ReattachClose(id)
			}
		}),
		state.WithDetachedCloseRequest(func(id model.TabID) {
			if windows != nil {
				windows.RequestDetachedClose(id)
			}
		}),
	)
	// The write executor is attached after the shell exists because host_open
	// can open a new Tab; the closure resolves the shell lazily so MCP calls
	// arriving at any point after startup still work.
	mcpWrites := newMCPWriteExecutor(
		mcpPolicy, sessions, vaultService, forwardingManager, transferService,
		func(ctx context.Context, host domainvault.Host) (model.SessionID, error) {
			if shellState == nil {
				return "", errors.New("external MCP: the shell is not available")
			}
			return shellState.OpenHostForMCP(ctx, host)
		},
	)
	mcpWrites.SetScriptRuntime(scriptRuntime)
	// An MCP write bypasses the Vault surface, so it releases a deleted Host's
	// Wallpaper override here and marks the listed families stale. A deleted
	// Host must leave the Vault, including its Recently Connected shortcut,
	// on the next frame rather than waiting for an unrelated reload.
	if wallpaperRT != nil {
		mcpWrites.SetHostDeleted(wallpaperRT.RemoveHost)
	}
	mcpWrites.SetVaultChanged(func() {
		if vaultState != nil {
			vaultState.InvalidateLists()
		}
	})
	mcpHandler.attachWrites(mcpWrites)
	registry = newRegistry(shellState, mygo.App.Quit, gate.Lock, vaultState, func() {
		if windows != nil {
			windows.FocusMain()
		}
	})
	// Plugin contributions share the same command registry as built-ins, and
	// their menu and shortcut effects are rebuilt by setMenu below. The manager
	// owns local installation, enable/disable consent, revocation, the
	// append-only audit writer, and development-directory loading. Installed
	// plugins are restored and NATCATTY_PLUGIN_DIR is loaded once the app is
	// ready.
	pluginSurfaceState = newPluginSurface(registry)
	pluginSurfaceState.SetViewRegistry(pluginViewRegistry)
	pluginSurfaceState.SetViewFocus(func(pluginID string) bool {
		if shellState == nil {
			return false
		}
		return shellState.ViewFocused(pluginID)
	})
	// A command invoked while one of the plugin's Views has focus runs against
	// that instance. The guest reads the handle from ui.context and never has to
	// guess which of several workbenches is active.
	pluginSurfaceState.SetFocusedViewAttacher(func(ref appplugin.PluginRef) error {
		if shellState == nil || pluginManager == nil {
			return nil
		}
		handle := shellState.FocusedViewInstance()
		if handle == "" {
			return nil
		}
		owner, ok := shellState.ViewInstanceOwner(handle)
		if !ok || !viewOwnerMatches(owner, ref) {
			return nil
		}
		if !pluginManager.Container().AttachUI(ref, handle) {
			return fmt.Errorf("plugin %s: focused view %s is not attachable", ref.ID, handle)
		}
		return nil
	})
	// The terminal owns its copy, paste, and signal chords. A conditional View
	// binding never claims one at window scope, so the terminal keeps them.
	pluginSurfaceState.SetReservedShortcuts(func(mods ui.Modifiers, key ui.Key) bool {
		reserved := terminalReservedChords(keybindingService.Scheme(),
			keybindingService.State().Overrides)
		return reserved[chordKey{mods: mods, key: key}]
	})
	// A Host action View target already has its Host context: the Host the
	// action ran for. It opens the placement the manifest declared, never a
	// Page slot, which a Host context cannot fill.
	pluginSurfaceState.SetHostViewOpener(func(viewID, contextKey string,
		placement domainplugin.Placement) error {
		return openHostActionView(shellState, viewID, contextKey, placement)
	})
	// The guest command runs on the declaring fiber with the ordinary guest
	// call deadline, so a trapped command cannot hold the click handler
	// forever; DispatchPayload recycles a fiber the call left unusable.
	pluginSurfaceState.SetHostActionDispatcher(
		func(ref appplugin.PluginRef, payload string) error {
			if pluginManager == nil {
				return errors.New("plugin host action: the plugin manager is not available")
			}
			ctx, cancel := context.WithTimeout(context.Background(),
				appplugin.DefaultCallTimeout)
			defer cancel()
			return pluginManager.Container().DispatchPayload(ctx, ref, payload)
		})
	pluginSurfaceState.SetViewOpener(func(viewID string) error {
		if shellState == nil {
			return state.ErrNoViews
		}
		// The menu opens the view where it declares it can live. Pane stays the
		// default, but a Pane-less contribution uses its first usable placement,
		// and a multi-instance view never picks the singleton Page slot.
		placement := domainplugin.PlacementPane
		if contribution, ok := pluginViewRegistry.Contribution(viewID); ok &&
			!contribution.Allows(domainplugin.PlacementPane) {
			placement = contribution.Placements[0]
			if contribution.Instances.Multi() {
				for _, candidate := range contribution.Placements {
					if candidate != domainplugin.PlacementPage {
						placement = candidate
						break
					}
				}
			}
		}
		_, err := shellState.OpenView(appview.OpenRequest{
			ViewID: viewID, Placement: placement,
		})
		return err
	})
	pluginAudit, err := adapterpluginaudit.Open(adapterpluginaudit.Options{
		Directory: filepath.Join(userData, "plugin-audit"),
	})
	if err != nil {
		return err
	}
	// The connection-provider host owns protocol claims and the per-fiber
	// stream instance; the registrar publishes each activated protocol into
	// the same Session registry the transport factory resolves.
	connectionProviders := appplugin.NewProviderHost(appplugin.ProviderHostOptions{
		Audit: pluginAudit,
	})
	connectionProviderRegistrar := &connectionProviderRegistrar{registry: providerRegistry}
	// Data profiles are user-visible records distinct from Hosts and
	// Sessions. Provider-defined secret fields live in the Vault; the record
	// carries only opaque references. The host owns operation-class
	// enforcement, pooled connections, interactive budgets, and audit.
	dataProviders := appplugin.NewDataProviderHost(appplugin.DataHostOptions{
		Audit:    pluginAudit,
		Profiles: store.NewDataProfiles(database),
		Secrets:  store.NewDataProfileSecrets(secretStore),
	})
	// The shell consults the live claim set before opening a provider-owned
	// Host or restoring a plugin Pane. A missing claim is an unavailable
	// placeholder, never a different transport.
	if shellState != nil {
		shellState.SetProviderClaims(connectionProviders.Claimed)
	}
	// Provider-data namespaces live on Hosts and DataProfiles. The host resolves
	// their read-only/dormant state from live fiber state, never by loading
	// plugin code, and the manager includes its diagnostics in the plugin panel.
	pluginDataHost := appplugin.NewPluginDataHost(
		database,
		appplugin.PluginDataStateSourceFunc(func(ctx context.Context) (map[string]appplugin.PluginDataProviderState, error) {
			if pluginManager == nil {
				return map[string]appplugin.PluginDataProviderState{}, nil
			}
			return pluginManager.PluginDataProviderStates(ctx)
		}),
		appplugin.WithPluginDataSecrets(store.NewDataProfileSecrets(secretStore)),
	)
	// App-directory packages ship inside the install-relative resource root.
	// The source reads them in place and never seeds a copy into user data;
	// only enable state and approved digests live in the separate state file.
	pluginDirectoryRoot := ""
	if resourceRoot, err := mygo.App.Path(mygo.PathResources); err == nil {
		pluginDirectoryRoot = filepath.Join(resourceRoot, "plugins")
	}
	pluginDirectorySource := adapterplugindirectory.New(
		pluginDirectoryRoot, adapterwasm.Validator{})
	// The MCP tool registry is the one place plugin tools become visible. It
	// is created before the manager because the manager's container publishes
	// declarations into it, and it resolves the manager lazily for authority
	// and fiber state.
	pluginMCPToolsState := newMCPPluginTools(func() *appplugin.Manager { return pluginManager })
	pluginManager = appplugin.NewManager(
		adapterwasm.NewRuntime(),
		adapterpluginmanifest.Source{},
		pluginSurfaceState,
		adapterpluginpackage.New(adapterwasm.Validator{}),
		pluginStore,
		// First-party plugins track the app version and persist their enabled
		// flag beside the install layout; their code ships with the app.
		appplugin.WithAppVersion(version),
		appplugin.WithBuiltinStateStore(pluginStore),
		appplugin.WithMCPToolRegistrar(pluginMCPToolsState),
		appplugin.WithManagerConnectionProviders(connectionProviders, connectionProviderRegistrar),
		appplugin.WithManagerDataProviders(dataProviders),
		// An explicit uninstall-purge or Purge data action also clears the
		// plugin's namespaces. Plain uninstall keeps them.
		appplugin.WithPluginDataPurger(database),
		appplugin.WithManagerPluginDataDiagnostics(pluginDataHost),
		appplugin.WithMCPToolsChanged(func() {
			externalMCPRuntime.NotifyAll(mcprpc.NotificationToolsListChanged, nil)
		}),
		appplugin.WithRegistry(openPluginRegistry()),
		appplugin.WithAppDirectory(pluginDirectorySource,
			adapterplugindirectory.OpenState(userData)),
		appplugin.WithAppDirectoryActivationGuard(func(id string) error {
			return legacyNoteActivationGuard(id, legacyNoteMigrationErr)
		}),
		appplugin.WithTrustStore(pluginStore),
		appplugin.WithPreferencesStore(pluginStore),
		appplugin.WithManagerFeedback(pluginSurfaceState.ShowFeedback),
		// Guest log lines are diagnostic output, bounded by the container's
		// per-fiber rate limit, so they go to stderr rather than a dialog.
		appplugin.WithManagerLogf(func(ref appplugin.PluginRef, level appplugin.LogLevel,
			message string) {
			fmt.Fprintf(os.Stderr, "natcatty: plugin %s %s: %s\n", ref.ID, level, message)
		}),
		appplugin.WithAudit(pluginAudit),
		// The append-only audit log is host-owned. Mark it reserved so a file
		// grant that happens to cover the app data directory can never reach
		// it through files.*.
		appplugin.WithReservedPaths(filepath.Join(userData, "plugin-audit")),
		appplugin.WithConfigStore(adapterpluginsettings.Open(pluginStore.DataDir)),
		appplugin.WithServiceDataDir(pluginStore.DataDir),
		appplugin.WithClipboard(pluginClipboard{}),
		appplugin.WithNotificationSink(&pluginNotificationSink{
			manager: func() *appplugin.Manager { return pluginManager },
			locale:  mygo.App.Locale,
		}),
		appplugin.WithHostSettings(pluginHostSettings{
			locale:  mygo.App.Locale,
			version: version,
		}),
		// The same coordinator the two System surfaces draw; the manager binds
		// it to the live plugin fibers and routes systempanel through it.
		appplugin.WithSystemPanel(systemPanel),
		// The shell owns View placement and the stable instance handle. The
		// guest names the view and open mode; the host derives the context.
		appplugin.WithViewHost(pluginViewHostPort{shell: func() *state.State {
			return shellState
		}}),
		// Workspace services share the Vault, session manager, and transfer
		// service with the first-party UI. Authorization stays in the plugin
		// authority; these adapters only execute an already-authorized call.
		appplugin.WithHostCatalog(newPluginHostCatalog(vaultService)),
		appplugin.WithSessionCatalog(newPluginSessionCatalog(sessions,
			func(ctx context.Context, hostID model.HostID) (model.SessionID, error) {
				if shellState == nil {
					return "", errors.New("plugin sessions: the shell is not available")
				}
				host, err := vaultService.Get(ctx, hostID)
				if err != nil {
					return "", err
				}
				return shellState.OpenHostForMCP(ctx, host)
			})),
		appplugin.WithTerminal(newPluginTerminalCatalog(sessions)),
		appplugin.WithRemoteFiles(newPluginRemoteFiles(transferService)),
		// Remote process execution is host-brokered and exact-Host. The
		// application verifies the asset digest and every quota; this adapter
		// uploads over the transfer service and launches over a dedicated
		// connection channel. No local process is ever spawned.
		appplugin.WithRemoteProcess(newPluginRemoteProcess(vaultService, routes,
			transferService, connections)),
		appplugin.WithSchedulerStore(adapterpluginscheduler.Open(pluginStore.DataDir)),
		// Catalogs are package assets loaded by the shared install-time
		// parser. The host locale and formatter drive display-time resolution;
		// a locale change updates them in place without reloading a fiber.
		appplugin.WithPluginCatalogSource(adapterplugini18n.Source{}),
		appplugin.WithLocale(mygo.App.Locale()),
		appplugin.WithLocaleFormatter(pluginLocaleFormatter{}),
		// External access is host-brokered. The plugin package enforces exact
		// endpoint scopes, field classes, leases, and audit; these adapters
		// perform the host-owned dial, trust, authentication, and Vault reads.
		appplugin.WithNetworkBroker(newPluginNetworkBroker(vaultService, routes, connections)),
		appplugin.WithExternalTrust(
			newPluginTrustPins(database, vaultService,
				filepath.Join(userData, "plugin-trust-pins.json")),
			newPluginTrustConfirmer(trustPrompt, vaultService),
		),
		appplugin.WithAuthBroker(newPluginAuthBroker(vaultService)),
		appplugin.WithVaultFields(newPluginVaultFields(vaultService)),
		// Runtime grants are host-rendered: the user names the exact resource
		// through the consent prompt or the picker, never the guest.
		appplugin.WithGrantConsent(grantPrompt),
		appplugin.WithResourcePicker(grantPicker),
		// The plugin webview sandbox. The port creates only the platform
		// page; origin, CSP, bridge verification, and lifecycle stay in the
		// application layer. DevTools follow the development build flag.
		appplugin.WithWebviewPort(webviewPort),
		appplugin.WithWebviewDevTools(mygo.IsDev()),
	)
	pluginSurfaceState.SetLocalizer(pluginManager.Localize)
	if shellState != nil {
		shellState.SetVaultSections(pluginSurfaceState.VaultSections)
	}
	// Host lifecycle events are published from the committed record write. The
	// existing event bus delivers them only to fibers holding the exact event
	// grant; a plugin that never subscribed cannot receive them.
	database.SetHostChangeHook(func(change store.HostChange) {
		publishHostChange(pluginManager, change)
	})
	pluginViewRegistry.SetLocalizer(func(owner appview.Owner, key, literal string) string {
		if pluginManager == nil {
			return literal
		}
		return pluginManager.Localize(pluginRefFromOwner(owner), key, literal)
	})
	// The editor consumes one provider-neutral language router; the plugin
	// manager owns provider registration, routing, debounce, and isolation.
	editorState.SetLanguage(pluginManager.Language())
	pluginSettingsState = settings.NewPluginsState(
		newAppPluginService(pluginManager, mygo.App.Locale))
	// The MCP policy handler is built before the plugin manager (the listener
	// starts early); attach the one registry now that it exists.
	mcpHandler.attachPluginTools(pluginMCPToolsState)
	paletteSource.plugins = pluginSurfaceState
	// Record the selected engine once at startup. Interpreter compatibility
	// mode is a supported degraded mode, and an unsupported platform leaves
	// the rest of the app working; the same status feeds plugin diagnostics.
	pluginStatus := pluginManager.Container().RuntimeStatus()
	fmt.Fprintln(os.Stderr, pluginRuntimeStartupLine(pluginStatus))
	if notice := pluginStatus.Notice(); notice != "" {
		fmt.Fprintln(os.Stderr, "natcatty: "+notice)
	}

	// The About and Licenses area reads the GPL text, the modification notice,
	// and the third-party notices that ship beside the executable. The source
	// URL names the exact release tag's Corresponding Source.
	licensesState = settings.NewLicensesState(loadLegalDocuments(version),
		settings.WithLicensesSourceOpener(mygo.Shell.OpenExternal))

	// Every window is created through this manager, which wraps its content in
	// the one App Lock gate and owns close/exit intent.
	windows = newWindowManager(
		mygoWindowHost{},
		nativeConfirmer{},
		gate,
		shellState,
		func() func(*ui.Context) {
			return settings.ViewWithSettings(settings.Config{
				Lock:         settingsState,
				Desktop:      desktopState,
				Terminal:     terminalState,
				Themes:       themesState,
				Preferences:  preferencesState,
				Associations: associationsState,
				Shortcuts:    shortcutsState,
				Search:       searchState,
				Sync:         syncState,
				MCP:          mcpSettingsState,
				Atuin:        atuinState,
				Plugins:      pluginSettingsState,
				Licenses:     licensesState,
				Wallpaper:    wallpaperRT,
				// The Wallpaper thumbnail takes the main window's shape. The
				// manager resolves lazily because the window is created by the
				// manager this closure is built for.
				WallpaperAspect: func() float64 {
					if windows == nil {
						return 0
					}
					main := windows.Main()
					if main == nil {
						return 0
					}
					bounds := main.Bounds()
					if bounds.Width <= 0 || bounds.Height <= 0 {
						return 0
					}
					return float64(bounds.Width) / float64(bounds.Height)
				},
			})
		},
		func() string { return mygo.App.Locale() },
	)
	// The main, detached, and Dropdown windows bind the Wallpaper to their own
	// render state as they are created; Settings stays opaque.
	windows.SetWallpaperManager(wallpaperManager)
	// A VNC pane that grabbed the keyboard makes its own window stand down its
	// accelerators, so chords reach the guest. The shell reads the focused
	// pane's Surface; terminal panes report false, and a detached window reads
	// its own Tab rather than the main window's.
	windows.SetKeyboardGrabProvider(shellState.KeyboardGrab, shellState.DetachedKeyboardGrab)
	// Closing the main window releases its Wallpaper render state. The
	// content-addressed media stays cached for the Settings preview and a
	// later window showing the same file.
	windows.SetMainClosedHandler(func() { wallpaperManager.CloseWindow("main") })
	// The Dropdown Panel's Quake workspace is separate from the main shell's
	// Workspace: its Tabs never enter the main Tab strip, and the Panel is
	// created lazily on the first hotkey press. Its state is memory-only.
	quakeState = quakeui.NewState(
		quakeSessionOpener{sessions: sessions},
		func(s *appsession.Session) (quakeui.Surface, error) {
			return newSurface(s)
		},
		// The Host picker reads the Vault's effective Host list live, so a
		// renamed Host shows on the next frame.
		quakeui.WithHosts(quakeHostSource{vault: vaultState}),
		// The Quake-owned workspace reads the same live motion preference as
		// the main shell, independently of its own Tab and Pane state.
		quakeui.WithMotion(func() domainpreferences.Motion {
			return preferenceService.Settings().Appearance.Motion
		}),
		// Quake Tabs appear in the tray's Session list, so a new, renamed, or
		// closed Tab rebuilds it as well as repainting the Panel. The
		// controller is assigned after this state; the closure resolves it
		// lazily.
		quakeui.WithRedraw(func() {
			invalidate()
			if desktopCtl != nil {
				desktopCtl.ScheduleSync()
			}
		}),
		// Closing the last Quake Tab hides the Panel; the next show creates a
		// fresh local Shell.
		quakeui.WithEmpty(func() {
			if windows != nil {
				windows.HideDropdown()
			}
		}),
	)
	// The Dropdown Panel draws the Wallpaper of its active Quake Tab's Host.
	// The Quake state exists only now, so the provider is installed here,
	// before the Panel's first show; it is read every frame.
	windows.SetWallpaperDropdownHost(func() (model.HostID, bool) {
		tab, ok := quakeState.Active()
		if !ok || tab.HostID == "" {
			return "", false
		}
		return tab.HostID, true
	})
	wireDropdownQuake(windows, quakeState, shellState,
		func() appdesktop.HotkeyMode {
			return desktopService.Settings().HotkeyMode
		},
		func() appdesktop.QuakeSource {
			return desktopService.Settings().QuakeSource
		},
		func() appdesktop.Settings {
			return desktopService.Settings()
		},
		func() {
			// Follow mode's Open main window action returns the surfaces
			// instead of copying them: hide the Panel, then show and focus the
			// main window that owns the Workspace again.
			windows.HideDropdown()
			windows.FocusMain()
		},
	)
	// The main window's root view is a provider, beside the Settings one, so a
	// later render-ownership route can change what the window shows without
	// recreating the native window. While the Dropdown Panel renders the
	// Workspace surfaces (follow or top-down), the main window keeps its native
	// window and draws only a neutral placeholder, so no Surface is rendered
	// by two windows in the same frame.
	mainShellView := shell.View(shellState)
	// The onboarding wizard takes the main window's content slot while this
	// device has not completed it. Finishing or skipping it saves the
	// device-local flag and runs the landing surface the user would have
	// reached otherwise, on the same frame the wizard leaves. Its steps
	// configure through the same services the Settings window drives: the
	// locale mechanism, the sync engine, the Wallpaper runtime, and the
	// terminal settings.
	onboarding := uionboarding.New(
		uionboarding.WithPreferences(preferenceService),
		uionboarding.WithLocaleRequest(func(tag string) { mygo.App.SetLocale(tag) }),
		uionboarding.WithSync(syncService),
		uionboarding.WithWallpapers(wallpaperRT),
		uionboarding.WithTerminalSettings(terminalService),
		uionboarding.WithCompletion(func() {
			applyLandingSurface(preferenceService.Settings().Layout, shellState)
			invalidate()
		}),
	)
	windows.SetMainContentProvider(func() func(*ui.Context) {
		return func(c *ui.Context) {
			if windows.DropdownOwnsMain() {
				// The main view built no Workspace frame here. Record the gap so
				// its first frame after ownership returns warps the events it
				// missed instead of animating stale Pane and strip boxes. The
				// ownership provider marks the same view at transfer; keeping
				// the mark on every placeholder frame covers a later transfer
				// whose provider path was not consulted again.
				if shellState != nil {
					shellState.NoteMotionViewUnrendered(state.MotionViewMain)
				}
				shell.MainPlaceholder(c)
				return
			}
			if onboarding.Visible() {
				// The wizard replaces the shell, and with it the Tab bar that
				// is a frameless window's only drag handle; the wizard fills
				// the window, so its whole surface becomes the handle.
				ui.Column(c).Fill().DragWindow().Children(func() { onboarding.View(c) })
				return
			}
			mainShellView(c)
		}
	})
	// The tray owns show/hide, recent Hosts, active Port Forwarding Rules, and
	// quit. Close-to-tray asks the current settings live. A development
	// profile passes no backend, so no second tray icon appears.
	var tray trayBackend
	if !options.suppressesDesktopIntegration() {
		tray = mygoTrayBackend{}
	}
	desktopCtl = newDesktopController(
		windows, shellState, quakeState, vaultState, forwardingManager,
		desktopService, tray,
		func() string { return mygo.App.Locale() },
		mygo.App.Quit,
	)
	// Quake Sessions end on quit beside the shell's; the quit prompt counts
	// them so the user is asked once about every Session.
	windows.SetQuakeSessionCount(quakeState.SessionCount)
	windows.SetCloseToTray(desktopCtl.HideOnClose)
	// Regaining focus asks the sync engine for a debounced run. Every window
	// reports focus through the same hook, so a detached Session works too.
	windows.SetFocusHandler(func() {
		historySyncService.NotifyFocus()
		shellState.NotifyWindowFocus()
	})
	// The Security preference governs close intent live.
	windows.SetSessionConfirmation(func() bool {
		return preferenceService.Settings().Security.ConfirmCloseSessions
	})
	// A quit with unfinished Transfers asks first, after the Session prompt.
	windows.SetTransferGuard(transferState)

	// currentTerminalTheme resolves the scheme terminals draw with: the one
	// matched to the active UI preset while the terminal follows the app,
	// otherwise the stored scheme. A malformed or removed ID falls back to the
	// original's Netcatty Dark instead of leaving a terminal with MyGo's
	// default palette.
	currentTerminalTheme = func() domaintheme.TerminalTheme {
		return resolveAppTerminalTheme(preferenceService.Settings().Appearance,
			mygo.Theme.IsDark(), themeService.Find)
	}

	// resolveUITheme maps the selected window mode, light/dark preset, accent,
	// and interface font onto MyGo's widget theme. System mode follows the
	// desktop's live appearance through MyGo's theme module.
	windows.SetThemeProvider(func() *ui.Theme {
		return resolveUITheme(preferenceService.Settings().Appearance, mygo.Theme.IsDark())
	})
	// The Interface Style is per device and follows the setting live.
	windows.SetStyleProvider(func() kit.Style {
		return kit.StyleFor(string(preferenceService.Settings().Appearance.InterfaceStyle))
	})
	desktopCtl.SetIconProvider(func() []byte {
		return trayIconPNG(preferenceService.Settings().Appearance.AppIcon)
	})

	// Appearance changes apply without reopening a window or a Session. The
	// values that only seed a future surface (terminal bindings, tab layout,
	// SFTP and sync) are read by those surfaces when they are built.
	applyPreferences := func(current domainpreferences.Settings) {
		updatePluginTheme := func() {
			if pluginManager != nil {
				pluginManager.SetTheme(pluginWebviewTheme(
					resolveUITheme(current.Appearance, mygo.Theme.IsDark())))
			}
		}
		if mygo.App.IsReady() {
			updatePluginTheme()
		} else {
			mygo.App.WhenReady(updatePluginTheme)
		}
		if windows != nil {
			// SetOpacity also syncs the windows' vibrancy, so an Interface Style
			// change lands here too.
			windows.SetOpacity(current.Appearance.WindowOpacity)
			windows.SetIconProvider(func() []byte { return appIconPNG(current.Appearance.AppIcon) })
		}
		if desktopCtl != nil {
			desktopCtl.SetIconProvider(func() []byte { return trayIconPNG(current.Appearance.AppIcon) })
		}
		if runtime.GOOS == "darwin" && !options.suppressesDesktopIntegration() {
			// MyGo panics when Dock.SetIcon runs before App.Run, and the
			// initial preference apply below happens before the event loop
			// starts. WhenReady also schedules immediately after startup, so
			// later appearance changes still update the Dock icon.
			icon := appIconPNG(current.Appearance.AppIcon)
			mygo.App.WhenReady(func() {
				_ = mygo.App.Dock.SetIcon(icon)
			})
		}
		// The External MCP listeners follow the master switch without a
		// restart. An unchanged configuration is a no-op inside the runtime.
		if externalMCPRuntime != nil {
			if err := externalMCPRuntime.Apply(current.ExternalMCP); err != nil {
				fmt.Fprintln(os.Stderr, "natcatty:", err)
			}
		}
		if shellState != nil {
			shellState.SetTerminalFont(domainpreferences.TerminalFontFamily(current.Appearance.TerminalFontFamily),
				float32(current.Appearance.TerminalFontSize),
				domainpreferences.TerminalFontFeatures(!current.Appearance.TerminalFontLigaturesOff))
			shellState.SetTerminalCursor(current.Appearance.TerminalCursorStyle,
				!current.Appearance.TerminalCursorSteady)
			shellState.SetTerminalCursorAnimation(cursorAnimationFrom(
				current.Appearance.Motion.TerminalCursor))
		}
		// Quake terminals are open Session surfaces too: a live font, cursor,
		// or scheme change must reach them without reopening the Panel.
		if quakeState != nil {
			quakeState.SetTerminalFont(domainpreferences.TerminalFontFamily(current.Appearance.TerminalFontFamily),
				float32(current.Appearance.TerminalFontSize),
				domainpreferences.TerminalFontFeatures(!current.Appearance.TerminalFontLigaturesOff))
			quakeState.SetTerminalCursor(current.Appearance.TerminalCursorStyle,
				!current.Appearance.TerminalCursorSteady)
			quakeState.SetTerminalCursorAnimation(cursorAnimationFrom(
				current.Appearance.Motion.TerminalCursor))
		}
		if shellState != nil || quakeState != nil {
			// currentTerminalTheme reads Theme.IsDark, which panics before
			// App.Run; the initial preference apply below happens before the
			// event loop starts. WhenReady also schedules immediately after
			// startup, so later appearance changes still apply the theme at
			// once.
			applyTerminalTheme := func() {
				theme := currentTerminalTheme()
				if shellState != nil {
					shellState.SetTerminalTheme(theme)
				}
				if quakeState != nil {
					quakeState.SetTerminalTheme(theme)
				}
			}
			if mygo.App.IsReady() {
				applyTerminalTheme()
			} else {
				mygo.App.WhenReady(applyTerminalTheme)
			}
		}
		invalidate()
	}
	preferenceService.SetChangeHook(desktopPreferenceHook(wallpaperRT, applyPreferences))
	applyPreferences(preferenceService.Settings())
	// System mode follows the desktop: a live appearance change invalidates
	// every window, whose root resolves IsDark again, and a terminal that
	// follows the app takes the new appearance's scheme.
	mygo.Theme.OnUpdated(func() {
		if shellState != nil {
			shellState.SetTerminalTheme(currentTerminalTheme())
		}
		if quakeState != nil {
			quakeState.SetTerminalTheme(currentTerminalTheme())
		}
		invalidate()
	})

	dispatcher = &bindingDispatcher{
		service:   keybindingService,
		shell:     shellState,
		search:    overlayState,
		transfer:  transferState,
		logs:      logsState,
		focusMain: func() { windows.FocusMain() },
		toggleOpacity: func() {
			current := preferenceService.Settings().Appearance.WindowOpacity
			_ = preferenceService.Update(func(next *domainpreferences.Settings) {
				next.Appearance.WindowOpacity = toggleOpacityTarget(current)
			})
		},
	}

	// MyGo's native surface has no TranslateAccelerator path: a menu label's
	// shortcut only works if the app dispatches it. Build the table from the
	// same menu the OS shows, so the labels stay truthful and follow the
	// active keyboard scheme.
	setMenu := func(tag string) {
		currentMenu = BuildMenuWithContributions(registry, tag,
			menuBindingSource{service: keybindingService}, pluginSurfaceState.MenuItems())
		mygo.App.SetMenu(currentMenu)
		windows.SetAccelerators(MenuAccelerators(currentMenu))
		windows.SetShortcuts(append(dispatcher.Shortcuts(), pluginSurfaceState.Shortcuts()...))
	}
	pluginSurfaceState.SetChangeHook(func() {
		if mygo.App.IsReady() {
			setMenu(mygo.App.Locale())
		}
		invalidate()
	})
	// A binding change rebuilds both tables and repaints every window. New
	// terminals read the new terminal bindings; open terminals keep the table
	// MyGo captured when their terminal was created.
	keybindingService.SetChangeHook(func(appkeybindings.State) {
		setMenu(mygo.App.Locale())
		invalidate()
	})

	// A Session's end may run on any goroutine; Invalidate is safe from
	// any goroutine and asks for the frame that shows the new status.
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		// The Dropdown Panel is not a window that keeps the app alive, so it
		// may still be open at quit. Tear it down and close the Quake Sessions
		// before the shared shell and connection teardown below.
		shutdownDropdownWorkspace(windows, quakeState)
		// Stop the development-directory watcher before unloading plugins so a
		// file edit cannot race app shutdown.
		if pluginDevelopmentCancel != nil {
			pluginDevelopmentCancel()
			pluginDevelopmentCancel = nil
		}
		// Unload plugins first: every contribution disposer removes a menu
		// item, shortcut, or command before the windows go away.
		if pluginManager != nil {
			_ = pluginManager.Close(context.Background())
			// Audit drops are reported, never silently discarded. Close has
			// flushed the writer, so this is the final count.
			if dropped := pluginManager.AuditDropped(); dropped > 0 {
				fmt.Fprintf(os.Stderr, "natcatty: plugin audit dropped %d events\n", dropped)
			}
		}
		shellState.Persist()
		// Stop accepting external MCP calls before the services they read are
		// torn down, then remove the discovery pointer if it is still ours.
		// The HTTP listener goes first because it shares the same handler.
		externalMCPRuntime.Close()
		closeForwarding(forwardingManager, forwardingState)
		// Monitoring leases are connection channels; release them before the
		// manager closes every remaining transport.
		unsubMonitorLock()
		closeMonitoring(monitorState, monitorService)
		// System manager leases are channel leases too; release confirmed
		// actions and samplers before the manager closes every transport.
		closeSystemManager(sideSystemState, sideSystemService)
		panelSnapshotService.Close()
		desktopCtl.Shutdown()
		// Stop the queue before the surface closes the Tab filesystems its
		// rows are still reading and writing.
		transferQueue.Shutdown()
		transferState.Shutdown()
		filesState.Shutdown()
		editorState.Shutdown()
		// Close every editing session before the surface's connections go
		// away, then remove any materialized copy still on disk.
		fileOpenService.Shutdown()
		syncState.Shutdown()
		syncService.Stop()
		syncService.ClearPassword()
		shellState.Shutdown()
		shutdownSessions(shellState, sessions)
		connections.CloseAll()
	})

	// Quit intent is asked once, before any window closes. Detached windows
	// then close without a second prompt.
	mygo.App.OnBeforeQuit(func(event *mygo.QuitEvent) {
		if windows == nil {
			return
		}
		if !windows.ConfirmQuit() {
			event.PreventDefault()
		}
	})

	mygo.App.WhenReady(func() {
		desktopService.RefreshAutoStart()
		if err := pluginManager.Restore(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "natcatty: restore plugins: %v\n", err)
		}
		if dir := strings.TrimSpace(os.Getenv("NATCATTY_PLUGIN_DIR")); dir != "" {
			if _, err := pluginManager.LoadDevelopment(context.Background(), dir); err != nil {
				fmt.Fprintf(os.Stderr, "natcatty: development plugin %s: %v\n", dir, err)
			}
		}
		// App-directory restore runs last so development and built-in copies
		// already occupy their ids and the duplicate precedence is known. A
		// changed digest stays unloaded until the user re-approves it; an app
		// upgrade therefore reconciles without silently accepting new bytes.
		if err := pluginManager.RestoreAppDirectory(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "natcatty: restore app-directory plugins: %v\n", err)
		}
		// Timer jobs run only while the app runs. Persisted jobs start after
		// restore so a registered schedule and its opaque payload survive a
		// restart; the loop stops on quit with the manager.
		watchCtx, cancelWatch := context.WithCancel(context.Background())
		pluginDevelopmentCancel = cancelWatch
		pluginManager.StartScheduler(watchCtx)
		go pluginManager.WatchDevelopment(watchCtx, 0, func(err error) {
			fmt.Fprintf(os.Stderr, "natcatty: development reload: %v\n", err)
		})
		// Automatic updates are off by default. When the persisted preference
		// is on, run one pass off the UI thread after restore; updates that need
		// consent or a source-change confirmation are skipped for review.
		go runAutomaticPluginUpdates(pluginManager)
		setMenu(mygo.App.Locale())
		// Start is asynchronous, so launch never waits on a network handshake.
		forwardingManager.AutoStart(context.Background())

		mainWindow = windows.OpenMain()
		ready = true
		// The tray appears before launch targets so any deep link or
		// command-line Host opens into a running shell.
		desktopCtl.MarkReady()
		mygo.App.OnActivate(func(bool) { desktopCtl.HandleReopen() })
		if !options.suppressesDesktopIntegration() {
			if err := desktopService.Apply(desktopCtl.HandleHotkey); err != nil {
				// Another application may own the accelerator. The failure is
				// reported in Settings; the app keeps working.
				desktopState.RefreshProblem()
			}
		}
		forwardingManager.Subscribe(desktopCtl.NoteForwarding)
		if !options.suppressesDesktopIntegration() {
			desktopCtl.HandleLaunchArgs(os.Args[1:])
		}

		// A login launch starts quietly in the tray, as the original did,
		// but only when there is a tray icon to reopen the window from. It
		// never displays the Dropdown Panel.
		if !options.suppressesDesktopIntegration() {
			desktopCtl.HandleLoginLaunch(mygo.App.WasOpenedAtLogin())
		}

		// Terminal widgets consume their own input, so the gate never sees
		// keystrokes typed there. A Session change (including the echo of
		// that input) is the observable activity.
		var mcpObserveMu sync.Mutex
		mcpObserved := ""
		sessions.SetChangeHook(func(snapshot appsession.Snapshot) {
			// Successful activations arrive through the dedicated connect hook.
			// Here only a reconnect in flight or a terminal status matters:
			// cancelling the trigger batch before the run runtime sees a lost
			// Session stops any later script from being submitted into the old
			// generation.
			if snapshot.Status != appsession.StatusRunning ||
				snapshot.Connection != appsession.ConnectionStatusActive {
				scriptTriggers.Observe(scriptConnectEventFromSnapshot(sessions, snapshot))
			}
			// A Session that ended or was closed under a Host replacement
			// fails its active script run and invalidates its queue. The
			// external scope's ownership generation advances separately; a
			// fresh Session starts with an empty run queue.
			if snapshot.Status != appsession.StatusRunning {
				scriptRuntime.SessionClosed(string(snapshot.ID))
				if outputTriggers != nil {
					outputTriggers.SessionClosed(string(snapshot.ID))
				}
			}
			gate.RecordActivity()
			shellState.NoteSessionActivity(snapshot.ID)
			windows.InvalidateAll()
			desktopCtl.NoteSession(snapshot)
			// OSC 7, or a local shell's probed process directory, is the
			// source of a Session's working directory. The surface decides
			// whether follow-cwd is on and whether this Session's Host has a
			// pane; reporting here costs nothing when it is off.
			forwardTerminalCwd(sessions, transferState, snapshot)
			forwardTerminalCwd(sessions, filesState, snapshot)
			// A Session replaced under the same Host (host re-open, tab
			// replacement) advances the external scope's ownership generation,
			// invalidating prior grants and pending approvals. The hook runs for
			// every output/state change, so only a changed ID/Host set is worth
			// a policy observation.
			identities := sessions.LiveIdentities()
			var signature strings.Builder
			for _, identity := range identities {
				signature.WriteString(string(identity.ID))
				signature.WriteByte('@')
				signature.WriteString(string(identity.HostID))
				signature.WriteByte(';')
			}
			current := signature.String()
			mcpObserveMu.Lock()
			changed := current != mcpObserved
			if changed {
				mcpObserved = current
			}
			mcpObserveMu.Unlock()
			if changed {
				refs := make([]appmcp.SessionRef, 0, len(identities))
				for _, identity := range identities {
					refs = append(refs, appmcp.SessionRef{
						ID:     string(identity.ID),
						HostID: string(identity.HostID),
					})
				}
				mcpPolicy.ObserveSessions(refs)
			}
		})

		// Tabs, splits, and working directories come back; their Sessions open
		// asynchronously and apply on the next frame. Output does not survive.
		// The Layout's startup landing picks the surface when restore is off
		// or finds nothing, and the onboarding wizard comes first while this
		// device has not completed it.
		layout := preferenceService.Settings().Layout
		applyStartupLanding(layout, shellState, onboarding)
		// Showing the wizard changes what the window draws and nothing else
		// asks for a frame, so the first one after launch has to be.
		windows.InvalidateAll()

		mygo.App.OnLocaleChanged(func(tag string) {
			// Plugin surfaces re-resolve their *_key strings and native views
			// receive locale_changed; no Plugin Instance reloads. Refresh the
			// View tab labels before window titles read them, then invalidate
			// every window so settings labels re-render too.
			pluginManager.SetLocale(tag)
			pluginSurfaceState.RefreshLocale()
			shellState.RefreshViewTitles()
			pluginSettingsState.RefreshLocalizedText()
			windows.ApplyLocale()
			setMenu(tag)
			desktopCtl.SyncNow()
		})

		// A second launch that handed over before readiness still gets its
		// existing window raised.
		if focusRequested {
			focusRequested = false
			windows.FocusMain()
		}
	})

	// A deep link opens through the same window and shell as a Host click.
	// Register before Run so the URL the app was started with is delivered.
	mygo.App.OnOpenURL(func(raw string) {
		if desktopCtl != nil {
			desktopCtl.HandleDeepLink(raw)
		}
	})
	// Runtime registration covers Windows/Linux installs; macOS uses
	// urlSchemes in mygo.json. A development build may not be allowed to
	// register, which must not stop the app. The packaged smoke skips it so a
	// temporary build never takes over the real ssh handler.
	if options.registersURLScheme() {
		_ = mygo.App.RegisterURLScheme("ssh")
	}

	return mygo.App.Run()
}

// cursorAnimationFrom converts the shared terminal cursor motion setting into
// the terminal's animation options. The global Motion switch governs panes and
// tabs, not the cursor, so it is not consulted here. Desktop terminals cap each
// trail mode at 64 particles; the phone builds its own setting at 24.
func cursorAnimationFrom(motion domainpreferences.TerminalCursorMotion) terminal.CursorAnimation {
	return terminal.CursorAnimation{
		Enabled:       motion.Enabled,
		Length:        time.Duration(motion.Length * float64(time.Second)),
		TrailSize:     float32(motion.TrailSize),
		VfxModes:      append([]string(nil), motion.VfxModes...),
		ParticleLimit: 64,
	}
}

// newRegistry wires every command the shell exposes. Menu items and any later
// key binding or command palette dispatch through this one registry.
func newRegistry(shellState *state.State, quit func(), lockApp func() error,
	vaultState *vaultstate.State, focusMain func()) *command.Registry {
	registry := command.NewRegistry()
	register := func(id command.ID, handler command.Handler) {
		if err := registry.Register(id, handler); err != nil {
			panic(err)
		}
	}

	register(command.NewTab, func(context.Context) error {
		return shellState.NewTab()
	})
	register(command.ConnectSerial, func(context.Context) error {
		shellState.RequestSerial()
		return nil
	})
	register(command.CloseTab, func(context.Context) error {
		shellState.CloseActiveTab()
		return nil
	})
	register(command.CloseOtherTabs, func(context.Context) error {
		shellState.CloseOtherTabs(shellState.ActiveTab())
		return nil
	})
	register(command.CloseTabsRight, func(context.Context) error {
		shellState.CloseTabsRight(shellState.ActiveTab())
		return nil
	})
	register(command.DuplicateTab, func(context.Context) error {
		return shellState.DuplicateTab(shellState.ActiveTab())
	})
	register(command.DetachTab, func(context.Context) error {
		shellState.DetachTab(shellState.ActiveTab())
		return nil
	})
	register(command.CopyTabToNewWindow, func(context.Context) error {
		return shellState.DuplicateTabToWindow(shellState.ActiveTab())
	})
	register(command.DetachPane, func(context.Context) error {
		index := shellState.ActiveTab()
		if paneID, ok := shellState.FocusedPaneID(index); ok {
			shellState.DetachPane(index, paneID)
		}
		return nil
	})
	register(command.SplitPaneRight, func(context.Context) error {
		return shellState.SplitRight()
	})
	register(command.SplitPaneDown, func(context.Context) error {
		return shellState.SplitDown()
	})
	register(command.ClosePane, func(context.Context) error {
		shellState.CloseFocusedPane()
		return nil
	})
	for id, direction := range map[command.ID]domainworkspace.FocusDirection{
		command.FocusPaneLeft:  domainworkspace.FocusLeft,
		command.FocusPaneRight: domainworkspace.FocusRight,
		command.FocusPaneUp:    domainworkspace.FocusUp,
		command.FocusPaneDown:  domainworkspace.FocusDown,
	} {
		direction := direction
		register(id, func(context.Context) error {
			shellState.FocusPane(direction)
			return nil
		})
	}
	register(command.LockApp, func(context.Context) error {
		return lockApp()
	})
	register(command.OpenSettings, func(context.Context) error {
		shellState.RequestSettings()
		return nil
	})
	register(command.OpenMonitor, func(context.Context) error {
		shellState.ShowMonitor()
		return nil
	})
	register(command.OpenBackups, func(context.Context) error {
		if vaultState == nil {
			return nil
		}
		vaultState.BeginBackups()
		shellState.ShowVault()
		if focusMain != nil {
			focusMain()
		}
		return nil
	})
	register(command.Quit, func(context.Context) error {
		quit()
		return nil
	})
	for _, tag := range locales.Tags() {
		tag := tag
		register(command.LocaleCommandID(tag), func(context.Context) error {
			shellState.RequestLocale(tag)
			return nil
		})
	}

	return registry
}

// importShellHistory runs the one-time Shell History File import into the
// Command History journal. This is the only path Shell History File rows take;
// they are never queried live for suggestions. The service owns the durable
// marker, deduplication, and create records; the source is read lazily, so a
// later startup never parses the files again. Errors are best effort: the
// marker stays unset and the next startup retries.
func importShellHistory(ctx context.Context, service *apphistory.Service,
	source *histfile.Reader, local commandLocalIdentity) {
	if service == nil || source == nil {
		return
	}
	origin := domainhistory.CaptureOrigin(local.Host, local.User, "")
	_ = service.ImportShellHistory(ctx, func() []domainhistory.ShellHistoryCommand {
		entries := source.History()
		commands := make([]domainhistory.ShellHistoryCommand, 0, len(entries))
		for _, entry := range entries {
			command := domainhistory.ShellHistoryCommand{
				Command: entry.Command,
				Shell:   entry.Shell,
			}
			if entry.Timestamp > 0 {
				command.RecordedAt = time.Unix(entry.Timestamp, 0)
			}
			commands = append(commands, command)
		}
		return commands
	}, origin)
}

// connectionLogFromEvent maps one Session connection outcome to the persisted
// log row. Classification (local versus an unsaved Host, and dropping the
// local application label) belongs to domain/history.NormalizeConnectionLog,
// which every recorded row passes through.
func connectionLogFromEvent(event appsession.ConnectionEvent) domainhistory.ConnectionLog {
	errorText := ""
	if event.Err != nil {
		errorText = event.Err.Error()
	}
	return domainhistory.ConnectionLog{
		SessionID:   event.SessionID,
		HostID:      event.HostID,
		HostLabel:   event.Label,
		Hostname:    event.Hostname,
		Username:    event.Username,
		UnsavedHost: event.UnsavedHost,
		Kind:        string(event.Kind),
		Error:       errorText,
		StartedAt:   event.StartedAt,
		EndedAt:     event.EndedAt,
	}
}

// terminalActionsFunc adapts a function to the Logs surface's row action.
type terminalActionsFunc func(model.SessionID, model.HostID) error

// OpenTerminal opens or focuses the terminal related to a log or history row.
func (fn terminalActionsFunc) OpenTerminal(sessionID model.SessionID, hostID model.HostID) error {
	return fn(sessionID, hostID)
}

// commandActionsFunc adapts a function to the Logs surface's Insert action.
type commandActionsFunc func(command string) error

// InsertCommand inserts a history command into the focused Session without
// running it.
func (fn commandActionsFunc) InsertCommand(command string) error {
	return fn(command)
}

// newSyncDeviceID names this device in the encrypted envelope. It is generated
// once and then persisted in cloud-sync.json; it is not a hardware identifier.
func newSyncDeviceID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return fmt.Sprintf("device-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(bytes[:])
}

// syncGitHubAuthBase resolves the OAuth base. NATCATTY_GITHUB_API_BASE alone
// also moves the auth endpoints, so one override is enough for a local fake
// server; NATCATTY_GITHUB_AUTH_BASE takes precedence when both are set.
func syncGitHubAuthBase() string {
	if auth := os.Getenv("NATCATTY_GITHUB_AUTH_BASE"); auth != "" {
		return auth
	}
	return os.Getenv("NATCATTY_GITHUB_API_BASE")
}

// appliedSnapshotRefresh returns the sync callback that marks the live Vault
// state stale after a downloaded cloud copy has been written to the local
// database. The state is resolved lazily because the sync service is built
// before the Vault state. The callback runs on the sync goroutine and only
// sets the state's guarded flag; the UI thread reloads the lists with
// FlushLists before the next frame.
func appliedSnapshotRefresh(state func() *vaultstate.State) func() {
	return func() {
		if s := state(); s != nil {
			s.InvalidateLists()
		}
	}
}

// shutdownDropdownWorkspace is the first half of app shutdown: the Dropdown
// Panel is hidden and destroyed, then every Quake Tab's Surface and Session is
// closed. Hiding the Panel first means Quake shutdown never asks it to hide
// again, and no native Panel survives into the shell and connection teardown
// that follows in OnWillQuit.
func shutdownDropdownWorkspace(windows *windowManager, quake *quakeui.State) {
	if windows != nil {
		windows.ShutdownDropdown()
	}
	if quake != nil {
		quake.Shutdown()
	}
}

// shutdownSessions is the session half of app shutdown. MyGo runs OnWillQuit
// only after every window closed, so the window hooks preserve resumable
// transports first; this is the last-resort path for a Session that no window
// hook saw. Every close here is a graceful one and keeps ET resume
// credentials, unlike an explicit tab or pane close.
func shutdownSessions(shellState *state.State, sessions *appsession.Service) {
	shellState.CloseAllSessions()
	sessions.CloseAll()
}
