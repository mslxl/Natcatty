// Package state owns the main window's shell state: the ordered Tabs, their
// recursive split trees, and the requests the shell makes of the app.
// Window-scoped state lives in ui/<area>/state, as ADR 0006 requires, apart
// from the view that renders it.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	appconnection "github.com/mslxl/natcatty/application/connection"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/application/session/autologin"
	appview "github.com/mslxl/natcatty/application/view"
	appworkspace "github.com/mslxl/natcatty/application/workspace"
	"github.com/mslxl/natcatty/domain/model"
	domainetmodel "github.com/mslxl/natcatty/domain/model/et"
	domoshmodel "github.com/mslxl/natcatty/domain/model/mosh"
	protocolmodel "github.com/mslxl/natcatty/domain/model/protocol"
	domainserial "github.com/mslxl/natcatty/domain/model/serial"
	domaintelnet "github.com/mslxl/natcatty/domain/model/telnet"
	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domainvnc "github.com/mslxl/natcatty/domain/model/vnc"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	uiconnection "github.com/mslxl/natcatty/ui/connection"
	"github.com/mslxl/natcatty/ui/motion"
	uisearch "github.com/mslxl/natcatty/ui/search"
	sessionui "github.com/mslxl/natcatty/ui/session"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/vault/section"
)

// ErrNoSessions reports a shell that was not given a Session service, so it
// cannot open a Tab's Session.
var ErrNoSessions = errors.New("shell: no session service")

// ErrNoActiveTab reports a Pane action taken while no Tab is active.
var ErrNoActiveTab = errors.New("shell: no active Tab")

// ErrNoTextInserter reports a focused Surface that cannot insert text into its
// line editor. The caller must not fall back to typing, which could submit a
// multi-line command.
var ErrNoTextInserter = errors.New("shell: the focused terminal cannot insert text")

// ErrNoViews reports a shell that was not given a View service, so it cannot
// open a View Pane.
var ErrNoViews = errors.New("shell: no view service")

// ErrViewNotPlaced reports a move or duplicate target that no container owns.
// A live View Instance always belongs to exactly one of the five placements.
var ErrViewNotPlaced = errors.New("shell: view instance has no placed surface")

// ErrHostUnavailable reports a restored Pane whose Host is no longer in the
// Vault. The Pane stays in the layout as an error surface so the user can see
// which Session is missing; nothing is invented in its place.
var ErrHostUnavailable = errors.New("shell: restored Host is unavailable")

// ErrUnsupportedHost reports a Host whose protocol or transport this build
// does not support. Connecting fails before a Session is created.
var ErrUnsupportedHost = uiconnection.ErrUnsupportedHost

// ErrSplitUnavailable reports a Pane action the Pane's remote cannot support.
// A VNC Pane splits only when the server gives each Pane its own screen;
// showing one framebuffer in two Panes would be the same desktop twice.
var ErrSplitUnavailable = errors.New("shell: this pane cannot split")

// ScreenSplitter is implemented by a Surface whose remote must provide a screen
// for each Pane before the Tab splits. The shell prepares the remote, then
// opens the new Pane on the returned index.
type ScreenSplitter interface {
	// CanSplit reports whether splitting is still possible. It is optimistic
	// until the remote has refused a multi-screen layout.
	CanSplit() bool
	// ScreenCount is the number of screens the remote currently reports.
	ScreenCount() int
	// PrepareSplit asks the remote for at least count screens.
	PrepareSplit(count int) error
}

// Surface is the content surface a Pane shows: a terminal Session or a plugin
// View. The UI owns it and the
// application owns the transport beneath it; the shell only renders and closes
// it.
type Surface interface {
	View(c *ui.Context) ui.Element
	Close()
}

// ClosePreflight is implemented by a Surface that must run a bounded hook
// before it is destroyed. BeforeClose runs off the UI thread; returning an
// error cancels the close and leaves the Surface and its container untouched.
type ClosePreflight interface {
	BeforeClose(context.Context) error
}

// KeyReleaser is implemented by a Surface that can tell its remote peer to
// release keyboard keys, synthesized modifiers, and pointer buttons the viewer
// last reported down. The shell calls it before a Surface stops rendering:
// switching Tabs, detaching a Pane, or closing it. MyGo does not deliver key-up
// events for a subtree it stops building, so without this seam a held key
// would stay down in the guest.
type KeyReleaser interface {
	ReleaseInput()
}

// BrowserOpener is implemented by a Session surface that can show its Host's
// browser panel. The Vault's "Open host browser" action opens a Session and
// asks the surface for the panel once it exists.
type BrowserOpener interface {
	OpenBrowser() error
}

// BrowserShown is implemented by a Surface whose browser panel is open. The
// panel owns a native webview that cannot be mounted in a second window, so a
// follow or topdown renderer checks this and draws a neutral placeholder
// instead of rendering the Surface elsewhere.
type BrowserShown interface {
	BrowserOpen() bool
}

// SurfaceFactory builds the terminal surface for a Session. The app wires the
// real MyGo terminal; tests wire a fake.
type SurfaceFactory func(*appsession.Session) (Surface, error)

// ViewSurfaceFactory builds the surface for a View Instance. The app wires the
// native UI renderer over the plugin's live UI session; tests wire a fake.
type ViewSurfaceFactory func(*appview.Instance) (Surface, error)

// TerminalFontSetter is implemented by a Surface whose terminal can restyle
// without being recreated. The Settings window uses it to apply the live
// terminal font to open Sessions.
type TerminalFontSetter interface {
	SetTerminalFont(family string, size float32, features []string)
}

// FocusedSurface is implemented by a Surface whose terminal takes the keyboard
// only when its Pane is the focused one. The shell renders every Pane through
// it so a split cannot steal the keyboard from the focused Pane or from
// Compose.
type FocusedSurface interface {
	ViewFocused(c *ui.Context, focused bool) ui.Element
}

// ViewportMotion is implemented by a Surface whose Pane takes part in motion.
// MotionViewport is the room this Pane's live screen last got; PinViewport
// sets the Pane's final room and grid at a layout change, before the Pane's
// own layout reports it, so the event delivers exactly one PTY resize; and
// ReleaseViewport lets the layout's reported room take over again.
type ViewportMotion interface {
	MotionViewport() (w, h float32, ok bool)
	PinViewport(w, h float32)
	ReleaseViewport()
}

// FocusEpochSetter lets a Surface reset its retained live-terminal identity
// when its Tab is shown again after another Tab was active.
type FocusEpochSetter interface {
	SetFocusEpoch(uint64)
}

// WindowFocusNotifier lets a Surface restore its live terminal input after
// the native window regains focus. The notification is edge-triggered by the
// window host, so a terminal does not need to call Focus on every frame.
type WindowFocusNotifier interface {
	NotifyWindowFocus()
}

// TerminalThemeSetter is implemented by a Surface whose terminal can recolor
// without being recreated. The Settings window uses it to apply a color scheme
// to open Sessions.
type TerminalThemeSetter interface {
	SetTerminalTheme(preset domaintheme.TerminalTheme)
}

// TerminalCursorSetter is implemented by a Surface whose terminal can take a
// new cursor shape and blink preference without being recreated. The Settings
// window uses it to apply a cursor change to open Sessions.
type TerminalCursorSetter interface {
	SetTerminalCursor(style domainpreferences.CursorStyle, blink bool)
}

// TerminalCursorAnimationSetter is implemented by a Surface whose terminal can
// take a new cursor animation setting without being recreated.
type TerminalCursorAnimationSetter interface {
	SetTerminalCursorAnimation(a terminal.CursorAnimation)
}

// TextInserter is implemented by a Surface that can put text into its
// terminal's line editor without submitting it. The History surface's Insert
// action uses it so a multi-line command is never typed as several lines.
type TextInserter interface {
	InsertText(text string) error
}

// SuggestionInvalidator is implemented by a Surface whose open autocomplete
// popup must be recomputed after the shared history journal changes.
type SuggestionInvalidator interface {
	InvalidateSuggestions()
}

// HostResolver looks a Host up for restore and for reopening a split. It
// reports false when the Host no longer exists.
type HostResolver func(context.Context, model.HostID) (domainvault.Host, bool)

// ProviderClaims reports whether a provider-owned Host protocol is claimed by
// an enabled plugin. A missing claim fails closed: the shell never substitutes
// a built-in transport for a provider-owned protocol.
type ProviderClaims func(protocol string) bool

// openOutcome is the result of an SSH connection started off the UI thread for
// a new Tab. Outcome fields are written by the dial goroutine and applied on
// the UI thread by Flush.
type openOutcome struct {
	session *appsession.Session
	label   string
	// browser asks Flush to open the new Session's browser panel once its
	// surface exists.
	browser    bool
	descriptor domainworkspace.SessionDescriptor
	startup    StartupInput
	err        error
	// tabID and paneID name the Tab created when the dial started, whose
	// pending Pane the outcome fills. They are empty for an open that creates
	// its Tab only once the Session exists (MCP and serial).
	tabID  model.TabID
	paneID model.PaneID
}

// StartupInput is input a newly opened Session receives once it exists. A
// Snippet run uses it to send the resolved command to every target Host
// without racing the dial; the shell delivers it after the Tab is attached.
type StartupInput struct {
	// Chunks are the exact bytes to send, in order. A nil or empty list sends
	// nothing.
	Chunks [][]byte
	// Delay waits between chunks, matching the Snippet's line-by-line mode.
	Delay time.Duration
}

// Empty reports that there is nothing to send.
func (i StartupInput) Empty() bool { return len(i.Chunks) == 0 }

// paneOutcome is the result of opening the Session behind one Pane that
// already exists in a Tab: a split, a duplicate, or a restore. It identifies
// the Pane rather than its Tab because a Tab can be renamed while the open is
// in flight: reconciling a View's placement re-identifies the Tab, and a Pane
// can even move to another container before its Session arrives. Pane ids are
// unique across every Tab, so they survive both changes.
type paneOutcome struct {
	tabID   model.TabID
	paneID  model.PaneID
	session *appsession.Session
	// restore asks the Pane to reproduce its stored working directory after
	// the Session connects. Restores, splits, and duplicates all carry the
	// source Pane's last known directory.
	restore bool
	// report asks Flush to record this outcome as the window's connection
	// problem, so a failure becomes the pending toast and a success clears
	// it. Only a user retry or reconnect reports: a restore, split, or
	// duplicate keeps its failure in its own Pane, so an unrelated success
	// cannot erase a failure the user has not seen.
	report bool
	err    error
}

// paneProgress is one dial stage queued by the goroutine opening a Pane. Flush
// applies it to the Pane on the UI thread, so a transport goroutine never
// touches workspace state.
type paneProgress struct {
	tabID    model.TabID
	paneID   model.PaneID
	progress appsession.ConnectProgress
}

// State is the main window's shell state. It is mutated only on the UI thread,
// except the lock-protected queues that dial and Session goroutines append to
// and the host-key prompt, which synchronizes itself.
type State struct {
	tabs          []*Tab
	active        int
	nextTabNumber int
	vaultVisible  bool
	// vaultSection is the Vault page the sidebar chose.
	vaultSection section.Section
	// vaultSections is the live host-owned catalog. Status is derived from the
	// plugin manager on read so disable/unload changes never leave a stale row.
	vaultSections func() []domainplugin.VaultSectionEntry
	// vaultPluginSection is the host-owned status page shown for a disabled or
	// unavailable section.
	vaultPluginSection       domainplugin.VaultSectionEntry
	vaultPluginSectionShown  bool
	vaultPluginSectionReason string
	// hostListChord resolves the catalog's host-list toggle for the active
	// scheme and the user's overrides. The shell registers it on the terminal
	// Pane and the Vault list rather than at window scope, so a focused text
	// field keeps the chord. hostListFocusPending asks the Vault list to take
	// the keyboard after the chord shows it, so the same chord can hide it.
	hostListChord        func() (ui.Modifiers, ui.Key, bool)
	hostListFocusPending bool
	// home is the page of the home Tab shown last: the Vault, Logs, or
	// monitoring. Choosing the home Tab returns to it.
	home        HomePage
	vaultView   func(*ui.Context)
	logsVisible bool
	logsView    func(*ui.Context)
	sftpVisible bool
	sftpView    func(*ui.Context)
	// sftpTabShown is the Layout setting that hides the top bar's SFTP Tab.
	sftpTabShown func() bool
	// filesPanel is the SFTP panel Session Tabs open beside their terminal;
	// filesOpen holds what each Tab's open panel browses, and filesShown the
	// target the panel was last pointed at.
	filesPanel *FilesPanel
	filesOpen  map[model.TabID]FilesTarget
	filesShown *FilesTarget
	filesRatio float32
	filesWidth float32
	// autoOpenSidePanel reads the "Open the side panel automatically" setting.
	// It is consulted when a remote Session attaches; without it the panel
	// stays closed until the user opens it.
	autoOpenSidePanel func() bool
	// sideTools are the side panel's tools besides SFTP. sideChosen holds each
	// Tab's chosen one. sideDrawn and sideLast are per renderer: the tool a
	// renderer drew this frame and the one it drew the frame before, so a
	// tool that stops drawing in one window can rest only once no renderer
	// shows it. sideHidden remembers tools already told to rest until a
	// renderer draws them again, so the last two renderers stopping in one
	// frame hide a tool once, not twice.
	sideTools  []SideTool
	sideChosen map[model.TabID]SideToolID
	sideDrawn  map[RenderOwner]SideToolID
	sideLast   map[RenderOwner]SideToolID
	sideHidden map[SideToolID]bool
	// monitorVisible shows the Host monitoring surface. activate reloads Vault
	// Hosts and panel configuration when the surface opens; started panels keep
	// sampling in the background when the user navigates away.
	monitorVisible      bool
	monitorView         func(*ui.Context)
	monitorActivate     func()
	monitorRunningCount func() int
	// editorView renders the internal editor and its conflict, unsaved, and
	// upload-failure prompts above every surface.
	editorView func(*ui.Context)
	// serialView renders the serial connection dialog above every surface.
	// serialRequest opens it from a menu or command.
	serialView    func(*ui.Context)
	serialRequest func()
	requestLocale func(string)
	// brandMark reads the app icon the sidebar shows beside the app's name.
	brandMark func() *ui.Bitmap
	// terminalTheme is the scheme open terminals draw with, for the chrome
	// around them; hasTerminalTheme is false until the app sets one.
	terminalTheme    domaintheme.TerminalTheme
	hasTerminalTheme bool
	requestSettings  func()
	requestRedraw    func()
	sessions         *appsession.Service
	// localShell resolves the custom shell a local Session starts: the argv
	// and whether the configured path was unusable, so the OS login shell
	// opened instead. Nil asks the OS directly.
	localShell   func() (command []string, fallback bool)
	surfaces     SurfaceFactory
	trustPrompt  *sessionui.TrustPrompt
	scriptDialog *sessionui.ScriptDialogHost
	authPrompt   *sessionui.AuthPrompt
	views        *appview.Registry
	viewSurfaces ViewSurfaceFactory
	// providerClaims answers whether a provider-owned protocol is live. Nil
	// keeps every provider-owned Host closed as unavailable.
	providerClaims ProviderClaims
	// pages holds open View Pages keyed by qualified view id. A Page is a
	// singleton slot per view. pageShown is the page visible in the home area,
	// empty while another home page or a work Tab is shown.
	pages     map[string]*pageEntry
	pageShown string
	// asides holds View Instances placed in a side slot, keyed by instance id.
	asides map[string]*asideEntry
	// closePending tracks the close-preflight targets currently in flight so a
	// repeated close of the same View is ignored until Flush resolves it.
	// Mutated only on the UI thread.
	closePending map[string]bool
	// plaintextPrompt asks the user to accept an unencrypted VNC connection
	// before an unrouted Host dials. It is the same prompt the VNC transport
	// factory waits on.
	plaintextPrompt *sessionui.VNCPlaintextPrompt
	grantPrompt     *sessionui.GrantPrompt
	grantPicker     *sessionui.GrantPicker
	// etResumeStore lets the shell clear a saved ET credential pair when no
	// live Session owns it any more: a restored reattach the server refuses as
	// unsupported, or an ET Pane closed while its Session never opened. Nil
	// leaves such stale pairs in place.
	etResumeStore ETResumeStore
	// paneCredentials keeps a Quick Connect Pane's one-shot password encrypted
	// in memory until the Pane closes, so a retry of a failed dial can offer
	// the same credential again. It is never written to the Workspace
	// descriptor or the Vault.
	paneCredentials *appsession.MemCredentialStore

	// workspace persists layout changes and supplies the restore payload.
	workspace   *appworkspace.Service
	resolveHost HostResolver
	// serialAutoLogin resolves a serial profile's expect engine options from
	// its saved credentials. Nil leaves auto-login off.
	serialAutoLogin func(context.Context, domainserial.Config) *autologin.Options
	// telnetAutoLogin resolves a Telnet Host's expect engine options from its
	// saved credentials and the one-shot password of a Quick Connect. Nil
	// leaves auto-login off.
	telnetAutoLogin func(context.Context, domainvault.Host, string) *autologin.Options
	// dynamicTabTitleMode is the live Dynamic tab title setting. Nil keeps the
	// default: dynamic titles for every Session.
	dynamicTabTitleMode func() domainterminal.DynamicTabTitleMode
	// localAutoCloseOnExit is the live Local shell exit setting. Nil keeps
	// the default: a local Tab closes after a normal shell exit.
	localAutoCloseOnExit func() bool
	// motion is the live Pane and Tab motion setting. The motion runtime
	// pulls it at each event, so a preference change reaches an already-open
	// workspace. Nil keeps the defaults: motion enabled.
	motion func() domainpreferences.Motion
	// motionEvent is the latest layout-changing action, with its monotonic
	// sequence. The state records every event even when motion is off; each
	// view decides whether to animate it or warp to the final layout.
	motionEvent motion.Event
	motionSeq   uint64
	// bodyWarpSeq counts layout changes that intentionally record no motion
	// event but must make the body jump to the final layout. The body runtime
	// reads it on every frame: a batch Tab close closes several Tabs with no
	// per-Tab animation, so the whole body warps instead of letting the run
	// already playing finish (ticket 19). A separate sequence keeps the
	// no-event expectations of the motion event stream intact.
	bodyWarpSeq uint64
	// motionUnrendered records, per renderer, that its last frame was skipped
	// by the app's route (the main window drawing its placeholder, an
	// unselected Dropdown route, a hidden Panel). Each renderer consumes its
	// own notice on its next frame and warps, so a view whose events were not
	// on screen never replays them. A fixed array keeps the notice
	// allocation-free on every frame.
	motionUnrendered [motionViewCount]bool
	// detachedMotionUnrendered is motionUnrendered for the detached windows.
	// Every detached window has its own Pane runtime over its own fixed Tab,
	// so MotionView cannot name them: the notice is keyed by the window's Tab
	// ID. Lazily allocated because most sessions open no detached window.
	detachedMotionUnrendered map[model.TabID]bool
	// closing keeps the Surfaces of Panes whose PaneClose event the view has
	// not drawn yet. The view takes one with TakePaneGhost; a newer layout
	// change or the app's shutdown releases any still here, so a delayed
	// surface never leaks.
	closing map[model.PaneID]*PaneGhost
	// closingTabs keeps the whole body of a Tab whose TabClose event the view
	// has not drawn yet. The view takes one with TakeTabGhost; a newer layout
	// change or the app's shutdown releases any still here, so the Tab's
	// Surfaces never leak.
	closingTabs map[model.TabID]*TabGhost
	// hostLabel resolves a Host's current label, so an open Tab follows a Vault
	// rename. Nil falls back to the descriptor's label snapshot.
	hostLabel func(model.HostID) (string, bool)
	// hostActions resolves the generic toolbar actions for the active Host.
	// Nil leaves the Host toolbar empty.
	hostActions func(model.HostID) []HostAction
	// onDetach receives the ID of a Tab that left the main window. Ticket 13
	// owns the detached window itself; the seam keeps ownership explicit.
	onDetach func(model.TabID)
	// onDetachReattached receives the ID of a detached Tab that moved back
	// into the main Workspace, so the composition root can close its window.
	onDetachReattached func(model.TabID)
	// onDetachedClose receives a request from a detached window to close. The
	// composition root owns the window and its close intent.
	onDetachedClose func(model.TabID)
	// detached keeps Tabs whose Sessions stay alive outside the main window.
	detached []*Tab
	// restoring suppresses persistence while a payload is being applied.
	restoring bool

	// pending lists Host labels whose initial dial is still running. It is
	// mutated only on the UI thread.
	pending []string

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	outcomes []openOutcome
	// pendingAdds carries dial-in-progress labels from callers outside the UI
	// thread, such as the external MCP host_open handler. Flush appends them to
	// pending on the UI thread; openOutcome then clears them as usual.
	pendingAdds  []string
	paneOutcomes []paneOutcome
	// connectProgress queues dial stages from the goroutines opening Panes.
	// Flush applies them to the Panes on the UI thread.
	connectProgress []paneProgress
	// startupFailures counts startup deliveries that failed since the last
	// Flush, so a later successful open cannot hide the problem.
	startupFailures int
	// activity queues Session change notifications from Session goroutines.
	// Flush transfers them to the activity markers on the UI thread.
	activity []model.SessionID
	// bells queues remote bells from the viewer goroutine. Flush applies them
	// on the UI thread beside the activity markers.
	bells   []model.SessionID
	problem appconnection.Kind
	// problemErr keeps the last failure's cause so the view can distinguish a
	// missing OpenSSH agent from a missed security key deadline, which share
	// their protocol-level Kind with other failures.
	problemErr error
	// problemToast is the last failure no shell renderer has shown yet. The
	// first renderer to draw takes it and announces it as a toast, so the
	// failure is news once rather than a banner that outlives its attempt.
	problemToast error
	// closeOutcomes carries finished Surface close preflights from their
	// goroutines to Flush, which commits or abandons the close on the UI thread.
	closeOutcomes []closeOutcome

	// Broadcast and compose input state. The Session input hook runs off the
	// UI thread and touches only the fields under inputMu; Tabs and surfaces
	// remain UI-thread state. See input.go.
	inputMu              sync.Mutex
	broadcastPanel       bool
	broadcasting         bool
	broadcastTargets     map[model.SessionID]bool
	broadcastSessions    map[model.SessionID]bool
	broadcastTargetIDs   []model.SessionID
	mainSessionIDs       []model.SessionID
	broadcastResult      appsession.SendResult
	broadcastNotice      int
	composeTargets       map[model.SessionID]bool
	composeExplicit      bool
	composeNotice        int
	composeOpen          bool
	composeDraft         string
	composeTrim          bool
	composeDecodeEscapes bool
	composeLineMode      appsession.ComposeLineMode
	composeSending       bool
	composeReconnecting  bool
	composeConnection    ComposeConnection
	composeBroadcast     bool
	composeResult        appsession.SendResult
	composeSeq           uint64
	composeCancel        context.CancelFunc

	// The compose directory picker. Listings run off the UI thread and write
	// these fields under inputMu; composeDirectorySeq makes a superseded or
	// canceled listing unable to replace a newer one.
	composeDirectory        ComposeDirectorySource
	composeDirectoryOpen    bool
	composeDirectorySession model.SessionID
	composeDirectoryShell   string
	composeDirectoryTracked string
	composeDirectoryPath    string
	composeDirectoryTyped   string
	// composeDirectoryPendingTyped is the resolved path a finished listing
	// wants the editor to show. The listing goroutine writes only this field;
	// the UI thread copies it into composeDirectoryTyped, which is the string
	// the TextInput binds directly and never shares with another goroutine.
	composeDirectoryPendingTyped string
	composeDirectoryRequested    string
	composeDirectoryEntries      []ComposeDirectoryEntry
	composeDirectoryUnknown      bool
	composeDirectoryLoading      bool
	composeDirectoryFailed       bool
	composeDirectoryUnsupported  bool
	composeDirectorySeq          uint64
	composeDirectoryCancel       context.CancelFunc

	// desktopNotice is a non-blocking message for a deep-link or command-line
	// target the app could not open. It is set and read on the UI thread.
	desktopNotice DesktopNotice
	// desktopToast is the target failure no shell renderer has announced yet;
	// the first renderer to draw takes it and shows it as a toast.
	desktopToast DesktopNotice

	// quickConnect is the tab bar's quick-connect dialog. It opens an Unsaved
	// Host Session and never writes to the Vault.
	quickConnect quickConnectState
	// quickConnectJumpHosts lists the Vault Hosts the quick-connect jump
	// chain may borrow. Nil leaves the saved-host picker empty.
	quickConnectJumpHosts func() []domainvault.Host

	// searchState is the Quick Switcher and command palette overlay. A nil
	// state leaves the chords and the overlay out, which test shells use.
	searchState *uisearch.State
}

// Option customizes a State.
type Option func(*State)

// WithLocaleRequest sets the function called when the shell asks the app to
// switch languages. The app wires this to mygo.App.SetLocale.
func WithLocaleRequest(fn func(string)) Option {
	return func(s *State) { s.requestLocale = fn }
}

// WithBrandMark sets the reader of the app icon the home sidebar shows beside
// the app's name, which follows the chosen icon variant. Without it, or while
// it returns nil, the sidebar shows a terminal glyph.
func WithBrandMark(fn func() *ui.Bitmap) Option {
	return func(s *State) { s.brandMark = fn }
}

// BrandMark returns the sidebar's app icon, or nil.
func (s *State) BrandMark() *ui.Bitmap {
	if s.brandMark == nil {
		return nil
	}
	return s.brandMark()
}

// TerminalTheme is the scheme open terminals draw with, if the app set one.
func (s *State) TerminalTheme() (domaintheme.TerminalTheme, bool) {
	return s.terminalTheme, s.hasTerminalTheme
}

// WithSettingsRequest sets the function called when the user opens Settings.
// The app wires this to the singleton Settings window.
func WithSettingsRequest(fn func()) Option {
	return func(s *State) { s.requestSettings = fn }
}

// WithRedrawRequest sets the function called when the layout changes. The app
// wires it to the main window's Invalidate.
func WithRedrawRequest(fn func()) Option {
	return func(s *State) { s.requestRedraw = fn }
}

// WithSessions gives the shell the Session service that opens local shells and
// SSH Sessions, and the factory that builds their terminal surfaces.
func WithSessions(service *appsession.Service, surfaces SurfaceFactory) Option {
	return func(s *State) {
		s.sessions = service
		s.surfaces = surfaces
	}
}

// WithLocalShell supplies the custom shell for local Sessions. command is the
// argv to start; fallback reports that the configured program was unusable,
// so the OS login shell opens and the shell warns. Without this option a local
// Tab asks the transport for the OS login shell.
func WithLocalShell(resolve func() (command []string, fallback bool)) Option {
	return func(s *State) { s.localShell = resolve }
}

// WithSerialAutoLogin gives the shell the resolver that turns a serial
// profile's stored credentials into an expect engine. The resolver reads the
// password from the app's encrypted field-secret store; it returns nil when
// auto-login is off. Without it, serial Sessions open without automation.
func WithSerialAutoLogin(resolve func(context.Context, domainserial.Config) *autologin.Options) Option {
	return func(s *State) { s.serialAutoLogin = resolve }
}

// WithTelnetAutoLogin gives the shell the resolver that turns a Telnet Host's
// Vault login into an expect engine. password is the one-shot credential of a
// Quick Connect, or "" for a saved Host. It returns nil when the Host has no
// login to replay.
func WithTelnetAutoLogin(resolve func(context.Context, domainvault.Host, string) *autologin.Options) Option {
	return func(s *State) { s.telnetAutoLogin = resolve }
}

// WithProviderClaims supplies the live connection-provider claim set. Without
// one, every provider-owned Host protocol fails closed as unavailable; the app
// installs the host's claim lookup because it builds the plugin runtime after
// the shell.
func WithProviderClaims(claims ProviderClaims) Option {
	return func(s *State) { s.providerClaims = claims }
}

// SetProviderClaims installs the live claim set after construction. The app
// calls this once before the event loop starts.
func (s *State) SetProviderClaims(claims ProviderClaims) {
	if s != nil {
		s.providerClaims = claims
	}
}

// WithViews gives the shell the View registry and the factory that builds a
// View Pane's surface. Without both, OpenView reports ErrNoViews.
func WithViews(registry *appview.Registry, surfaces ViewSurfaceFactory) Option {
	return func(s *State) {
		s.views = registry
		s.viewSurfaces = surfaces
	}
}

// ETResumeStore removes a saved ET session pair from the secret store. The app
// backs it with the ET adapter's SecretSessionStore; tests use a fake.
type ETResumeStore interface {
	Delete(ctx context.Context, resumeKey string) error
}

// WithETResumeStore lets the shell clear ET credentials that no live Session
// can clear itself: a stale pair refused by a legacy server during restore, or
// one left by an ET Pane whose Session never opened.
func WithETResumeStore(store ETResumeStore) Option {
	return func(s *State) { s.etResumeStore = store }
}

// WithVault gives the shell the Vault surface. The app wires the real Vault
// view; tests wire a fake.
func WithVault(view func(*ui.Context)) Option {
	return func(s *State) { s.vaultView = view }
}

// WithLogs gives the shell the Logs and History surface. The app wires it;
// tests wire a fake or the real view over a test store.
func WithLogs(view func(*ui.Context)) Option {
	return func(s *State) { s.logsView = view }
}

// WithSFTP gives the shell the SFTP surface. The app wires the real view;
// tests wire a fake. The SFTP state lives in its own package, so the shell
// only renders and shows it.
func WithSFTP(view func(*ui.Context)) Option {
	return func(s *State) { s.sftpView = view }
}

// WithSFTPTabShown supplies the live "Show SFTP tab" setting. Without it the
// Tab is shown.
func WithSFTPTabShown(shown func() bool) Option {
	return func(s *State) { s.sftpTabShown = shown }
}

// WithMonitor gives the shell the Host monitoring surface. activate reloads
// Vault Hosts and panel configuration when the surface opens; runningCount
// reports how many panels are sampling in the background for the sidebar badge.
func WithMonitor(view func(*ui.Context), activate func(), runningCount func() int) Option {
	return func(s *State) {
		s.monitorView = view
		s.monitorActivate = activate
		s.monitorRunningCount = runningCount
	}
}

// WithEditor gives the shell the internal editor overlay. Opening a file still
// goes through the SFTP surface's association; the overlay is mounted here so
// its prompts remain visible above every surface.
func WithEditor(view func(*ui.Context)) Option {
	return func(s *State) { s.editorView = view }
}

// EditorView returns the internal editor overlay, or nil.
func (s *State) EditorView() func(*ui.Context) { return s.editorView }

// WithSerialDialog gives the shell the serial connection dialog. The dialog
// state lives in ui/serial; the shell only renders it and opens it from the
// serial command.
func WithSerialDialog(view func(*ui.Context), request func()) Option {
	return func(s *State) {
		s.serialView = view
		s.serialRequest = request
	}
}

// RequestSerial opens the serial connection dialog. A shell without a serial
// dialog ignores the request.
func (s *State) RequestSerial() {
	if s.serialRequest != nil {
		s.serialRequest()
	}
}

// SerialView returns the serial dialog the app supplied, or nil.
func (s *State) SerialView() func(*ui.Context) { return s.serialView }

// WithSearch gives the shell the Quick Switcher and command palette overlay.
// The app owns the state because it also dispatches the chords and the chosen
// command.
func WithSearch(search *uisearch.State) Option {
	return func(s *State) { s.searchState = search }
}

// SearchState returns the Quick Switcher state, or nil when the shell has no
// overlay.
func (s *State) SearchState() *uisearch.State { return s.searchState }

// WithTrustPrompt gives the shell the host-key prompt to render. The same
// prompt is the SSH connection manager's Prompter.
func WithTrustPrompt(prompt *sessionui.TrustPrompt) Option {
	return func(s *State) { s.trustPrompt = prompt }
}

// WithScriptDialog gives the shell the nct.dialog host to render. The same
// host blocks the script's host call until the user answers.
func WithScriptDialog(dialogs *sessionui.ScriptDialogHost) Option {
	return func(s *State) { s.scriptDialog = dialogs }
}

// ScriptDialog returns the nct.dialog host the app supplied, or nil.
func (s *State) ScriptDialog() *sessionui.ScriptDialogHost { return s.scriptDialog }

// WithAuthPrompt gives the shell the passphrase and keyboard-interactive
// prompt to render. The same prompt is the SSH connection manager's
// AuthPrompter.
func WithAuthPrompt(prompt *sessionui.AuthPrompt) Option {
	return func(s *State) { s.authPrompt = prompt }
}

// WithVNCPlaintextPrompt gives the shell the unencrypted-VNC confirmation to
// render. The same prompt blocks the VNC transport factory after the stream is
// open and the security type is known, before any credential is sent.
func WithVNCPlaintextPrompt(prompt *sessionui.VNCPlaintextPrompt) Option {
	return func(s *State) { s.plaintextPrompt = prompt }
}

// WithGrantPrompt gives the shell the plugin grant consent modal. The same
// prompt is the plugin manager's ConsentPrompter.
func WithGrantPrompt(prompt *sessionui.GrantPrompt) Option {
	return func(s *State) { s.grantPrompt = prompt }
}

// WithGrantPicker gives the shell the plugin exact-resource picker modal. The
// same picker is the plugin manager's ResourcePicker.
func WithGrantPicker(picker *sessionui.GrantPicker) Option {
	return func(s *State) { s.grantPicker = picker }
}

// WithDynamicTabTitleMode supplies the live Dynamic tab title setting. Without
// it the shell follows the default: every Session's title.
func WithDynamicTabTitleMode(mode func() domainterminal.DynamicTabTitleMode) Option {
	return func(s *State) { s.dynamicTabTitleMode = mode }
}

// WithLocalAutoCloseOnExit supplies the live Local shell exit setting. Without
// it the shell uses the default and closes a local shell's Tab after a normal
// exit; a getter that returns false keeps the ended screen instead.
func WithLocalAutoCloseOnExit(enabled func() bool) Option {
	return func(s *State) { s.localAutoCloseOnExit = enabled }
}

// WithMotion supplies the live Pane and Tab motion setting. The motion
// runtime pulls it on every event, so a Settings change applies without
// rebuilding the shell. Without it the shell reports the default motion: on.
func WithMotion(motion func() domainpreferences.Motion) Option {
	return func(s *State) { s.motion = motion }
}

// Motion returns the live Pane and Tab motion preferences. It is a pull
// getter: the view reads it at the event, not once at construction.
func (s *State) Motion() domainpreferences.Motion {
	if s.motion == nil {
		return domainpreferences.Defaults().Appearance.Motion
	}
	return s.motion()
}

// MotionEvent returns the latest layout-changing event and whether the state
// has recorded one. Its Seq is monotonic: a view consumes only the latest
// event it has not seen, so several events between two frames collapse to
// the newest.
func (s *State) MotionEvent() (motion.Event, bool) {
	if s.motionSeq == 0 {
		return motion.Event{}, false
	}
	return s.motionEvent, true
}

// BodyWarpSeq returns the count of layout changes that record no motion event
// but must make the Tab body final on the next frame. A batch Tab close is the
// case: ticket 19 says closing several Tabs warps with no per-Tab animation.
// The value is a change signal, not geometry; reading it on an idle body is a
// no-op.
func (s *State) BodyWarpSeq() uint64 {
	return s.bodyWarpSeq
}

// recordBodyWarp marks a layout change that has no motion event and must not
// animate. It is deliberately not recordMotion: no view may play a per-Tab
// event for it, and the motion event stream keeps its no-event contract.
func (s *State) recordBodyWarp() {
	s.bodyWarpSeq++
}

// recordMotion stamps event with the next sequence and keeps it as the
// latest. The state records events even while motion is off; the view decides
// to warp.
func (s *State) recordMotion(event motion.Event) {
	s.motionSeq++
	event.Seq = s.motionSeq
	if event.At.IsZero() {
		event.At = time.Now()
	}
	s.motionEvent = event
}

// keepPaneGhost retains a closed Pane's Surface for the view's exit ghost.
// The caller has already removed the Pane from its Tab and must not close it
// itself.
func (s *State) keepPaneGhost(id model.PaneID, info PaneInfo, value *pane) {
	if s.closing == nil {
		s.closing = map[model.PaneID]*PaneGhost{}
	}
	s.closing[id] = &PaneGhost{
		ID:   id,
		Info: info,
		release: func() {
			s.closePane(value, false)
		},
	}
}

// TakePaneGhost hands a retained closing Pane to the view, which owns the
// ghost until it calls Release. It reports false when the Pane was closed
// eagerly (motion off) or another view already took it.
func (s *State) TakePaneGhost(id model.PaneID) (*PaneGhost, bool) {
	ghost, ok := s.closing[id]
	if !ok {
		return nil, false
	}
	delete(s.closing, id)
	return ghost, true
}

// ReleasePaneGhosts closes every retained closing Pane that no view took. A
// new layout change supersedes their events, so their ghosts must not outlive
// it. The view calls this when it consumes an event that is not the PaneClose
// that retained them.
func (s *State) ReleasePaneGhosts() {
	for id, ghost := range s.closing {
		delete(s.closing, id)
		ghost.Release()
	}
}

// TakeTabGhost hands a retained closing Tab to the view, which owns the ghost
// until it calls Release. It reports false when the Tab was closed eagerly
// (motion off, a non-current close) or another view already took it.
func (s *State) TakeTabGhost(id model.TabID) (*TabGhost, bool) {
	ghost, ok := s.closingTabs[id]
	if !ok {
		return nil, false
	}
	delete(s.closingTabs, id)
	return ghost, true
}

// ReleaseTabGhosts closes every retained closing Tab that no view took. A
// newer layout change supersedes their events, so the whole body's surfaces
// must not outlive it.
func (s *State) ReleaseTabGhosts() {
	for id, ghost := range s.closingTabs {
		delete(s.closingTabs, id)
		ghost.Release()
	}
}

// TabIndexByID returns the index of the Tab with id in the main window.
func (s *State) TabIndexByID(id model.TabID) (int, bool) {
	_, index := s.tabByID(id)
	return index, index >= 0
}

// WithHostLabel supplies a Host's current label so open Tabs follow a Vault
// rename. The getter runs on the UI thread.
func WithHostLabel(label func(model.HostID) (string, bool)) Option {
	return func(s *State) { s.hostLabel = label }
}

// WithWorkspace gives the shell the Workspace persistence service and the Host
// resolver restore needs. Either may be nil, which disables restore.
func WithWorkspace(service *appworkspace.Service, resolve HostResolver) Option {
	return func(s *State) {
		s.workspace = service
		s.resolveHost = resolve
	}
}

// WithDetachHandler receives a Tab's ID after the Tab leaves the main window.
func WithDetachHandler(fn func(model.TabID)) Option {
	return func(s *State) { s.onDetach = fn }
}

// WithDetachReattachHandler receives a detached Tab's ID after it moves back
// into the main Workspace. The composition root closes that Tab's window.
func WithDetachReattachHandler(fn func(model.TabID)) Option {
	return func(s *State) { s.onDetachReattached = fn }
}

// WithDetachedCloseRequest receives a detached window's close request. The
// composition root prompts for close intent and owns the window lifecycle.
func WithDetachedCloseRequest(fn func(model.TabID)) Option {
	return func(s *State) { s.onDetachedClose = fn }
}

// NewState returns the initial shell state: the Vault is visible and there
// are no work Tabs.
func NewState(opts ...Option) *State {
	ctx, cancel := context.WithCancel(context.Background())
	s := &State{
		active: -1, nextTabNumber: 1, vaultVisible: true, vaultSection: section.Hosts, ctx: ctx, cancel: cancel,
		broadcastTargets:  make(map[model.SessionID]bool),
		broadcastSessions: make(map[model.SessionID]bool),
		composeTargets:    make(map[model.SessionID]bool),
		composeLineMode:   appsession.ComposePaste,
	}
	// A failed key generation must not prevent the shell from starting: the
	// only loss is that a Quick Connect retry cannot reuse the password.
	if credentials, err := appsession.NewMemCredentialStore(); err == nil {
		s.paneCredentials = credentials
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// TrustPrompt returns the host-key prompt the shell renders, or nil.
func (s *State) TrustPrompt() *sessionui.TrustPrompt { return s.trustPrompt }

// GrantPrompt returns the plugin grant consent prompt the shell renders.
func (s *State) GrantPrompt() *sessionui.GrantPrompt { return s.grantPrompt }

// GrantPicker returns the plugin exact-resource picker the shell renders.
func (s *State) GrantPicker() *sessionui.GrantPicker { return s.grantPicker }

// AuthPrompt returns the authentication prompt the shell renders, or nil.
func (s *State) AuthPrompt() *sessionui.AuthPrompt { return s.authPrompt }

// VNCPlaintextPrompt returns the unencrypted-VNC confirmation the shell
// renders, or nil.
func (s *State) VNCPlaintextPrompt() *sessionui.VNCPlaintextPrompt { return s.plaintextPrompt }

// Problem returns the last connection failure, or "" when the last attempt
// succeeded or none has run.
func (s *State) Problem() appconnection.Kind { return s.problem }

// ProblemError returns the last connection failure's cause, or nil after a
// successful attempt.
func (s *State) ProblemError() error { return s.problemErr }

// errStartupUndelivered reports that a new Session's startup input never
// reached it, for example because the Session ended first or a file-transfer
// gate consumed it. It is a window-level failure like a dial failure, so it is
// recorded and announced the same way.
var errStartupUndelivered = errors.New("shell: startup input was not delivered")

// setProblem records a failure and its cause, or clears both. A failure also
// waits to be shown once as a toast; a new attempt clears a toast the window
// has not shown yet, because the failure it would announce is already stale.
func (s *State) setProblem(err error) {
	if err == nil {
		s.problem = ""
		s.problemErr = nil
		s.problemToast = nil
		return
	}
	s.problem = uiconnection.Kind(err)
	s.problemErr = err
	s.problemToast = err
}

// TakeProblemToast consumes the connection failure a shell renderer has not
// shown yet, so one renderer announces it once instead of every frame. A
// shown toast cannot be taken back: it expires on its own.
func (s *State) TakeProblemToast() (error, bool) {
	err := s.problemToast
	if err == nil {
		return nil, false
	}
	s.problemToast = nil
	return err, true
}

// DesktopNotice identifies a deep-link or command-line target failure the
// shell reports. It holds a code, not user-visible text: the view localizes
// it.
type DesktopNotice string

const (
	DesktopNoticeNone               DesktopNotice = ""
	DesktopNoticeInvalidTarget      DesktopNotice = "invalid_target"
	DesktopNoticeUnsupportedTarget  DesktopNotice = "unsupported_target"
	DesktopNoticeLocalShellFallback DesktopNotice = "local_shell_fallback"
)

// SetDesktopNotice records the notice code. Passing DesktopNoticeNone clears
// it, which a successful target open does. A target failure also waits to be
// announced once as a toast: it reports an attempt's outcome, whose banner
// would outlive the attempt. The local-shell fallback stays a banner because
// it names a setting that is still in effect.
func (s *State) SetDesktopNotice(notice DesktopNotice) {
	s.desktopNotice = notice
	switch notice {
	case DesktopNoticeInvalidTarget, DesktopNoticeUnsupportedTarget:
		s.desktopToast = notice
	default:
		s.desktopToast = DesktopNoticeNone
	}
}

// TakeDesktopTargetToast consumes a target failure a shell renderer has not
// announced yet, so one renderer shows it once instead of every frame.
func (s *State) TakeDesktopTargetToast() (DesktopNotice, bool) {
	notice := s.desktopToast
	if notice == DesktopNoticeNone {
		return DesktopNoticeNone, false
	}
	s.desktopToast = DesktopNoticeNone
	return notice, true
}

// DesktopNotice returns the current notice code.
func (s *State) DesktopNotice() DesktopNotice { return s.desktopNotice }

// PendingConnections returns the labels of Hosts whose initial dial has not
// finished. The view renders them as the "connecting" indicator.
func (s *State) PendingConnections() []string {
	return append([]string(nil), s.pending...)
}

func (s *State) clearPending(label string) {
	for i, pending := range s.pending {
		if pending == label {
			s.pending = append(s.pending[:i], s.pending[i+1:]...)
			return
		}
	}
}

// Shutdown cancels pending connections and trust prompts, releases any
// closing Pane or Tab whose ghost no view will draw, and wipes the one-shot
// credentials held for Quick Connect retries. The app calls it on quit,
// before closing Sessions.
func (s *State) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.paneCredentials != nil {
		s.paneCredentials.Wipe()
	}
	s.ReleasePaneGhosts()
	s.ReleaseTabGhosts()
}

// VaultVisible reports whether the main window shows the Vault rather than a
// work Tab.
func (s *State) VaultVisible() bool { return s.vaultVisible }

// VaultView returns the Vault surface the app supplied, or nil.
func (s *State) VaultView() func(*ui.Context) { return s.vaultView }

// VaultSection returns the Vault page the sidebar chose. The Vault surface
// draws it.
func (s *State) VaultSection() section.Section { return s.vaultSection }

// ShowVaultSection shows the Vault at page.
func (s *State) ShowVaultSection(page section.Section) {
	s.vaultSection = page
	s.vaultPluginSectionShown = false
	s.ShowVault()
}

// SetVaultSections installs the readable plugin-section catalog.
func (s *State) SetVaultSections(load func() []domainplugin.VaultSectionEntry) {
	s.vaultSections = load
}

// VaultSections returns the current ordered plugin navigation catalog.
func (s *State) VaultSections() []domainplugin.VaultSectionEntry {
	if s == nil || s.vaultSections == nil {
		return nil
	}
	return s.vaultSections()
}

// ShowVaultPluginSection shows a host-owned status page without opening guest
// code. reason overrides the catalog reason when opening an active View fails.
func (s *State) ShowVaultPluginSection(entry domainplugin.VaultSectionEntry, reason string) {
	s.vaultPluginSection = entry
	s.vaultPluginSectionShown = true
	s.vaultPluginSectionReason = reason
	s.ShowVault()
}

// VaultPluginSection returns the selected host-owned section status page.
func (s *State) VaultPluginSection() (domainplugin.VaultSectionEntry, string, bool) {
	if s == nil || !s.vaultPluginSectionShown {
		return domainplugin.VaultSectionEntry{}, "", false
	}
	if s.vaultSections != nil {
		found := false
		for _, entry := range s.vaultSections() {
			if entry.ID == s.vaultPluginSection.ID {
				s.vaultPluginSection = entry
				found = true
				break
			}
		}
		if !found {
			s.vaultPluginSectionShown = false
			s.vaultSection = section.Hosts
			return domainplugin.VaultSectionEntry{}, "", false
		}
	}
	if s.vaultPluginSection.Status == domainplugin.VaultSectionActive {
		s.vaultPluginSectionShown = false
		s.vaultSection = section.Hosts
		return domainplugin.VaultSectionEntry{}, "", false
	}
	reason := s.vaultPluginSectionReason
	if reason == "" {
		reason = s.vaultPluginSection.Reason
	}
	return s.vaultPluginSection, reason, true
}

// HomePage is one page of the home Tab. The Vault's sidebar lists them beside
// the Vault's own pages.
type HomePage int

const (
	// HomeVault is the Vault at its chosen section.
	HomeVault HomePage = iota
	// HomeLogs is Logs and History.
	HomeLogs
	// HomeMonitor is Host monitoring.
	HomeMonitor
)

// HomeVisible reports whether the home Tab is the visible one: the Vault or
// one of the pages its sidebar lists.
func (s *State) HomeVisible() bool {
	return s.vaultVisible || s.logsVisible || s.monitorVisible
}

// ShowHome shows the home Tab at the page it showed last.
func (s *State) ShowHome() {
	if s.PageVisible() {
		s.RequestRedraw()
		return
	}
	switch s.home {
	case HomeLogs:
		s.ShowLogs()
	case HomeMonitor:
		s.ShowMonitor()
	default:
		s.ShowVault()
	}
}

// WithHostListChord supplies the host-list toggle's effective chord. The app
// resolves it through the dispatcher, so a user rebind reaches the surfaces
// that register it.
func WithHostListChord(chord func() (ui.Modifiers, ui.Key, bool)) Option {
	return func(s *State) { s.hostListChord = chord }
}

// HostListChord returns the effective host-list chord, if the app wired one.
func (s *State) HostListChord() (ui.Modifiers, ui.Key, bool) {
	if s.hostListChord == nil {
		return 0, 0, false
	}
	return s.hostListChord()
}

// ToggleHostList shows the Vault's Host list, or returns to the active work
// Tab when the list is already showing. It is the host-list binding's action
// in the Go port, where the Vault is the host list surface. Hiding needs a
// work Tab to return to; with none the Vault stays, as the only surface there
// is. It reports whether the visible surface changed.
func (s *State) ToggleHostList() bool {
	if s.vaultVisible {
		if s.TabCount() == 0 {
			return false
		}
		s.vaultVisible = false
		s.logsVisible = false
		s.sftpVisible = false
		s.hostListFocusPending = false
		s.RequestRedraw()
		return true
	}
	s.vaultSection = section.Hosts
	// Set the focus request before showing the Vault: the frame the show
	// schedules must already know the list takes the keyboard, so the chord
	// can hide the Vault on its next press.
	s.hostListFocusPending = true
	s.ShowVault()
	return true
}

// ConsumeHostListFocus reports whether the Vault list should take the
// keyboard this frame. ToggleHostList asks for it when the chord shows the
// list, so pressing the chord again hides it without a click.
func (s *State) ConsumeHostListFocus() bool {
	pending := s.hostListFocusPending
	s.hostListFocusPending = false
	return pending
}

// ShowVault makes the Vault the visible surface.
func (s *State) ShowVault() {
	// The work Tab stops rendering, so its focused pane must not leave guest
	// input held.
	s.releaseActiveInput()
	s.home = HomeVault
	s.leaveMonitor()
	s.vaultVisible = true
	s.logsVisible = false
	s.sftpVisible = false
	s.pageShown = ""
	s.RequestRedraw()
}

// LogsVisible reports whether the main window shows Logs and History rather
// than a work Tab.
func (s *State) LogsVisible() bool { return s.logsVisible }

// LogsView returns the Logs surface the app supplied, or nil.
func (s *State) LogsView() func(*ui.Context) { return s.logsView }

// ShowLogs makes the Logs and History surface visible. The work Tab strip
// stays over it, so a user can return to a Session without leaving Logs
// first.
func (s *State) ShowLogs() {
	s.releaseActiveInput()
	s.home = HomeLogs
	s.leaveMonitor()
	s.logsVisible = true
	s.vaultVisible = false
	s.sftpVisible = false
	s.pageShown = ""
	s.RequestRedraw()
}

// SFTPVisible reports whether the main window shows the SFTP surface.
func (s *State) SFTPVisible() bool { return s.sftpVisible }

// SFTPView returns the SFTP surface the app supplied, or nil.
func (s *State) SFTPView() func(*ui.Context) { return s.sftpView }

// SFTPTabShown reports whether the top bar shows the SFTP Tab. It is shown
// unless the Layout setting hides it, as the original's.
func (s *State) SFTPTabShown() bool {
	return s.sftpTabShown == nil || s.sftpTabShown()
}

// ShowSFTP makes the SFTP surface visible. The terminal work Tab strip stays
// over it, so a user can return to a Session without leaving SFTP first.
func (s *State) ShowSFTP() {
	if !s.SFTPTabShown() {
		return
	}
	s.releaseActiveInput()
	s.leaveMonitor()
	s.sftpVisible = true
	s.vaultVisible = false
	s.logsVisible = false
	s.pageShown = ""
	s.RequestRedraw()
}

// MonitorVisible reports whether the main window shows Host monitoring.
func (s *State) MonitorVisible() bool { return s.monitorVisible }

// MonitorView returns the monitoring surface the app supplied, or nil.
func (s *State) MonitorView() func(*ui.Context) { return s.monitorView }

// MonitorRunningCount returns how many monitoring panels are sampling in the
// background, for the Vault sidebar badge.
func (s *State) MonitorRunningCount() int {
	if s.monitorRunningCount == nil {
		return 0
	}
	return s.monitorRunningCount()
}

// ShowMonitor makes the Host monitoring surface visible and refreshes its
// Hosts and configuration. The work Tab strip stays over it like Logs and SFTP.
func (s *State) ShowMonitor() {
	s.releaseActiveInput()
	s.home = HomeMonitor
	s.monitorVisible = true
	s.vaultVisible = false
	s.logsVisible = false
	s.sftpVisible = false
	s.pageShown = ""
	if s.monitorActivate != nil {
		s.monitorActivate()
	}
	s.RequestRedraw()
}

// leaveMonitor hides the monitoring surface. Started panels keep sampling in
// the background until the user stops them or App Lock engages.
func (s *State) leaveMonitor() {
	s.monitorVisible = false
}

// NewTab opens a local shell Session, builds its terminal surface, appends it
// as a work Tab, and makes it active.
func (s *State) NewTab() error { return s.NewTabWithShell("") }

// NewTabWithShell opens a local terminal Tab with a chosen shell, as
// --open-terminal-shell does. An empty shell uses the platform default;
// otherwise it is a program name or executable path. A failed shell start
// returns the error without appending an empty Tab.
func (s *State) NewTabWithShell(shell string) error {
	if s.sessions == nil || s.surfaces == nil {
		return ErrNoSessions
	}
	s.setProblem(nil)
	var command []string
	if s.localShell != nil {
		// A new local Tab re-reads the preference. Clear only this feature's
		// fallback so a fixed path stops warning without hiding an unrelated
		// deep-link problem.
		if s.DesktopNotice() == DesktopNoticeLocalShellFallback {
			s.SetDesktopNotice(DesktopNoticeNone)
		}
		var fallback bool
		command, fallback = s.localShell()
		if fallback {
			s.SetDesktopNotice(DesktopNoticeLocalShellFallback)
		}
	}
	// An explicit shell argument wins over the configured preference.
	if shell != "" {
		command = []string{shell}
	}
	session, err := s.sessions.OpenLocalCommand(context.Background(), command)
	if err != nil {
		return err
	}
	surface, err := s.surfaces(session)
	if err != nil {
		_ = session.Close()
		return err
	}

	tab := s.newTab(TabOptions{AutoTitle: true, Content: domainworkspace.NewSessionPaneDescriptor(
		domainworkspace.SessionDescriptor{
			Kind:  domainworkspace.SessionLocal,
			Label: session.Label(),
		})})
	tab.attachOnlySession(session, surface)
	s.wireScreenLayout(tab)
	s.tabs = append(s.tabs, tab)
	// The new Tab's body enters; a PaneClose or TabClose the view has not
	// drawn yet is superseded.
	s.ReleasePaneGhosts()
	s.ReleaseTabGhosts()
	s.activateTab(len(s.tabs) - 1)
	s.leaveMonitor()
	s.vaultVisible = false
	s.logsVisible = false
	s.sftpVisible = false
	s.recordMotion(motion.Event{Kind: motion.TabOpen, TabID: tab.ID, At: time.Now()})
	s.save()
	s.RequestRedraw()
	return nil
}

// OpenHost starts an SSH Session without blocking the UI thread. Dialing,
// host-key verification, and password authentication can wait on the network
// or on the user's trust decision, so the work runs on its own goroutine and
// its outcome is applied by the next Flush. It returns ErrNoSessions when the
// shell has no Session service.
func (s *State) OpenHost(host domainvault.Host) error {
	return s.openHost(host, StartupInput{}, false)
}

// OpenHostBrowser opens a Host Session and, once its surface exists, opens the
// Session's browser panel. A surface without a browser route leaves the
// terminal running and records the failure the Session view shows.
func (s *State) OpenHostBrowser(host domainvault.Host) error {
	return s.openHost(host, StartupInput{}, true)
}

// OpenHostWithStartup opens a Host Session like OpenHost and sends startup
// once the Session is attached to its Tab. A Snippet run uses this to deliver
// the resolved command to each target Host without racing the connection.
func (s *State) OpenHostWithStartup(host domainvault.Host, startup StartupInput) error {
	return s.openHost(host, startup, false)
}

// openHost is the one connection path: OpenHost, OpenHostWithStartup, and
// OpenHostBrowser differ only in what they do once the Tab is attached.
func (s *State) openHost(host domainvault.Host, startup StartupInput, browser bool) error {
	return s.openHostWithPassword(host, startup, browser, "")
}

// openHostWithPassword is openHost plus a one-shot password for a target that
// has no saved Host, as Quick Connect does. The password stays in memory: it is
// passed to the Session but never stored in the workspace descriptor. jumps is
// the optional ad-hoc jump chain, memory-only exactly like the password.
func (s *State) openHostWithPassword(host domainvault.Host, startup StartupInput, browser bool, password string, jumps ...appsession.Jump) error {
	if s.sessions == nil || s.surfaces == nil {
		return ErrNoSessions
	}
	label := host.Label
	if label == "" {
		label = host.Hostname
	}
	// Resolve the transport before marking the Host pending, so a protocol
	// this build cannot open leaves no connecting label behind. A provider-owned
	// protocol is resolved through the live claim set, never as a built-in.
	plan, err := s.hostSessionPlan(host)
	if err != nil {
		s.setProblem(err)
		return err
	}
	s.setProblem(nil)

	spec := HostSessionSpec(host)
	if plan.kind == appsession.KindPlugin {
		// A provider-backed Host opens only through its own protocol; the
		// Session factory resolves the provider from the registry.
		spec.Kind = appsession.KindPlugin
		spec.Protocol = string(host.Protocol)
	}
	// The one-shot password is never stored in the workspace descriptor; it
	// only travels into this Session's StartSpec and, for an Unsaved Host,
	// into the encrypted in-memory store a retry reads it back from. The jump
	// chain is the same: memory-only, never written to the Workspace or the
	// Vault.
	spec.Password = password
	spec.Jumps = append([]appsession.Jump(nil), jumps...)
	resumeKey, x11 := spec.ResumeKey, spec.X11Forwarding
	// The Tab exists before the dial finishes, so it can be opened while the
	// connection is still starting and its Pane can show the progress.
	descriptor := domainworkspace.SessionDescriptor{
		Kind:           plan.descriptor,
		Label:          label,
		HostID:         host.ID,
		Hostname:       host.Hostname,
		Port:           host.Port,
		Username:       host.Username,
		X11Forwarding:  x11,
		AutoAttachTmux: plan.tmux,
		ResumeKey:      resumeKey,
	}
	tabID, paneID := s.addPendingHostTab(label, descriptor)
	if host.ID == "" && s.paneCredentials != nil {
		// An Unsaved Host's retry has no Vault to read the credential from. Keep
		// the one-shot password encrypted in memory so a retry of a failed dial
		// offers it again; closePane drops it when the Pane leaves the layout.
		if password != "" {
			_ = s.paneCredentials.Set(string(paneID), password)
		}
		// The jump chain is as secret-bearing as the password — a temporary
		// hop carries its own one-shot credential — so it is sealed the same
		// way and the retry redials every hop instead of silently dropping
		// the chain.
		if len(spec.Jumps) > 0 {
			if encoded, err := json.Marshal(spec.Jumps); err == nil {
				_ = s.paneCredentials.Set(jumpChainOwner(paneID), string(encoded))
			}
		}
	}

	ctx := s.ctx
	spec.OnConnectProgress = s.connectProgressReporter(tabID, paneID)
	go func() {
		s.attachAutoLogin(ctx, &spec, host, password)
		session, err := s.sessions.Open(ctx, spec)
		if session != nil && plan.kind == appsession.KindPlugin {
			// Persist the provider's identity and its bounded opaque restore
			// descriptor. The terminal's screen state never enters it.
			descriptor.Provider = session.ProviderID()
			descriptor.Protocol = session.ProviderProtocol()
			descriptor.Restore = session.ProviderRestoreDescriptor()
		}
		s.mu.Lock()
		s.outcomes = append(s.outcomes, openOutcome{
			session:    session,
			label:      label,
			browser:    browser,
			descriptor: descriptor,
			startup:    startup,
			err:        err,
			tabID:      tabID,
			paneID:     paneID,
		})
		s.mu.Unlock()
		s.RequestRedraw()
	}()
	return nil
}

// addPendingHostTab appends a Tab whose one Pane is waiting for the Session its
// dial will produce, and makes it active. The Pane renders the connecting state
// until Flush applies the outcome.
func (s *State) addPendingHostTab(label string, descriptor domainworkspace.SessionDescriptor) (model.TabID, model.PaneID) {
	tab := s.newTab(TabOptions{Label: label, AutoTitle: true, Content: domainworkspace.NewSessionPaneDescriptor(descriptor)})
	paneID := tab.paneIDs()[0]
	tab.panes[paneID].pending = true
	s.tabs = append(s.tabs, tab)
	s.activateTab(len(s.tabs) - 1)
	s.leaveMonitor()
	s.vaultVisible = false
	s.logsVisible = false
	s.sftpVisible = false
	s.save()
	s.RequestRedraw()
	return tab.ID, paneID
}

// OpenHostForMCP opens a real Host Session for an external MCP host_open call.
// Unlike OpenHostWithStartup it waits for the transport, so the caller can
// return the new Session id and grant ownership. The Tab is attached on the
// next Flush, exactly like any other opened Host.
func (s *State) OpenHostForMCP(ctx context.Context, host domainvault.Host) (model.SessionID, error) {
	if s.sessions == nil || s.surfaces == nil {
		return "", ErrNoSessions
	}
	label := host.Label
	if label == "" {
		label = host.Hostname
	}
	// This runs on the external MCP handler goroutine, not the UI thread.
	// Queue the connecting label and let Flush mutate pending.
	s.mu.Lock()
	s.pendingAdds = append(s.pendingAdds, label)
	s.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := s.hostSessionPlan(host)
	if err != nil {
		// Flush records the problem on the UI thread, exactly like a failed
		// background Host open.
		s.mu.Lock()
		s.outcomes = append(s.outcomes, openOutcome{label: label, err: err})
		s.mu.Unlock()
		s.RequestRedraw()
		return "", err
	}
	spec := HostSessionSpec(host)
	if plan.kind == appsession.KindPlugin {
		spec.Kind = appsession.KindPlugin
		spec.Protocol = string(host.Protocol)
	}
	resumeKey, x11 := spec.ResumeKey, spec.X11Forwarding
	s.attachAutoLogin(ctx, &spec, host, "")
	session, err := s.sessions.Open(ctx, spec)
	if err != nil {
		// Flush clears the pending label and records the problem on the UI
		// thread, exactly like a failed background Host open.
		s.mu.Lock()
		s.outcomes = append(s.outcomes, openOutcome{label: label, err: err})
		s.mu.Unlock()
		s.RequestRedraw()
		return "", err
	}
	descriptor := domainworkspace.SessionDescriptor{
		Kind:           plan.descriptor,
		Label:          label,
		HostID:         host.ID,
		Hostname:       host.Hostname,
		Port:           host.Port,
		Username:       host.Username,
		X11Forwarding:  x11,
		AutoAttachTmux: plan.tmux,
		ResumeKey:      resumeKey,
	}
	if plan.kind == appsession.KindPlugin {
		descriptor.Provider = session.ProviderID()
		descriptor.Protocol = session.ProviderProtocol()
		descriptor.Restore = session.ProviderRestoreDescriptor()
	}
	s.mu.Lock()
	s.outcomes = append(s.outcomes, openOutcome{
		session:    session,
		label:      label,
		descriptor: descriptor,
	})
	s.mu.Unlock()
	s.RequestRedraw()
	return session.ID(), nil
}

// HostSessionSpec maps a saved Host onto the shared Session service's start
// spec under the same protocol, capture, tmux, and reconnect rules the main
// shell uses. A window-scoped workspace that opens a Host without adding a
// main Tab (the Dropdown Panel's Quake workspace) uses it, so both paths keep
// one transport mapping.
func HostSessionSpec(host domainvault.Host) appsession.StartSpec {
	return appsession.HostSpec(host)
}

// hostTransportPlan is the transport, restore descriptor kind, endpoint, and
// reconnect policy one saved Host maps onto.
type hostTransportPlan struct {
	kind       appsession.Kind
	descriptor domainworkspace.SessionKind
	telnet     *domaintelnet.Config
	mosh       *domoshmodel.Config
	et         *domainetmodel.Config
	vnc        *domainvnc.SessionConfig
	reconnect  *appsession.ReconnectPolicy
	// tmux carries the Host's opt-in auto-attach setting. Only a plain SSH
	// Session may use it; Mosh and ET keep their own persistence.
	tmux bool
	// unsupported marks a Host whose protocol or transport this build cannot
	// open. Callers fail closed instead of falling through to SSH.
	unsupported bool
}

// hostSessionTransport maps a saved Host's protocol onto the Session
// transport, its restore descriptor, and its reconnect policy. The mapping
// itself lives in the Session service, so the phone composition root starts a
// Host the same way.
func hostSessionTransport(host domainvault.Host) hostTransportPlan {
	if !host.ConnectionSupported() {
		// A removed protocol or unknown transport never dials as SSH.
		return hostTransportPlan{unsupported: true}
	}
	spec := appsession.HostSpec(host)
	plan := hostTransportPlan{
		kind:      spec.Kind,
		telnet:    spec.Telnet,
		mosh:      spec.Mosh,
		et:        spec.ET,
		vnc:       spec.VNC,
		reconnect: spec.Reconnect,
		tmux:      spec.AutoAttachTmux,
	}
	switch spec.Kind {
	case appsession.KindTelnet:
		plan.descriptor = domainworkspace.SessionTelnet
	case appsession.KindMosh:
		plan.descriptor = domainworkspace.SessionMosh
	case appsession.KindET:
		plan.descriptor = domainworkspace.SessionET
	case appsession.KindVNC:
		plan.descriptor = domainworkspace.SessionVNC
	default:
		plan.descriptor = domainworkspace.SessionSSH
	}
	return plan
}

// providerClaimed reports whether a provider owns protocol in this build.
func (s *State) providerClaimed(protocol string) bool {
	return s.providerClaims != nil && s.providerClaims(protocol)
}

// hostSessionPlan selects the transport for a saved Host. A provider-owned
// protocol takes the plugin kind when its provider is claimed, and fails closed
// as unavailable otherwise; the shell never substitutes a built-in transport.
func (s *State) hostSessionPlan(host domainvault.Host) (hostTransportPlan, error) {
	id := protocolmodel.ID(host.Protocol)
	if id == "" {
		// An unsaved or legacy Host without a protocol has always opened as
		// SSH, matching NormalizeDraft's default.
		id = protocolmodel.SSH
	}
	if protocolmodel.ValidProviderID(id) {
		if s.providerClaimed(string(id)) {
			return hostTransportPlan{
				kind:       appsession.KindPlugin,
				descriptor: domainworkspace.SessionPlugin,
			}, nil
		}
		return hostTransportPlan{}, fmt.Errorf("%w: %q", appsession.ErrProviderUnavailable, id)
	}
	if _, ok := protocolmodel.Lookup(id); !ok {
		return hostTransportPlan{}, fmt.Errorf("%w: %q", protocolmodel.ErrInvalidProtocol, id)
	}
	plan := hostSessionTransport(host)
	if plan.unsupported {
		return hostTransportPlan{}, ErrUnsupportedHost
	}
	return plan, nil
}

// attachAutoLogin fills the expect engine for a console transport. A serial
// profile carries its own non-secret rules; a Telnet Host reuses its Vault
// login. Every other Kind authenticates before its shell exists and ignores
// the field. A resolver that finds nothing leaves auto-login off rather than
// failing the connection.
func (s *State) attachAutoLogin(ctx context.Context, spec *appsession.StartSpec, host domainvault.Host, password string) {
	switch spec.Kind {
	case appsession.KindSerial:
		if s.serialAutoLogin != nil && spec.Serial != nil {
			spec.AutoLogin = s.serialAutoLogin(ctx, *spec.Serial)
		}
	case appsession.KindTelnet:
		if s.telnetAutoLogin != nil {
			spec.AutoLogin = s.telnetAutoLogin(ctx, host, password)
		}
	}
}

// OpenSerial opens a serial Session without blocking the UI thread. The
// configuration is validated before the background open, so a malformed port
// or an unsupported setting returns the typed error to the dialog that asked.
// Serial Sessions have no reconnect policy: the original required a manual
// reconnect, and a device that vanished should not be reopened automatically.
func (s *State) OpenSerial(cfg domainserial.Config) error {
	if s.sessions == nil || s.surfaces == nil {
		return ErrNoSessions
	}
	normalized := cfg.Normalized()
	if err := normalized.Validate(); err != nil {
		return err
	}
	label := appsession.SerialLabel(normalized)
	s.setProblem(nil)
	s.pending = append(s.pending, label)

	ctx := s.ctx
	go func() {
		serialConfig := normalized
		spec := appsession.StartSpec{
			Kind:   appsession.KindSerial,
			Label:  label,
			Serial: &serialConfig,
		}
		s.attachAutoLogin(ctx, &spec, domainvault.Host{}, "")
		session, err := s.sessions.Open(ctx, spec)
		s.mu.Lock()
		s.outcomes = append(s.outcomes, openOutcome{
			session: session,
			label:   label,
			descriptor: domainworkspace.SessionDescriptor{
				Kind:   domainworkspace.SessionSerial,
				Label:  label,
				Serial: &serialConfig,
			},
			err: err,
		})
		s.mu.Unlock()
		s.RequestRedraw()
	}()
	return nil
}

// Flush applies connection outcomes that completed since the last frame. The
// view calls it on the UI thread before rendering, so Tabs and their terminal
// surfaces are still built and mutated only there.
func (s *State) Flush() {
	s.refreshWorkingDirectories()

	s.mu.Lock()
	pendingAdds := s.pendingAdds
	s.pendingAdds = nil
	paneOutcomes := s.paneOutcomes
	s.paneOutcomes = nil
	connectProgress := s.connectProgress
	s.connectProgress = nil
	outcomes := s.outcomes
	s.outcomes = nil
	activity := s.activity
	s.activity = nil
	bells := s.bells
	s.bells = nil
	startupFailures := s.startupFailures
	s.startupFailures = 0
	closeOutcomes := s.closeOutcomes
	s.closeOutcomes = nil
	s.mu.Unlock()

	for _, outcome := range closeOutcomes {
		s.applyCloseOutcome(outcome)
	}
	for _, label := range pendingAdds {
		s.pending = append(s.pending, label)
	}
	for _, id := range activity {
		s.applySessionActivity(id)
	}
	for _, id := range bells {
		s.applySessionBell(id)
	}
	for _, update := range connectProgress {
		s.applyPaneProgress(update)
	}
	for _, outcome := range paneOutcomes {
		s.applyPaneOutcome(outcome)
	}
	for _, outcome := range outcomes {
		if outcome.tabID != "" {
			s.applyPendingHostOutcome(outcome)
			continue
		}
		s.clearPending(outcome.label)
		if outcome.err != nil {
			s.setProblem(outcome.err)
			continue
		}
		surface, err := s.surfaces(outcome.session)
		if err != nil {
			_ = outcome.session.Close()
			s.setProblem(err)
			continue
		}
		number := s.nextTabNumber
		descriptor := outcome.descriptor
		descriptor.Number = number
		tab := s.newTab(TabOptions{
			Label:     outcome.label,
			AutoTitle: true,
			Content:   domainworkspace.NewSessionPaneDescriptor(descriptor),
		})
		tab.attachOnlySession(outcome.session, surface)
		s.wireScreenLayout(tab)
		if outcome.browser {
			if opener, ok := surface.(BrowserOpener); ok {
				_ = opener.OpenBrowser()
			}
		}
		s.tabs = append(s.tabs, tab)
		// A Host Tab attached by this frame is a new current Tab; any close
		// the view still had in flight is superseded.
		s.ReleasePaneGhosts()
		s.ReleaseTabGhosts()
		s.activateTab(len(s.tabs) - 1)
		s.autoOpenFilesOnConnect(tab.ID, outcome.session, outcome.label)
		s.leaveMonitor()
		s.vaultVisible = false
		s.logsVisible = false
		s.sftpVisible = false
		s.setProblem(nil)
		s.recordMotion(motion.Event{Kind: motion.TabOpen, TabID: tab.ID, At: time.Now()})
		s.save()
		if !outcome.startup.Empty() {
			// Line-by-line delivery waits between chunks, so it cannot run on
			// the UI thread. The Session and its transport already exist.
			go s.deliverStartup(outcome.session.ID(), outcome.startup)
		}
	}
	// Startup delivery failures belong to Sessions opened in earlier frames.
	// Apply them after the open outcomes, whose success path clears problem,
	// so one failed delivery stays visible even when another Tab attached.
	// setProblem also queues the toast, so the failure is announced rather
	// than only recorded.
	if startupFailures > 0 {
		s.setProblem(errStartupUndelivered)
	}
	// A tmux detach ends the local wrapper cleanly while the remote session
	// keeps running, and an ordinary local shell exit may close its Tab by
	// setting. Removing the Pane here, on the UI thread, keeps closing a Tab
	// away from Session goroutines.
	s.closeEndedSessions()
	// Tabs and Panes may have changed; keep the input-thread broadcast
	// recipient snapshot exact.
	s.refreshBroadcastState()
}

// connectProgressReporter returns the callback a StartSpec reports dial
// stages through. It queues the stage for Flush; a Pane with no ID (an open
// that creates its Tab only once the Session exists) reports nothing.
func (s *State) connectProgressReporter(tabID model.TabID, paneID model.PaneID) func(appsession.ConnectProgress) {
	if paneID == "" {
		return nil
	}
	return func(progress appsession.ConnectProgress) {
		s.mu.Lock()
		s.connectProgress = append(s.connectProgress, paneProgress{
			tabID: tabID, paneID: paneID, progress: progress,
		})
		s.mu.Unlock()
		s.RequestRedraw()
	}
}

// applyPaneProgress appends one stage to a Pane that is still opening. A Pane
// that already finished or was closed ignores a late stage.
func (s *State) applyPaneProgress(update paneProgress) {
	tab, _ := s.tabByAnyID(update.tabID)
	if tab == nil {
		return
	}
	value, ok := tab.panes[update.paneID]
	if !ok || !value.pending {
		return
	}
	content := value.sessionContent()
	if content == nil {
		return
	}
	content.progress = appsession.AppendConnectProgress(content.progress, update.progress)
}

// applyPendingHostOutcome fills the Pane of a Tab created before its dial
// finished. A failure leaves the Tab in place: its Pane shows the localized
// problem and offers a reconnect instead of the Tab disappearing under the
// user.
func (s *State) applyPendingHostOutcome(outcome openOutcome) {
	value := s.findPendingPane(outcome.tabID, outcome.paneID)
	if value == nil {
		// The user closed the Pane while the dial was running. Its one-shot
		// Quick Connect credential goes with it.
		if s.paneCredentials != nil {
			s.paneCredentials.Drop(string(outcome.paneID))
		}
		if outcome.session != nil {
			_ = outcome.session.Close()
		}
		return
	}
	content := value.sessionContent()
	if outcome.err != nil {
		value.pending = false
		if content != nil {
			content.progress = nil
		}
		value.err = outcome.err
		s.setProblem(outcome.err)
		s.save()
		return
	}
	surface, err := s.surfaces(outcome.session)
	if err != nil {
		_ = outcome.session.Close()
		value.pending = false
		if content != nil {
			content.progress = nil
		}
		value.err = err
		s.setProblem(err)
		s.save()
		return
	}
	if content != nil {
		content.session = outcome.session
		// The provider's identity and opaque restore descriptor are known
		// only once the Session exists, so the Pane adopts them from the
		// outcome; the rest of the descriptor was fixed when the Tab opened.
		content.descriptor.Provider = outcome.descriptor.Provider
		content.descriptor.Protocol = outcome.descriptor.Protocol
		content.descriptor.Restore = outcome.descriptor.Restore
	}
	value.surface = surface
	value.pending = false
	if content != nil {
		content.progress = nil
	}
	value.err = nil
	if tab, _ := s.tabByAnyID(outcome.tabID); tab != nil {
		s.wireScreenLayout(tab)
	}
	s.autoOpenFilesOnConnect(outcome.tabID, outcome.session, outcome.label)
	if outcome.browser {
		if opener, ok := surface.(BrowserOpener); ok {
			_ = opener.OpenBrowser()
		}
	}
	s.setProblem(nil)
	s.save()
	if !outcome.startup.Empty() {
		// Line-by-line delivery waits between chunks, so it cannot run on the
		// UI thread. The Session and its transport already exist.
		go s.deliverStartup(outcome.session.ID(), outcome.startup)
	}
}

// findPendingPane finds the Pane whose dial produced the outcome. The Tab
// recorded at open time is the first place to look, but the Pane may have been
// moved to another Tab or into a detached window while the dial ran, and its
// identity — not its old Tab — is what survives such a move.
func (s *State) findPendingPane(tabID model.TabID, paneID model.PaneID) *pane {
	if tab, _ := s.tabByAnyID(tabID); tab != nil {
		if value := paneInTab(tab, paneID); value != nil {
			return value
		}
	}
	for _, tab := range s.tabs {
		if value := paneInTab(tab, paneID); value != nil {
			return value
		}
	}
	for _, tab := range s.detached {
		if value := paneInTab(tab, paneID); value != nil {
			return value
		}
	}
	return nil
}

// paneInTab returns the Tab's Pane by identity, but only while the Tab's tree
// still shows it, so a stale map entry is not mistaken for a live Pane.
func paneInTab(tab *Tab, paneID model.PaneID) *pane {
	if tab == nil {
		return nil
	}
	value, ok := tab.panes[paneID]
	if !ok || !domainworkspace.ContainsPane(tab.Root, paneID) {
		return nil
	}
	return value
}

// deliverStartup sends a new Session's startup input off the UI thread and
// queues a failure for the next Flush.
func (s *State) deliverStartup(id model.SessionID, startup StartupInput) {
	result := s.sessions.SendChunks([]model.SessionID{id}, startup.Chunks, startup.Delay)
	if result.Complete() {
		return
	}
	s.mu.Lock()
	s.startupFailures++
	s.mu.Unlock()
	s.RequestRedraw()
}

// RequestRedraw asks the app to redraw the shell.
func (s *State) RequestRedraw() {
	if s.requestRedraw != nil {
		s.requestRedraw()
	}
}

// RequestLocale asks the app to show the language of tag.
func (s *State) RequestLocale(tag string) {
	if s.requestLocale != nil {
		s.requestLocale(tag)
	}
}

// RequestSettings asks the app to show the singleton Settings window.
func (s *State) RequestSettings() {
	if s.requestSettings != nil {
		s.requestSettings()
	}
}
