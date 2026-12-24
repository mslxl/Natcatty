package app

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	appapplock "github.com/mslxl/natcatty/application/applock"
	appsession "github.com/mslxl/natcatty/application/session"
	domainapplock "github.com/mslxl/natcatty/domain/applock"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	uiapplock "github.com/mslxl/natcatty/ui/applock"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/settings"
	"github.com/mslxl/natcatty/ui/shell/state"
	"github.com/mslxl/natcatty/ui/titlebar"
)

// fakeWindow is a hostWindow whose close follows the same contract as the
// native one: OnCloseRequest can cancel it, and OnClosed runs once.
type fakeWindow struct {
	spec      windowSpec
	hooks     windowHooks
	shown     bool
	focused   bool
	destroyed bool
	// invalidations is atomic because a background redraw may invalidate
	// every window while the test's goroutine reads or resets the count.
	invalidations atomic.Int64
	title         string
	opacity       float64
	vibrancy      mygo.Vibrancy
	icon          []byte
	bounds        windowBounds
	minimized     bool
	maximized     bool
	fullscreen    bool
	// events records the host calls that matter for ordering assertions.
	events []string
}

func (w *fakeWindow) Show() {
	w.shown = true
	w.events = append(w.events, "show")
}

func (w *fakeWindow) Hide() {
	w.shown = false
	w.focused = false
	w.events = append(w.events, "hide")
}
func (w *fakeWindow) Focus() {
	w.focused = true
	w.events = append(w.events, "focus")
}
func (w *fakeWindow) IsFocused() bool { return w.focused && !w.destroyed }
func (w *fakeWindow) Close() {
	if w.destroyed {
		return
	}
	if w.hooks.OnCloseRequest != nil && !w.hooks.OnCloseRequest() {
		return
	}
	w.destroyed = true
	if w.hooks.OnClosed != nil {
		w.hooks.OnClosed()
	}
}
func (w *fakeWindow) Invalidate()       { w.invalidations.Add(1) }
func (w *fakeWindow) IsDestroyed() bool { return w.destroyed }
func (w *fakeWindow) IsVisible() bool   { return w.shown && !w.destroyed }
func (w *fakeWindow) IsMinimized() bool { return w.minimized && !w.destroyed }
func (w *fakeWindow) SetBounds(bounds windowBounds) {
	w.bounds = bounds
	w.events = append(w.events, "set-bounds")
}
func (w *fakeWindow) Bounds() windowBounds { return w.bounds }
func (w *fakeWindow) Blur() {
	if w.hooks.OnBlur != nil {
		w.hooks.OnBlur()
	}
}
func (w *fakeWindow) SetTitle(title string) {
	w.title = title
}
func (w *fakeWindow) SetOpacity(value float64)    { w.opacity = value }
func (w *fakeWindow) SetVibrancy(v mygo.Vibrancy) { w.vibrancy = v }
func (w *fakeWindow) Minimize()                   { w.minimized = true }
func (w *fakeWindow) ToggleMaximize()             { w.maximized = !w.maximized }
func (w *fakeWindow) IsMaximized() bool           { return w.maximized }
func (w *fakeWindow) ToggleFullScreen() {
	w.fullscreen = !w.fullscreen
	w.events = append(w.events, "toggle-fullscreen")
}
func (w *fakeWindow) SetIcon(png []byte) error {
	w.icon = append([]byte(nil), png...)
	return nil
}

type fakeWindowHost struct {
	windows []*fakeWindow
}

func (h *fakeWindowHost) Create(spec windowSpec, hooks windowHooks) hostWindow {
	window := &fakeWindow{spec: spec, hooks: hooks, title: spec.Title, events: []string{"create"}}
	h.windows = append(h.windows, window)
	return window
}

func (h *fakeWindowHost) last() *fakeWindow {
	if len(h.windows) == 0 {
		return nil
	}
	return h.windows[len(h.windows)-1]
}

type recordingConfirmer struct {
	prompts []closePrompt
	answer  bool
}

func (c *recordingConfirmer) Confirm(prompt closePrompt) bool {
	c.prompts = append(c.prompts, prompt)
	return c.answer
}

type windowGraph struct {
	host      *fakeWindowHost
	manager   *windowManager
	state     *state.State
	service   *appsession.Service
	confirmer *recordingConfirmer
	// shellSurfaces are the wiring surfaces the shell's Session factory built,
	// in creation order, so a window test can inspect what the renderer saw.
	shellSurfaces []*wiringSurface
}

// newWindowGraph mirrors the composition root's wiring: one shell state whose
// detach actions drive one window manager.
func newWindowGraph(t *testing.T, gate *uiapplock.Gate) *windowGraph {
	t.Helper()
	return newWindowGraphWithOutput(t, gate, nil)
}

// newWindowGraphWithOutput is newWindowGraph with a scripted terminal output
// channel, so a test can deliver an OSC title through the Session.
func newWindowGraphWithOutput(t *testing.T, gate *uiapplock.Gate, output chan []byte) *windowGraph {
	t.Helper()
	service := appsession.NewService(&wiringFactory{
		transport: &wiringTransport{closed: make(chan struct{}), output: output},
	})
	t.Cleanup(service.CloseAll)
	graph := &windowGraph{
		host:      &fakeWindowHost{},
		service:   service,
		confirmer: &recordingConfirmer{},
	}
	graph.state = state.NewState(
		state.WithSessions(service, func(*appsession.Session) (state.Surface, error) {
			surface := &wiringSurface{}
			graph.shellSurfaces = append(graph.shellSurfaces, surface)
			return surface, nil
		}),
		state.WithDetachHandler(func(id model.TabID) {
			graph.manager.OpenDetached(id)
		}),
		state.WithDetachReattachHandler(func(id model.TabID) {
			graph.manager.ReattachClose(id)
		}),
		state.WithDetachedCloseRequest(func(id model.TabID) {
			graph.manager.RequestDetachedClose(id)
		}),
	)
	graph.manager = newWindowManager(
		graph.host,
		graph.confirmer,
		gate,
		graph.state,
		func() func(*ui.Context) {
			return func(c *ui.Context) { ui.Text(c, "settings-content") }
		},
		func() string { return "en" },
	)
	return graph
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitForSurface(t *testing.T, shellState *state.State, tab int) {
	t.Helper()
	waitFor(t, "the Session surface", func() bool {
		pane, ok := shellState.FocusedPaneID(tab)
		if !ok {
			return false
		}
		info, ok := shellState.PaneInfoAt(tab, pane)
		return ok && info.Surface != nil
	})
}

func waitForDetachedSurface(t *testing.T, shellState *state.State, id model.TabID) {
	t.Helper()
	waitFor(t, "the detached Session surface", func() bool {
		info, ok := shellState.DetachedTabInfo(id)
		if !ok || len(info.Panes) == 0 {
			return false
		}
		pane, ok := shellState.DetachedPaneInfoAt(id, info.Panes[0])
		return ok && pane.Surface != nil
	})
}

type windowSettingsRepository struct {
	settings domainapplock.Settings
}

func (r *windowSettingsRepository) Load(context.Context) (domainapplock.Settings, error) {
	return r.settings, nil
}

func (r *windowSettingsRepository) Save(_ context.Context, settings domainapplock.Settings) error {
	r.settings = settings
	return nil
}

func lockedGate(t *testing.T, redraw func()) *uiapplock.Gate {
	t.Helper()
	verifier, err := domainapplock.NewVerifier("secret", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service := appapplock.NewService(&windowSettingsRepository{settings: domainapplock.Settings{
		Enabled:          true,
		TimeoutMinutes:   15,
		PasswordVerifier: verifier,
	}})
	if err := service.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return uiapplock.NewGate(service, uiapplock.WithRedrawRequest(redraw))
}

func render(window *fakeWindow) *ui.Tester {
	tester := ui.NewTester(window.spec.Content, 800, 600)
	tester.SetLocale("en")
	tester.Frame()
	return tester
}

// TestWindowOptionsMapPanelHiddenAndKeepStateKeyOptIn proves the native host
// maps Panel and Hidden into its options, and that a Panel spec never acquires
// geometry persistence from its Key or Bounds: only StateKey opts in.
func TestWindowOptionsMapPanelHiddenAndKeepStateKeyOptIn(t *testing.T) {
	bounds := windowBounds{X: 12, Y: 34, Width: 900, Height: 400}
	options := windowOptions(windowSpec{
		Key:     "dropdown",
		Title:   "Quake",
		Panel:   true,
		Hidden:  true,
		Bounds:  &bounds,
		Width:   900,
		Height:  400,
		Content: func(*ui.Context) {},
	})
	if !options.Panel || !options.Hidden {
		t.Fatalf("panel=%v hidden=%v, want both set", options.Panel, options.Hidden)
	}
	if !options.AlwaysOnTop {
		t.Fatal("a Panel must float over other applications and full-screen Spaces")
	}
	if !options.DisableResize || !options.DisableMove {
		t.Fatal("v1 does not let the user drag or resize the dropdown")
	}
	if options.StateKey != "" {
		t.Fatalf("StateKey = %q, want empty: bounds persistence stays opt-in", options.StateKey)
	}
	if options.Width != 900 || options.Height != 400 {
		t.Fatalf("size = %dx%d, want 900x400", options.Width, options.Height)
	}
	if !options.Frameless {
		t.Fatal("a Panel is frameless so its content draws the window chrome")
	}

	persisted := windowOptions(windowSpec{
		Key:      "main",
		StateKey: "main",
		Content:  func(*ui.Context) {},
	})
	if persisted.StateKey != "main" {
		t.Fatalf("StateKey = %q, want the explicit key passed through", persisted.StateKey)
	}
	if persisted.AlwaysOnTop {
		t.Fatal("an ordinary window became always-on-top")
	}
	if persisted.DisableResize || persisted.DisableMove {
		t.Fatal("an ordinary window lost its drag and resize behavior")
	}
}

// TestWindowOptionsKeepPanelsFramelessWhereNativeControlsApply covers macOS:
// ordinary windows keep their traffic lights over a hidden title bar, but a
// Panel has no native controls at all.
func TestWindowOptionsKeepPanelsFramelessWhereNativeControlsApply(t *testing.T) {
	previous := titlebar.NativeControls
	titlebar.NativeControls = true
	t.Cleanup(func() { titlebar.NativeControls = previous })

	content := func(*ui.Context) {}
	panel := windowOptions(windowSpec{
		Key: "dropdown", Panel: true, Chrome: titlebar.Tabs, Content: content,
	})
	if !panel.Frameless || panel.TitleBarStyle != "" || panel.TrafficLightPosition != nil {
		t.Fatalf("Panel options = %+v, want frameless with no native controls", panel)
	}
	main := windowOptions(windowSpec{
		Key: "main", Chrome: titlebar.Tabs, Content: content,
	})
	if main.Frameless || main.TitleBarStyle != mygo.TitleBarHidden || main.TrafficLightPosition == nil {
		t.Fatalf("main options = %+v, want a hidden native title bar", main)
	}
}

// nativeWindowFake records the hooks a native host registers.
type nativeWindowFake struct {
	onFocus  func()
	onClose  func(*mygo.CloseEvent)
	onClosed func()
	onBlur   func()
}

func (w *nativeWindowFake) OnFocus(fn func()) func() { w.onFocus = fn; return func() {} }
func (w *nativeWindowFake) OnClose(fn func(*mygo.CloseEvent)) func() {
	w.onClose = fn
	return func() {}
}
func (w *nativeWindowFake) OnClosed(fn func()) func() { w.onClosed = fn; return func() {} }
func (w *nativeWindowFake) OnBlur(fn func()) func()   { w.onBlur = fn; return func() {} }

// TestWindowHooksWireFocusCloseAndBlur proves the native host maps every hook,
// including the new OnBlur, and keeps the close-request veto.
func TestWindowHooksWireFocusCloseAndBlur(t *testing.T) {
	native := &nativeWindowFake{}
	focused, blurred, closed := 0, 0, 0
	allowClose := false
	wireWindowHooks(native, windowHooks{
		OnFocus:        func() { focused++ },
		OnBlur:         func() { blurred++ },
		OnCloseRequest: func() bool { return allowClose },
		OnClosed:       func() { closed++ },
	})
	if native.onFocus == nil || native.onBlur == nil || native.onClose == nil || native.onClosed == nil {
		t.Fatal("a hook was not registered on the native window")
	}

	native.onFocus()
	native.onBlur()
	event := &mygo.CloseEvent{}
	native.onClose(event)
	if focused != 1 || blurred != 1 {
		t.Fatalf("focus=%d blur=%d, want one each", focused, blurred)
	}
	if !event.DefaultPrevented() {
		t.Fatal("a refused close was not prevented")
	}
	allowClose = true
	event = &mygo.CloseEvent{}
	native.onClose(event)
	if event.DefaultPrevented() {
		t.Fatal("an allowed close was prevented")
	}
	native.onClosed()
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
}

// TestHiddenWindowIsPositionedBeforeItIsShown covers the dropdown ordering:
// creation leaves the window hidden, its bounds are set, and only then may the
// caller show it.
func TestHiddenWindowIsPositionedBeforeItIsShown(t *testing.T) {
	graph := newWindowGraph(t, nil)
	bounds := windowBounds{X: 24, Y: 48, Width: 900, Height: 400}
	blurs := 0
	window := graph.manager.create(windowSpec{
		Key:     "dropdown",
		Title:   "Quake",
		Panel:   true,
		Hidden:  true,
		Bounds:  &bounds,
		Width:   900,
		Height:  400,
		Content: func(*ui.Context) {},
	}, windowHooks{OnBlur: func() { blurs++ }})
	fake, ok := window.(*fakeWindow)
	if !ok {
		t.Fatalf("window = %T, want the fake", window)
	}
	if fake.shown {
		t.Fatal("a hidden window was shown at creation")
	}
	if got := window.Bounds(); got != bounds {
		t.Fatalf("bounds = %+v, want %+v", got, bounds)
	}
	window.Show()
	want := []string{"create", "set-bounds", "show"}
	if !slices.Equal(fake.events, want) {
		t.Fatalf("window events = %v, want %v", fake.events, want)
	}
	fake.Blur()
	if blurs != 1 {
		t.Fatalf("blur hook ran %d times, want 1", blurs)
	}
}

// TestPanelWindowsFollowAppearanceButDoNotKeepTheAppAlive covers the single
// window enumeration: a panel takes the shared opacity, icon, invalidation,
// and locale redraws, yet a live hidden panel is not a window that blocks
// quit.
func TestPanelWindowsFollowAppearanceButDoNotKeepTheAppAlive(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.OpenMain()
	panel := graph.manager.create(windowSpec{
		Key:     "dropdown",
		Title:   "Quake",
		Panel:   true,
		Hidden:  true,
		Content: func(*ui.Context) {},
	}, windowHooks{})
	graph.manager.panels = append(graph.manager.panels, panel)

	graph.manager.SetOpacity(0.35)
	graph.manager.SetIconProvider(func() []byte { return []byte("icon") })
	graph.manager.InvalidateAll()
	graph.manager.ApplyLocale()

	fake := panel.(*fakeWindow)
	if fake.opacity != 0.35 {
		t.Fatalf("panel opacity = %v, want the live setting", fake.opacity)
	}
	if string(fake.icon) != "icon" {
		t.Fatalf("panel icon = %q, want the live icon", fake.icon)
	}
	if fake.invalidations.Load() < 2 {
		t.Fatalf("panel invalidations = %d, want the shared redraws", fake.invalidations.Load())
	}
	if fake.title != "Quake" {
		t.Fatalf("panel title = %q, want no locale retitle", fake.title)
	}

	main.Close()
	if !graph.manager.noWindowsLeft() {
		t.Fatal("a live hidden panel counted as a window left")
	}
	if !graph.manager.Quitting() {
		t.Fatal("closing the last counted window did not mark the quit")
	}
	if panel.IsDestroyed() {
		t.Fatal("the panel was destroyed with the main window")
	}
}

// TestMainWindowContentComesFromTheInjectedProvider proves the main window's
// root view is a provider, so a later render-ownership route can swap it
// without recreating the window.
func TestMainWindowContentComesFromTheInjectedProvider(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.SetMainContentProvider(func() func(*ui.Context) {
		return func(c *ui.Context) { ui.Text(c, "main-route") }
	})
	graph.manager.OpenMain()
	window := graph.host.last()
	if window == nil || window.spec.Content == nil {
		t.Fatal("OpenMain created no content")
	}
	tester := render(window)
	if !tester.HasText("main-route") {
		t.Fatalf("main content = %v, want the injected provider", tester.Texts())
	}
}

// TestEveryWindowIsGatedAndLockUnlockPropagates proves that the main, Settings,
// and detached windows all go through the one App Lock gate, and that a lock
// or unlock reaches every window.
func TestWallpaperHostBindsEachWindowKind(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.wallpaperHost("main")
	if main == nil {
		t.Fatal("the main window has no Host binding")
	}
	if host, ok := main(); ok || host != "" {
		t.Fatalf("an empty main window reported Host %q, %v", host, ok)
	}

	if err := graph.state.OpenHost(domainvault.Host{
		ID: "host-1", Label: "web", Hostname: "example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}); err != nil {
		t.Fatalf("OpenHost: %v", err)
	}
	waitFor(t, "the SSH Session surface", func() bool {
		graph.state.Flush()
		pane, ok := graph.state.FocusedPaneID(0)
		if !ok {
			return false
		}
		info, ok := graph.state.PaneInfoAt(0, pane)
		return ok && info.Surface != nil
	})
	if host, ok := main(); !ok || host != "host-1" {
		t.Fatalf("the main window reported Host %q, %v; want host-1", host, ok)
	}

	// Each detached window follows its own Tab's focused Host.
	if !graph.state.DetachTab(0) {
		t.Fatal("DetachTab returned false")
	}
	ids := graph.state.DetachedTabIDs()
	if len(ids) != 1 {
		t.Fatalf("detached = %v, want one Tab", ids)
	}
	detached := graph.manager.wallpaperHost("detached:" + string(ids[0]))
	if detached == nil {
		t.Fatal("a detached window has no Host binding")
	}
	if host, ok := detached(); !ok || host != "host-1" {
		t.Fatalf("the detached window reported Host %q, %v; want host-1", host, ok)
	}
	if missing := graph.manager.wallpaperHost("detached:tab-missing"); missing == nil {
		t.Fatal("a missing detached Tab has no Host binding")
	} else if host, ok := missing(); ok || host != "" {
		t.Fatalf("a missing detached Tab reported Host %q, %v", host, ok)
	}

	// The Dropdown Panel follows the provider the composition root installs.
	graph.manager.SetWallpaperDropdownHost(func() (model.HostID, bool) {
		return "dropdown-host", true
	})
	dropdown := graph.manager.wallpaperHost("dropdown")
	if dropdown == nil {
		t.Fatal("the Dropdown Panel has no Host binding")
	}
	if host, ok := dropdown(); !ok || host != "dropdown-host" {
		t.Fatalf("the Dropdown Panel reported Host %q, %v; want dropdown-host", host, ok)
	}

	// Settings never renders a Wallpaper, and an unknown kind binds none.
	if graph.manager.wallpaperHost("settings") != nil {
		t.Fatal("Settings acquired a Wallpaper Host binding")
	}
	if graph.manager.wallpaperHost("window-1") != nil {
		t.Fatal("an unknown window kind acquired a Wallpaper Host binding")
	}
}

func TestEveryWindowIsGatedAndLockUnlockPropagates(t *testing.T) {
	var graph *windowGraph
	gate := lockedGate(t, func() {
		if graph != nil {
			graph.manager.InvalidateAll()
		}
	})
	graph = newWindowGraph(t, gate)
	graph.manager.OpenMain()
	graph.manager.OpenSettings()

	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	if !graph.state.DetachTab(1) {
		t.Fatal("DetachTab returned false")
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	waitForDetachedSurface(t, graph.state, detachedID)
	if len(graph.host.windows) != 3 {
		t.Fatalf("windows = %d, want main, settings, and one detached", len(graph.host.windows))
	}

	m := locales.In("en")
	for _, window := range graph.host.windows {
		tester := render(window)
		if !tester.HasText(m.AppLockUnlock()) {
			t.Fatalf("window %q does not show the lock screen: %v", window.spec.Key, tester.Texts())
		}
		if tester.HasText("terminal") || tester.HasText("settings-content") {
			t.Fatalf("window %q rendered its content while locked: %v", window.spec.Key, tester.Texts())
		}
	}

	// Unlocking in one window releases every window.
	main := graph.host.windows[0]
	tester := render(main)
	tester.Type("secret")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !tester.HasText("terminal") {
		t.Fatalf("the main window stayed locked: %v", tester.Texts())
	}
	settings := render(graph.host.windows[1])
	if !settings.HasText("settings-content") {
		t.Fatalf("the Settings window stayed locked: %v", settings.Texts())
	}
	detached := render(graph.host.windows[2])
	if !detached.HasText("terminal") {
		t.Fatalf("the detached window stayed locked: %v", detached.Texts())
	}

	for _, window := range graph.host.windows {
		window.invalidations.Store(0)
	}
	if err := gate.Lock(); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	for _, window := range graph.host.windows {
		if window.invalidations.Load() == 0 {
			t.Fatalf("locking did not redraw window %q", window.spec.Key)
		}
		tester := render(window)
		if tester.HasText("terminal") || tester.HasText("settings-content") {
			t.Fatalf("window %q rendered content after locking: %v", window.spec.Key, tester.Texts())
		}
	}
}

func TestSettingsWindowIsASingleton(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenSettings()
	graph.manager.OpenSettings()
	if len(graph.host.windows) != 1 {
		t.Fatalf("windows = %d, want one Settings window", len(graph.host.windows))
	}
	if !graph.host.windows[0].shown || !graph.host.windows[0].focused {
		t.Fatal("the existing Settings window was not raised")
	}
}

// TestSettingsWindowLetsTheRecorderTakeAnAppBoundChord is the precedence
// guard: Settings must not register the application shortcut tables on its
// window. MyGo delivers a registered window shortcut before it offers the key
// to a focused field, so a registered Ctrl+B would run Broadcast and the
// recorder would never see the chord it was asked to capture.
func TestSettingsWindowLetsTheRecorderTakeAnAppBoundChord(t *testing.T) {
	service, _ := newBindingFixture(t, "windows")
	shortcuts := settings.NewShortcutsState(service)
	search := settings.NewSearchState()
	search.SetArea(settings.AreaShortcuts)

	graph := newWindowGraph(t, nil)
	manager := graph.manager
	manager.settingsContent = func() func(*ui.Context) {
		return settings.ViewWithSettings(settings.Config{
			Shortcuts: shortcuts,
			Search:    search,
		})
	}
	acceleratorFires, shortcutFires := 0, 0
	manager.accelerators = []acceleratorBinding{{
		mods: ui.Ctrl, key: ui.KeyB,
		item: &mygo.MenuItem{Click: func(*mygo.MenuItem, *mygo.Window) { acceleratorFires++ }},
	}}
	manager.shortcuts = []keyShortcut{{
		mods: ui.Ctrl, key: ui.KeyB,
		run: func() { shortcutFires++ },
	}}

	manager.OpenSettings()
	window := graph.host.last()
	if window == nil || window.spec.Content == nil {
		t.Fatal("OpenSettings created no content")
	}
	tester := ui.NewTester(window.spec.Content, 1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	for press := 0; press < 200; press++ {
		tester.Key(ui.Ctrl, ui.KeyB)
		tester.Frame()
		pending, ok := shortcuts.Pending()
		if !ok {
			tester.Key(0, ui.KeyTab)
			tester.Frame()
			continue
		}
		if pending.Chord != "Ctrl + B" {
			t.Fatalf("pending chord = %q", pending.Chord)
		}
		if acceleratorFires != 0 || shortcutFires != 0 {
			t.Fatalf("the app shortcut ran while recording: accelerators=%d shortcuts=%d",
				acceleratorFires, shortcutFires)
		}
		return
	}
	t.Fatalf("Ctrl+B never reached the recorder: accelerators=%d shortcuts=%d texts=%v",
		acceleratorFires, shortcutFires, tester.Texts())
}

func TestDetachedCloseAsksOnlyWithActiveSessionsAndKeepsMainAlive(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	if !graph.state.DetachTab(0) {
		t.Fatal("DetachTab returned false")
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	window := graph.host.last()
	if window == nil || window.spec.Key != "detached:"+string(detachedID) {
		t.Fatalf("detached window = %+v", window)
	}

	graph.confirmer.answer = false
	window.Close()
	if window.destroyed {
		t.Fatal("the detached window closed without consent")
	}
	if len(graph.confirmer.prompts) != 1 || graph.confirmer.prompts[0].Title != locales.In("en").CloseWindowTitle() {
		t.Fatalf("prompts = %+v, want one close-window prompt", graph.confirmer.prompts)
	}
	if !graph.state.DetachedTabExists(detachedID) {
		t.Fatal("the cancelled close removed the detached Tab")
	}

	graph.confirmer.answer = true
	window.Close()
	if !window.destroyed {
		t.Fatal("the detached window did not close after consent")
	}
	if graph.state.DetachedTabExists(detachedID) {
		t.Fatal("closing the detached window left its Tab")
	}
	if graph.state.TabCount() != 0 {
		t.Fatalf("main tabs = %d, want closings confined to the detached window", graph.state.TabCount())
	}
	if main := graph.manager.Main(); main == nil || main.IsDestroyed() {
		t.Fatal("closing the detached window closed the main window")
	}
}

func TestReattachClosesTheWindowWithoutPromptOrEndingSessions(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	if !graph.state.DetachTab(0) {
		t.Fatal("DetachTab returned false")
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	window := graph.host.last()

	if !graph.state.ReattachDetachedTab(detachedID) {
		t.Fatal("ReattachDetachedTab returned false")
	}
	if !window.destroyed {
		t.Fatal("moving back did not close the detached window")
	}
	if len(graph.confirmer.prompts) != 0 {
		t.Fatalf("prompts = %+v, want none for a move back", graph.confirmer.prompts)
	}
	if graph.state.TabCount() != 1 || graph.state.ActiveSessionCountMain() != 1 {
		t.Fatalf("main tabs = %d, active = %d; want the live Session back",
			graph.state.TabCount(), graph.state.ActiveSessionCountMain())
	}
}

func TestMainCloseAsksOnlyWithActiveSessions(t *testing.T) {
	t.Run("no sessions", func(t *testing.T) {
		graph := newWindowGraph(t, nil)
		main := graph.manager.OpenMain()
		main.Close()
		if !main.IsDestroyed() {
			t.Fatal("an empty main window did not close")
		}
		if len(graph.confirmer.prompts) != 0 {
			t.Fatalf("prompts = %+v, want none", graph.confirmer.prompts)
		}
	})

	t.Run("active session", func(t *testing.T) {
		graph := newWindowGraph(t, nil)
		main := graph.manager.OpenMain()
		if err := graph.state.NewTab(); err != nil {
			t.Fatal(err)
		}
		waitForSurface(t, graph.state, 0)
		graph.confirmer.answer = false
		main.Close()
		if main.IsDestroyed() {
			t.Fatal("the main window closed without consent")
		}
		if len(graph.confirmer.prompts) != 1 {
			t.Fatalf("prompts = %+v, want one", graph.confirmer.prompts)
		}

		graph.confirmer.answer = true
		main.Close()
		if !main.IsDestroyed() {
			t.Fatal("the main window did not close after consent")
		}
		waitFor(t, "the main Sessions to end", func() bool {
			return graph.state.ActiveSessionCountMain() == 0
		})
	})
}

// TestCloseIntentPromptsNameTheSessionCount pins the localized close and quit
// prompts to the number of Sessions the action would end.
func TestCloseIntentPromptsNameTheSessionCount(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.OpenMain()
	for index := 0; index < 2; index++ {
		if err := graph.state.NewTab(); err != nil {
			t.Fatal(err)
		}
	}
	waitForSurface(t, graph.state, 0)
	waitForSurface(t, graph.state, 1)

	graph.confirmer.answer = false
	main.Close()
	if graph.manager.ConfirmQuit() {
		t.Fatal("quit proceeded while the user declined")
	}
	if len(graph.confirmer.prompts) != 2 {
		t.Fatalf("prompts = %+v, want a close and a quit prompt", graph.confirmer.prompts)
	}
	m := locales.In("en")
	closePrompt := graph.confirmer.prompts[0]
	if closePrompt.Title != m.CloseWindowTitle() ||
		closePrompt.Message != m.CloseWindowMessage(2) ||
		closePrompt.Confirm != m.CloseWindowConfirm() ||
		closePrompt.Cancel != m.CloseWindowCancel() {
		t.Fatalf("close prompt = %+v, want the localized two-Session prompt", closePrompt)
	}
	quitPrompt := graph.confirmer.prompts[1]
	if quitPrompt.Title != m.QuitConfirmTitle() ||
		quitPrompt.Message != m.QuitConfirmMessage(2) ||
		quitPrompt.Confirm != m.QuitConfirmConfirm() {
		t.Fatalf("quit prompt = %+v, want the localized two-Session prompt", quitPrompt)
	}
}

// TestDetachedAndMainCloseIntentCountOnlyTheirOwnSessions keeps a window from
// warning about Sessions it does not own.
// TestDetachedWindowTitleFollowsTheResolvedTabTitle proves a detached window's
// OS title keeps up with the title its header draws. The shell reports OSC 0/2
// titles after the window has opened, so the title at creation is not enough.
func TestDetachedWindowTitleFollowsTheResolvedTabTitle(t *testing.T) {
	output := make(chan []byte, 8)
	graph := newWindowGraphWithOutput(t, nil, output)
	graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	if !graph.state.DetachTab(0) {
		t.Fatal("DetachTab returned false")
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	waitForDetachedSurface(t, graph.state, detachedID)
	window, ok := graph.manager.detached[detachedID].(*fakeWindow)
	if !ok || window == nil {
		t.Fatal("the detached Tab opened no window")
	}
	if window.title != "Local Terminal" {
		t.Fatalf("detached window title = %q, want the initial label", window.title)
	}

	output <- []byte("\x1b]0;claude: refactor auth\x07")
	waitFor(t, "the agent title", func() bool {
		info, ok := graph.state.DetachedTabInfo(detachedID)
		return ok && info.Title == "claude: refactor auth"
	})
	render(window)
	if window.title != "claude: refactor auth" {
		t.Fatalf("detached window title = %q after the OSC title", window.title)
	}

	output <- []byte("\x1b]0;claude: running tests\x07")
	waitFor(t, "the updated agent title", func() bool {
		info, ok := graph.state.DetachedTabInfo(detachedID)
		return ok && info.Title == "claude: running tests"
	})
	render(window)
	if window.title != "claude: running tests" {
		t.Fatalf("detached window title = %q after the second OSC title", window.title)
	}
}

func TestDetachedAndMainCloseIntentCountOnlyTheirOwnSessions(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.OpenMain()
	for index := 0; index < 2; index++ {
		if err := graph.state.NewTab(); err != nil {
			t.Fatal(err)
		}
	}
	waitForSurface(t, graph.state, 0)
	waitForSurface(t, graph.state, 1)
	if !graph.state.DetachTab(1) {
		t.Fatal("DetachTab returned false")
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	waitForDetachedSurface(t, graph.state, detachedID)
	detached := graph.manager.detached[detachedID]

	graph.confirmer.answer = false
	detached.Close()
	main.Close()
	if len(graph.confirmer.prompts) != 2 {
		t.Fatalf("prompts = %+v, want one per window", graph.confirmer.prompts)
	}
	m := locales.In("en")
	if got := graph.confirmer.prompts[0].Message; got != m.CloseWindowMessage(1) {
		t.Fatalf("detached prompt = %q, want one Session", got)
	}
	if got := graph.confirmer.prompts[1].Message; got != m.CloseWindowMessage(1) {
		t.Fatalf("main prompt = %q, want one Session", got)
	}
}

// TestClosingTheLastWindowAfterConsentMarksQuit proves the quit sequence that
// follows the accepted close does not ask again.
func TestClosingTheLastWindowAfterConsentMarksQuit(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	graph.confirmer.answer = true
	main.Close()
	if !main.IsDestroyed() {
		t.Fatal("the main window stayed open after consent")
	}
	if !graph.manager.Quitting() {
		t.Fatal("closing the last window after consent did not mark the quit")
	}
	if !graph.manager.ConfirmQuit() {
		t.Fatal("the quit after the accepted close asked again")
	}
	if len(graph.confirmer.prompts) != 1 {
		t.Fatalf("prompts = %+v, want only the window close prompt", graph.confirmer.prompts)
	}
}

func TestQuitIntentIsAskedOnce(t *testing.T) {
	graph := newWindowGraph(t, nil)
	main := graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)

	graph.confirmer.answer = false
	if graph.manager.ConfirmQuit() {
		t.Fatal("quit proceeded without consent")
	}
	if graph.manager.Quitting() {
		t.Fatal("a cancelled quit was remembered as accepted")
	}
	if len(graph.confirmer.prompts) != 1 || graph.confirmer.prompts[0].Title != locales.In("en").QuitConfirmTitle() {
		t.Fatalf("prompts = %+v, want one quit prompt", graph.confirmer.prompts)
	}

	graph.confirmer.answer = true
	if !graph.manager.ConfirmQuit() {
		t.Fatal("quit did not proceed after consent")
	}
	if !graph.manager.Quitting() {
		t.Fatal("the accepted quit was not remembered")
	}
	if graph.manager.ConfirmQuit() != true || len(graph.confirmer.prompts) != 2 {
		t.Fatalf("a second quit asked again: prompts = %+v", graph.confirmer.prompts)
	}

	// The window closes that follow the confirmed quit do not ask again.
	main.Close()
	if !main.IsDestroyed() {
		t.Fatal("the main window did not close after the quit was accepted")
	}
	if len(graph.confirmer.prompts) != 2 {
		t.Fatalf("closing after quit asked again: %+v", graph.confirmer.prompts)
	}
}

func TestCopyToNewWindowOpensAWindowAndLeavesTheSource(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)

	if err := graph.state.DuplicateTabToWindow(0); err != nil {
		t.Fatal(err)
	}
	if graph.state.TabCount() != 1 {
		t.Fatalf("main tabs = %d, want the source to remain", graph.state.TabCount())
	}
	if len(graph.host.windows) != 2 {
		t.Fatalf("windows = %d, want the main and one new window", len(graph.host.windows))
	}
	detachedID := graph.state.DetachedTabIDs()[0]
	if graph.host.last().spec.Key != "detached:"+string(detachedID) {
		t.Fatalf("new window key = %q, want the detached Tab", graph.host.last().spec.Key)
	}
}

// TestSingleInstanceFallbacks pins the deterministic behavior of the
// inter-process seam without launching a second process.
type fakeInstanceLock struct {
	primary  bool
	err      error
	callback func([]string, string)
	asked    bool
}

func (l *fakeInstanceLock) Acquire() (bool, error) { return l.primary, l.err }
func (l *fakeInstanceLock) OnSecondInstance(fn func([]string, string)) func() {
	l.callback = fn
	return func() {}
}

func TestSingleInstancePrimaryWithoutASeamRuns(t *testing.T) {
	if !singleInstancePrimary(nil, func([]string, string) { t.Fatal("nil seam called back") }) {
		t.Fatal("a nil seam did not run as the only instance")
	}
}

func TestSingleInstancePrimaryRegistersTheSecondLaunchCallback(t *testing.T) {
	lock := &fakeInstanceLock{primary: true}
	raised := 0
	if !singleInstancePrimary(lock, func([]string, string) { raised++ }) {
		t.Fatal("the primary instance did not acquire the lock")
	}
	if lock.callback == nil {
		t.Fatal("the second-launch callback was not registered")
	}
	lock.callback([]string{"host"}, "")
	if raised != 1 {
		t.Fatalf("focus callbacks = %d, want 1", raised)
	}
}

func TestSingleInstanceExistingInstanceExits(t *testing.T) {
	lock := &fakeInstanceLock{primary: false}
	if singleInstancePrimary(lock, func([]string, string) { t.Fatal("a later instance ran the focus callback") }) {
		t.Fatal("a later launch ran as a second instance")
	}
	if lock.callback != nil {
		t.Fatal("a later launch registered a callback")
	}
}

func TestSingleInstanceAcquireFailureFallsBackToSoleInstance(t *testing.T) {
	if !singleInstancePrimary(&fakeInstanceLock{err: context.DeadlineExceeded}, nil) {
		t.Fatal("an acquisition error did not fall back to running")
	}
}

// fakeTransferGuard is the quit guard seam: a fixed count or read failure,
// plus how many times the quit consulted it.
type fakeTransferGuard struct {
	count int
	err   error
	calls int
}

func (g *fakeTransferGuard) UnfinishedTransfers() (int, error) {
	g.calls++
	return g.count, g.err
}

// TestQuitAsksBeforeAbandoningUnfinishedTransfers is the acceptance: a quit
// with unfinished Transfers asks first, Cancel aborts while the Transfers stay
// untouched, and Confirm quits.
func TestQuitAsksBeforeAbandoningUnfinishedTransfers(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	guard := &fakeTransferGuard{count: 2}
	graph.manager.SetTransferGuard(guard)
	m := locales.In("en")

	graph.confirmer.answer = false
	if graph.manager.ConfirmQuit() {
		t.Fatal("quit proceeded while the user declined the Transfer prompt")
	}
	if graph.manager.Quitting() {
		t.Fatal("a cancelled quit was remembered as accepted")
	}
	if guard.calls != 1 {
		t.Fatalf("the quit guard was read %d times, want once", guard.calls)
	}
	if guard.count != 2 {
		t.Fatalf("cancelling the quit changed the Transfer count to %d", guard.count)
	}
	if len(graph.confirmer.prompts) != 1 {
		t.Fatalf("prompts = %+v, want one Transfer prompt", graph.confirmer.prompts)
	}
	prompt := graph.confirmer.prompts[0]
	if prompt.Title != m.QuitTransferTitle() ||
		prompt.Message != m.QuitTransferMessage(2) ||
		prompt.Confirm != m.QuitConfirmConfirm() ||
		prompt.Cancel != m.CloseWindowCancel() {
		t.Fatalf("Transfer prompt = %+v, want the localized two-Transfer prompt", prompt)
	}

	graph.confirmer.answer = true
	if !graph.manager.ConfirmQuit() {
		t.Fatal("quit did not proceed after consent")
	}
	if !graph.manager.Quitting() {
		t.Fatal("the accepted quit was not remembered")
	}
	if guard.calls != 2 || len(graph.confirmer.prompts) != 2 {
		t.Fatalf("after consent: guard calls = %d, prompts = %+v", guard.calls, graph.confirmer.prompts)
	}
}

// TestQuitWithoutUnfinishedTransfersIsUnchanged keeps the ordinary quit: no
// prompt and the quit is confirmed immediately.
func TestQuitWithoutUnfinishedTransfersIsUnchanged(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	graph.manager.SetTransferGuard(&fakeTransferGuard{count: 0})

	if !graph.manager.ConfirmQuit() {
		t.Fatal("quit without Transfers did not proceed")
	}
	if !graph.manager.Quitting() {
		t.Fatal("the quit was not remembered")
	}
	if len(graph.confirmer.prompts) != 0 {
		t.Fatalf("prompts = %+v, want none without unfinished Transfers", graph.confirmer.prompts)
	}
}

// TestQuitAsksWhenTheTransferStateCannotBeRead proves the guard fails closed:
// a read error asks instead of quitting silently, and declining keeps the app
// running.
func TestQuitAsksWhenTheTransferStateCannotBeRead(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	graph.manager.SetTransferGuard(&fakeTransferGuard{err: errors.New("unreadable queue")})
	m := locales.In("en")

	graph.confirmer.answer = false
	if graph.manager.ConfirmQuit() {
		t.Fatal("quit proceeded although the Transfer state could not be read")
	}
	if len(graph.confirmer.prompts) != 1 || graph.confirmer.prompts[0].Message != m.QuitTransferUnknown() {
		t.Fatalf("prompts = %+v, want the fail-closed Transfer question", graph.confirmer.prompts)
	}

	graph.confirmer.answer = true
	if !graph.manager.ConfirmQuit() {
		t.Fatal("quit did not proceed after the fail-closed consent")
	}
}

// TestToggleFocusedFullScreenTargetsTheInvokingWindow proves the VNC
// fullscreen action resolves its host at invocation time: a detached window
// takes the toggle instead of the main window, nothing happens once that
// window is gone, and an injected provider is the offscreen seam.
func TestToggleFocusedFullScreenTargetsTheInvokingWindow(t *testing.T) {
	main := &fakeWindow{}
	detached := &fakeWindow{}
	manager := &windowManager{main: main}
	focused := hostWindow(detached)
	manager.focusedWindow = func() hostWindow { return focused }

	manager.ToggleFocusedFullScreen()
	if !detached.fullscreen || main.fullscreen {
		t.Fatalf("detached fullscreen = %v, main = %v; want only the detached window",
			detached.fullscreen, main.fullscreen)
	}
	if !slices.Contains(detached.events, "toggle-fullscreen") || slices.Contains(main.events, "toggle-fullscreen") {
		t.Fatalf("toggle events detached = %v, main = %v; want only detached", detached.events, main.events)
	}

	detached.destroyed = true
	before := len(detached.events)
	manager.ToggleFocusedFullScreen()
	if len(detached.events) != before {
		t.Fatalf("a destroyed window was toggled again: %v", detached.events[before:])
	}
}

// TestDetachedBellClearsOnBlurAndFocus proves a detached bell is acknowledged
// from both focus transitions: a bell that arrives while the window is already
// focused is cleared when the user leaves it, and focusing it still clears a
// bell that arrived while it was in the background.
func TestDetachedBellClearsOnBlurAndFocus(t *testing.T) {
	graph := newWindowGraph(t, nil)
	graph.manager.OpenMain()
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	waitForSurface(t, graph.state, 0)
	snapshot, ok := graph.state.ActiveSnapshot()
	if !ok {
		t.Fatal("the new Tab has no Session")
	}
	if !graph.state.DetachTab(0) {
		t.Fatal("DetachTab returned false")
	}
	tabID := graph.state.DetachedTabIDs()[0]
	window := graph.host.last()
	if window == nil {
		t.Fatal("the detached window was not created")
	}

	graph.state.NoteSessionBell(snapshot.ID)
	graph.state.Flush()
	if info, _ := graph.state.DetachedTabInfo(tabID); !info.Bell {
		t.Fatal("the detached Tab did not record the bell")
	}
	window.Blur()
	if info, _ := graph.state.DetachedTabInfo(tabID); info.Bell {
		t.Fatal("leaving the focused window did not acknowledge the bell")
	}

	graph.state.NoteSessionBell(snapshot.ID)
	graph.state.Flush()
	if info, _ := graph.state.DetachedTabInfo(tabID); !info.Bell {
		t.Fatal("the second bell was not recorded")
	}
	window.hooks.OnFocus()
	if info, _ := graph.state.DetachedTabInfo(tabID); info.Bell {
		t.Fatal("focusing the window did not acknowledge the bell")
	}
}
