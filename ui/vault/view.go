// Package vault renders the Vault surface: the Host list, the Host editor,
// and the delete confirmation. It resolves localized text; the state package
// holds behavior and never contains user-visible strings.
package vault

import (
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	appvault "github.com/mslxl/natcatty/application/vault"
	domainconn "github.com/mslxl/natcatty/domain/connection"
	modelterminal "github.com/mslxl/natcatty/domain/model/terminal"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainbackup "github.com/mslxl/natcatty/domain/vaultbackup"
	uiforwarding "github.com/mslxl/natcatty/ui/forwarding"
	"github.com/mslxl/natcatty/ui/hostform"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uimotion "github.com/mslxl/natcatty/ui/motion"
	uisearch "github.com/mslxl/natcatty/ui/search"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/vault/section"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

// Option customizes the Vault surface.
type Option func(*options)

type options struct {
	forwarding *uiforwarding.State
	search     *uisearch.State
	section    func() section.Section
	// localTerminal and serial open a local terminal and the serial dialog
	// from the Hosts page's toolbar, as the original's Terminal and Serial.
	localTerminal func()
	serial        func()
	// layout reads the persisted Vault layout (view mode, sort, sections) and
	// updateLayout writes one preference. Without them the page uses the
	// defaults and keeps changes in memory.
	layout       func() domainpreferences.Layout
	updateLayout func(func(*domainpreferences.Layout))
	// openSFTP opens the dual-pane SFTP surface for a Host; enabled hides the
	// action while the SFTP tab is turned off.
	openSFTP    func(domainvault.Host)
	sftpEnabled func() bool
	// openBrowser opens a Host's browser panel. It needs a Session, which the
	// shell opens for the Host first.
	openBrowser func(domainvault.Host)
	// copyText writes to the clipboard. The app leaves it at the platform
	// clipboard; tests inject a recorder, because the platform clipboard needs
	// a running main loop.
	copyText func(string)
	// hostListChord resolves the host-list toggle for the active scheme and
	// the user's overrides, hostListToggle shows or hides the Vault, and
	// hostListFocus reports whether the list should take the keyboard this
	// frame. The chord is registered on the list itself, so the search field
	// above it keeps the key for typing.
	hostListChord  func() (ui.Modifiers, ui.Key, bool)
	hostListToggle func() bool
	hostListFocus  func() bool
	// motion reads the live appearance motion setting, so the Vault's side
	// editors follow the same switches and speed as Pane motion.
	motion func() domainpreferences.Motion
	// hostActions and hostItems supply the contribution-driven context
	// actions and tree children for one Host. The Vault only renders them and
	// calls Run; it never interprets their target.
	hostActions func(domainvault.Host) []HostContribution
	hostItems   func(domainvault.Host) []HostContribution
}

// WithHostListToggle installs the host-list toggle on the list. The shortcut
// is scoped to the list's focus subtree rather than the whole Vault, so a
// focused text field keeps the chord. focus is asked once after the chord
// shows the list, which lets the same chord hide it again.
func WithHostListToggle(chord func() (ui.Modifiers, ui.Key, bool),
	toggle func() bool, focus func() bool) Option {
	return func(o *options) {
		o.hostListChord = chord
		o.hostListToggle = toggle
		o.hostListFocus = focus
	}
}

// WithMotion gives the Vault the live motion setting, so the side editors'
// drawer follows the user's switches and speed.
func WithMotion(get func() domainpreferences.Motion) Option {
	return func(o *options) { o.motion = get }
}

// HostContribution is one resolved host action or Hosts-tree child. Label,
// Icon, and Enabled are host-rendered; Run routes the declared command or
// View target.
type HostContribution struct {
	ID      string
	Label   string
	Icon    string
	Enabled bool
	Run     func()
}

// WithHostActions adds the plugin host actions to every Host menu.
func WithHostActions(actions func(domainvault.Host) []HostContribution) Option {
	return func(o *options) { o.hostActions = actions }
}

// WithHostItems adds the plugin host items under every Host in the tree view.
func WithHostItems(items func(domainvault.Host) []HostContribution) Option {
	return func(o *options) { o.hostItems = items }
}

func (o options) actionsFor(host domainvault.Host) []HostContribution {
	if o.hostActions == nil {
		return nil
	}
	return o.hostActions(host)
}

func (o options) itemsFor(host domainvault.Host) []HostContribution {
	if o.hostItems == nil {
		return nil
	}
	return o.hostItems(host)
}

// WithClipboard overrides where the Host actions write copied text.
func WithClipboard(write func(string)) Option {
	return func(o *options) { o.copyText = write }
}

// WithOpenSFTP lets a Host card open the dual-pane SFTP surface. enabled is
// read every frame so the "Show SFTP tab" setting also hides the action.
func WithOpenSFTP(open func(domainvault.Host), enabled func() bool) Option {
	return func(o *options) {
		o.openSFTP = open
		o.sftpEnabled = enabled
	}
}

// WithOpenBrowser lets a Host card open the Host's browser panel.
func WithOpenBrowser(open func(domainvault.Host)) Option {
	return func(o *options) { o.openBrowser = open }
}

// layout returns the current Vault layout, or its defaults when the host app
// did not wire preferences.
func (o options) currentLayout() domainpreferences.Layout {
	if o.layout != nil {
		return o.layout()
	}
	return domainpreferences.Defaults().Layout
}

// setLayout records one change to the Vault layout, if anything can store it.
func (o options) setLayout(change func(*domainpreferences.Layout)) {
	if o.updateLayout != nil {
		o.updateLayout(change)
	}
}

// WithLayout gives the Hosts page the persisted layout and a way to change
// it, so the view and sort switches survive a restart.
func WithLayout(get func() domainpreferences.Layout, update func(func(*domainpreferences.Layout))) Option {
	return func(o *options) {
		o.layout = get
		o.updateLayout = update
	}
}

// WithLocalTerminal puts a Terminal button on the Hosts page that calls open.
func WithLocalTerminal(open func()) Option {
	return func(o *options) { o.localTerminal = open }
}

// WithSerial puts a Serial button on the Hosts page that calls open.
func WithSerial(open func()) Option {
	return func(o *options) { o.serial = open }
}

// WithForwarding embeds the Port Forwarding Rule list and editor in the Vault.
func WithForwarding(s *uiforwarding.State) Option {
	return func(o *options) { o.forwarding = s }
}

// WithSection draws only the Vault page page returns each frame, as the
// shell's sidebar chooses it. Without it the Vault draws every family on one
// page.
func WithSection(page func() section.Section) Option {
	return func(o *options) { o.section = page }
}

// withSearch injects the search state. In-package tests use it to type into
// the field through the state; the app leaves it nil and the Vault owns one.
func withSearch(s *uisearch.State) Option {
	return func(o *options) { o.search = s }
}

// surface names what the Vault is showing: the list or one editor.
type surface int

const (
	surfaceList surface = iota
	surfaceForwarding
	surfaceHost
	surfaceKey
	surfaceIdentity
	surfaceGroup
	surfaceProxy
	surfaceNetwork
	surfaceSnippetRun
	surfaceSnippet
	surfaceSnippetPackage
	surfaceNote
	surfaceNoteView
	surfaceNoteGroup
	surfaceImport
	surfaceExport
	surfaceBackups
)

// scrolls keeps the list and editor scroll offsets apart. They share one
// layout slot, so without separate state an editor opened while the list is
// scrolled down would start at the list's offset instead of its top. It also
// tracks the surface change itself, which tells an editor opening that its
// own content starts fresh.
type scrolls struct {
	list   ui.ScrollState
	editor ui.ScrollState
	viewer ui.ScrollState
	last   surface
	// justOpened is set for the frame an editor opens. A text area starts with
	// its caret at the end of its value, which would scroll a long Note's
	// source there, so the Note editor puts the caret and the view back at the
	// start once per open.
	justOpened            bool
	sideEditorWidth       float32
	sideEditorResizing    bool
	sideEditorWindowWidth float32
	hostSections          hostEditorSections
}

// trackEditor resets the editor offset whenever a different editor opens, so
// every editor starts at its top even after the list or a previous editor was
// scrolled.
func (p *scrolls) trackEditor(now surface) {
	p.justOpened = now != p.last && now != surfaceList
	if p.justOpened {
		p.editor.X, p.editor.Y = 0, 0
		p.viewer.X, p.viewer.Y = 0, 0
		p.hostSections = hostEditorSections{}
	}
	p.last = now
}

// editorSurface returns the editor the Vault is showing, or the list.
func editorSurface(s *vaultstate.State, forwarding *uiforwarding.State) surface {
	switch {
	case forwarding != nil && forwarding.Editing():
		return surfaceForwarding
	case s.ImportOpen():
		return surfaceImport
	case s.ExportOpen():
		return surfaceExport
	case s.BackupsOpen():
		return surfaceBackups
	case s.SnippetRunOpen():
		return surfaceSnippetRun
	case s.ViewingNote():
		return surfaceNoteView
	case s.Editing():
		return surfaceHost
	case s.EditingKey():
		return surfaceKey
	case s.EditingIdentity():
		return surfaceIdentity
	case s.EditingGroup():
		return surfaceGroup
	case s.EditingProxyProfile():
		return surfaceProxy
	case s.EditingNetworkProfile():
		return surfaceNetwork
	case s.EditingSnippetPackage():
		return surfaceSnippetPackage
	case s.EditingSnippet():
		return surfaceSnippet
	case s.EditingNoteGroup():
		return surfaceNoteGroup
	case s.EditingNote():
		return surfaceNote
	default:
		return surfaceList
	}
}

// View returns the Vault surface.
func View(s *vaultstate.State, opts ...Option) func(*ui.Context) {
	var configured options
	for _, opt := range opts {
		opt(&configured)
	}
	if configured.copyText == nil {
		configured.copyText = mygo.Clipboard.WriteText
	}
	if configured.layout == nil {
		fallback := domainpreferences.Defaults().Layout
		configured.layout = func() domainpreferences.Layout { return fallback }
		configured.updateLayout = func(change func(*domainpreferences.Layout)) { change(&fallback) }
	}
	if configured.motion == nil {
		configured.motion = func() domainpreferences.Motion {
			return domainpreferences.Defaults().Appearance.Motion
		}
	}
	var positions scrolls
	var at browse
	// The Vault's inline search survives frames with the view; its records
	// read the live Vault state each build.
	search := configured.search
	if search == nil {
		search = newVaultSearch(s)
	}
	return func(c *ui.Context) {
		// Test connection attempts complete off the UI thread.
		s.FlushTests()
		// The OpenSSH agent probe completes off the UI thread.
		s.FlushSecurityKeys()
		// A host-key trust decision persists off the UI thread and marks the
		// Known Host list stale; apply it here, on the UI thread.
		s.FlushKnownHosts()
		// A sync-applied cloud copy rewrites the Vault families off the UI
		// thread; apply the stale flag here so the lists refresh in this
		// frame. An open editor form is left intact.
		s.FlushLists()
		// Network Providers report phase and node identity from their dial
		// goroutine; publish the queued statuses before drawing the list.
		s.FlushNetworkProviderStatus()
		if configured.forwarding != nil {
			// Runtime status arrives on the forwarding manager's goroutine;
			// apply it on the UI thread before rendering.
			configured.forwarding.Flush()
		}

		m := locales.In(c.Locale())
		t := c.Theme()

		current := editorSurface(s, configured.forwarding)
		positions.trackEditor(current)

		content := ui.Column(c).Fill().Grow(1).Gap(12)
		content.Children(func() {
			switch current {
			case surfaceForwarding:
				uiforwarding.Editor(c, configured.forwarding, &positions.editor)
			case surfaceHost, surfaceGroup:
				sideEditorSurface(c, s, configured, search, &at, m, t, &positions, content.Bounds().W, current)
			case surfaceKey:
				keyEditor(c, s, m, t, &positions.editor)
			case surfaceIdentity:
				identityEditor(c, s, m, t, &positions.editor)
			case surfaceProxy:
				proxyEditor(c, s, m, t, &positions.editor)
			case surfaceNetwork:
				networkEditor(c, s, m, t, &positions.editor)
			case surfaceSnippetRun:
				snippetRunEditor(c, s, m, t, &positions.editor)
			case surfaceSnippet:
				snippetEditor(c, s, m, t, &positions.editor)
			case surfaceSnippetPackage:
				snippetPackageEditor(c, s, m, t, &positions.editor)
			case surfaceNote:
				noteEditor(c, s, m, t, &positions.editor, positions.justOpened)
			case surfaceNoteView:
				noteViewer(c, s, m, t, &positions.viewer)
			case surfaceNoteGroup:
				noteGroupEditor(c, s, m, t, &positions.editor)
			case surfaceImport:
				importPanel(c, s, m, t, &positions.editor)
			case surfaceExport:
				exportPanel(c, s, m, t, &positions.editor)
			case surfaceBackups:
				backupPanel(c, s, m, t, &positions.editor)
			default:
				hostListSurface(c, s, configured, search, vaultPage(configured), &at, m, t, &positions)
			}
		})
	}
}

// vaultPage is the section the shell's sidebar selected, or every family
// when the Vault stands alone.
func vaultPage(configured options) section.Section {
	page := section.All
	if configured.section != nil {
		page = configured.section()
	}
	return page
}

const (
	defaultSideEditorWidth = 440
	minSideEditorWidth     = 350
	maxSideEditorWidth     = 640
	minHostListWidth       = 360
	sideEditorDividerWidth = 6
)

type hostEditorSections struct {
	routing, files, notesAndStartup, advanced bool
}

func sideEditorSurface(c *ui.Context, s *vaultstate.State, configured options,
	search *uisearch.State, at *browse, m locales.Messages, t *ui.Theme, positions *scrolls,
	contentWidth float32, screen surface) {
	window, _ := c.Size()
	if window != positions.sideEditorWindowWidth || contentWidth <= 0 {
		positions.sideEditorWindowWidth = window
		c.Invalidate()
	}
	available := contentWidth - minHostListWidth - sideEditorDividerWidth
	if available < minSideEditorWidth {
		positions.sideEditorResizing = false
		sideEditorBody(c, s, m, t, positions, screen, 0)
		return
	}
	preferred := positions.sideEditorWidth
	if !positions.sideEditorResizing {
		preferred = float32(configured.currentLayout().HostEditorWidth)
	}
	if preferred == 0 {
		preferred = defaultSideEditorWidth
	}
	width := min(max(preferred, minSideEditorWidth), maxSideEditorWidth, available)
	setting := configured.motion()
	ui.Row(c).Fill().Grow(1).MinHeight(0).Children(func() {
		listMotion := ui.ElementTransition{Duration: sideEditorOpenDuration(setting), Ease: ui.EaseOut, Width: true}
		if positions.sideEditorResizing {
			listMotion.Duration = -1
		}
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().
			Transition(listMotion).
			Children(func() {
				list(c, s, configured, search, vaultPage(configured), at, m, t, &positions.list)
			})
		drawer := ui.Row(c).Width(width + sideEditorDividerWidth).FillHeight().Shrink(0).MinWidth(0).Clip().ZIndex(1)
		drawer.Transition(sideEditorPanelTransition(setting))
		drawer.Children(func() {
			edge := ui.Box(c.Key("vault-editor-divider")).Width(sideEditorDividerWidth).FillHeight().Shrink(0).
				Cursor(ui.CursorResizeColumn).Label(m.VaultHostEditorResize())
			if edge.Hovered() || edge.Dragging() {
				edge.Background(t.Accent.Alpha(0.24))
			}
			if dx, _, held := edge.Dragged(); held && dx != 0 {
				positions.sideEditorWidth = min(max(width-dx, minSideEditorWidth), maxSideEditorWidth, available)
				positions.sideEditorResizing = true
				c.Invalidate()
			}
			if _, _, ended := edge.DragEnded(); ended && positions.sideEditorResizing {
				positions.sideEditorResizing = false
				configured.setLayout(func(layout *domainpreferences.Layout) {
					layout.HostEditorWidth = int(positions.sideEditorWidth)
				})
				c.Invalidate()
			}
			sideEditorBody(c, s, m, t, positions, screen, width)
		})
	})
}

// sideEditorBody draws the editor the wide panel holds. The Host and Host Group
// editors share the panel's width and scroll state.
func sideEditorBody(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme,
	positions *scrolls, screen surface, width float32) {
	if screen == surfaceGroup {
		groupEditor(c, s, m, t, &positions.editor, width)
		return
	}
	editor(c, s, m, t, &positions.editor, width, &positions.hostSections)
}

// hostListSurface draws the Vault list in the row that a side editor slides
// into. The row exists whether or not an editor is open so the editor's
// entrance has a parent from the previous frame.
func hostListSurface(c *ui.Context, s *vaultstate.State, configured options,
	search *uisearch.State, page section.Section, at *browse, m locales.Messages, t *ui.Theme,
	positions *scrolls) {
	listMotion := ui.ElementTransition{Duration: sideEditorCloseDuration(configured.motion()), Ease: ui.EaseOut, Width: true}
	ui.Row(c).Fill().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().
			Transition(listMotion).
			Children(func() {
				list(c, s, configured, search, page, at, m, t, &positions.list)
			})
	})
}

// sideEditorPanelTransition is the drawer's entrance and exit. The right edge
// stays put while the panel's leading edge travels, so its content keeps its
// final layout and is clipped rather than rewrapped.
func sideEditorPanelTransition(setting domainpreferences.Motion) ui.ElementTransition {
	panel := ui.ElementTransition{
		Duration:     sideEditorOpenDuration(setting),
		Ease:         ui.EaseOut,
		Enter:        &ui.Motion{Collapse: true, XPercent: 100, Opacity: 1},
		Exit:         &ui.Motion{Collapse: true, XPercent: 100, Opacity: 1},
		ExitDuration: sideEditorCloseDuration(setting),
	}
	if !uimotion.Enabled(setting, uimotion.PaneOpen) {
		panel.Enter = nil
	}
	if !uimotion.Enabled(setting, uimotion.PaneClose) {
		panel.Exit = nil
	}
	return panel
}

// sideEditorOpenDuration and sideEditorCloseDuration use the Pane open and
// close durations and the global speed tier. A disabled event plays no time.
func sideEditorOpenDuration(setting domainpreferences.Motion) time.Duration {
	if !uimotion.Enabled(setting, uimotion.PaneOpen) {
		return -1
	}
	return uimotion.ScaleMotion(uimotion.BaseDuration(uimotion.PaneOpen), setting.Speed)
}

func sideEditorCloseDuration(setting domainpreferences.Motion) time.Duration {
	if !uimotion.Enabled(setting, uimotion.PaneClose) {
		return -1
	}
	return uimotion.ScaleMotion(uimotion.BaseDuration(uimotion.PaneClose), setting.Speed)
}

func list(c *ui.Context, s *vaultstate.State, opts options,
	search *uisearch.State, page section.Section, at *browse, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	forwarding := opts.forwarding
	field := func() { searchBar(c, search, m) }
	// The toolbar and banners keep the list's scroll bar gutter, so every
	// row of the page ends on one right edge.
	ui.Column(c).FillWidth().Gap(12).PaddingEnd(scrollbarGutter(t)).Children(func() {
		if page.Shows(section.Hosts) {
			hostsToolbar(c, s, field, opts, at, m, t)
		} else {
			// As on Hosts, the page opens on its toolbar; the sidebar names the
			// page and the section header below names and counts its list.
			field()
		}

		problem(c, s, t)
		secretBanner(c, s, m, t)

		if pending := s.PendingDelete(); pending != "" {
			message := m.VaultHostDeleteConfirmUnknown()
			for _, host := range s.Items() {
				if host.ID == pending {
					message = m.VaultHostDeleteConfirm(host.Label)
					break
				}
			}
			kit.Notice(c, icons.Trash, t.Danger, message, func() {
				if kit.GhostButton(c, "", m.VaultHostCancel()).Clicked() {
					s.CancelDelete()
					c.Invalidate()
				}
				if kit.DangerButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
					_ = s.ConfirmDelete()
					c.Invalidate()
				}
			})
		}

		keyDeleteBanner(c, s, m, t)
		identityDeleteBanner(c, s, m, t)
		groupDeleteBanner(c, s, m, t)
		proxyDeleteBanner(c, s, m, t)
		networkDeleteBanner(c, s, m, t)
		knownHostDeleteBanner(c, s, m, t)
		snippetDeleteBanner(c, s, m, t)
		snippetPackageDeleteBanner(c, s, m, t)
		noteDeleteBanner(c, s, m, t)
		noteGroupDeleteBanner(c, s, m, t)
		noteExportBanner(c, s, m, t)
		importOutcomeBanner(c, s, m, t)
		exportOutcomeBanner(c, s, m, t)
	})

	// Reserve the overlay scroll bar's gutter so a row's last action does not
	// run under it, as the Settings viewport does.
	listView := ui.Scroll(c).Grow(1).PaddingEnd(scrollbarGutter(t)).TrackScroll(scroll)
	// The host-list chord is scoped to the list: a list row has focus when
	// the user is browsing hosts, while the search field and the editors are
	// text fields outside this subtree and keep the chord for typing.
	if opts.hostListChord != nil {
		if mods, key, ok := opts.hostListChord(); ok && opts.hostListToggle != nil {
			listView.OnShortcut(mods, key, func() { opts.hostListToggle() })
		}
	}
	// After the chord shows the Vault, the list takes the keyboard so the
	// same chord can hide it. A one-shot request, not a steady frame focus,
	// leaves the search field and rows their own focus.
	if opts.hostListFocus != nil && opts.hostListFocus() {
		listView.Focus()
	}
	listView.Children(func() {
		if strings.TrimSpace(search.Query()) != "" {
			vaultSearchResults(c, search, m, t)
			return
		}
		if page.Shows(section.Hosts) {
			hostsPage(c, s, opts, at, m, t, scroll)
		}
		if page.Shows(section.Keychain) {
			keySection(c, s, m, t)
			identitySection(c, s, m, t)
		}
		if page.Shows(section.Proxies) {
			proxySection(c, s, m, t)
		}
		if page.Shows(section.Networks) {
			networkSection(c, s, m, t)
		}
		if page.Shows(section.KnownHosts) {
			knownHostSection(c, s, m, t)
		}
		if page.Shows(section.Snippets) {
			snippetSection(c, s, m, t)
		}
		if page.Shows(section.Notes) {
			notesSection(c, s, m, t)
		}
		if forwarding != nil && page.Shows(section.Forwarding) {
			uiforwarding.Section(c, forwarding)
		}
	})
}

// scrollbarGutter is the width of the overlay scroll bar's track for theme t:
// the thumb (t.ScrollbarWidth DIPs, 6 when unset) plus the 6 DIPs it is inset
// and padded by in MyGo's scrollBars geometry. Reserving it keeps a viewport's
// rows and fields from running under the bar.
func scrollbarGutter(t *ui.Theme) float32 {
	width := t.ScrollbarWidth
	if width <= 0 {
		width = 6
	}
	return width + 6
}

// hostGroupSection is one Host Group, or one group path a Host references
// without a saved group record, and the Hosts directly in it.
type hostGroupSection struct {
	path   string
	group  domainvault.Group
	stored bool
	depth  int
	hosts  []domainvault.Host
}

// groupSections arranges the listed Hosts under their Host Group. A group a
// Host references without a saved record still gets a section, so an implicit
// path never disguises itself as the Vault root. An implicit section is
// inserted below its deepest listed ancestor, which keeps it inside that
// group's subtree instead of after every unrelated root group.
func groupSections(s *vaultstate.State) ([]hostGroupSection, []domainvault.Host) {
	hosts := s.EffectiveItems()
	sections := make([]hostGroupSection, 0, s.GroupCount())
	for _, group := range s.Groups() {
		sections = append(sections, hostGroupSection{
			path: group.Path, group: group, stored: true,
			depth: groupDepth(group.Path),
		})
	}
	var root []domainvault.Host
	for _, host := range hosts {
		path := domainvault.NormalizeGroup(host.Group)
		if path == "" {
			root = append(root, host)
			continue
		}
		at := sectionIndex(sections, path)
		if at < 0 {
			at = implicitSectionIndex(sections, path)
			sections = append(sections, hostGroupSection{})
			copy(sections[at+1:], sections[at:])
			sections[at] = hostGroupSection{path: path, depth: groupDepth(path)}
		}
		sections[at].hosts = append(sections[at].hosts, host)
	}
	return sections, root
}

func sectionIndex(sections []hostGroupSection, path string) int {
	for i, section := range sections {
		if section.path == path {
			return i
		}
	}
	return -1
}

// implicitSectionIndex returns where a section for path belongs: after its
// deepest listed ancestor, or at the end when no listed section contains it.
func implicitSectionIndex(sections []hostGroupSection, path string) int {
	at := len(sections)
	for i, section := range sections {
		if section.path != path && domainvault.IsGroupAtOrBelow(path, section.path) {
			at = i + 1
		}
	}
	return at
}

// groupDepth counts a group path's nesting level, which sets its indent.
func groupDepth(path string) int {
	path = domainvault.NormalizeGroup(path)
	if path == "" {
		return 0
	}
	return strings.Count(path, "/")
}

func groupIndent(depth int) float32 {
	return 8 + float32(depth)*16
}

func groupSummary(s *vaultstate.State, group domainvault.Group, m locales.Messages) []string {
	return []string{m.VaultGroupMemberCount(s.GroupMemberCount(group.Path))}
}

// rootDropTarget accepts a dragged Host and moves it out of every group. It
// stays visible with no groups so a Host can always return to the root, and it
// is tall enough that a dragged row does not hide its label.
func rootDropTarget(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	row := ui.Row(c).FillWidth().Gap(10).Padding(8, 10).Margin(8, 0, 0, 0).Radius(kit.M(c).Radius.Control).
		Border(1, t.Border).AlignItems(ui.Center).TextColor(t.TextMuted)
	if _, over := ui.DragOver[vaultstate.DragPayload](row); over {
		row.Background(t.Accent.Alpha(0.08)).Border(2, t.Accent)
	}
	if drag, dropped := ui.Drop[vaultstate.DragPayload](row); dropped && len(drag.DropHosts()) > 0 {
		s.MoveHostsToGroup(drag.DropHosts(), "")
		c.Invalidate()
	}
	row.Children(func() {
		kit.IconSized(c, icons.LayoutGrid, kit.M(c).Icon.Regular)
		ui.Text(c, m.VaultGroupUngrouped()).FontSize(kit.M(c).Font.Footnote).Grow(1).MinWidth(0)
		ui.Text(c, m.VaultGroupMemberCount(s.RootHostCount())).FontSize(kit.M(c).Font.Footnote)
	})
}

func groupDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteGroup() == "" {
		return
	}
	cancelled, confirmed := kit.ConfirmBar(c, m.VaultGroupDeleteConfirm(s.PendingDeleteGroup()), nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteGroup()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteGroup()
		c.Invalidate()
	}
}

// directProxyChoice is the radio sentinel for an explicit direct connection.
// It never reaches the Vault: rendering translates it into the form's
// DirectProxy flag and an empty ProxyProfileID.
const directProxyChoice = "\x00direct"

func proxyChoiceValue(direct bool, profileID string) string {
	if direct {
		return directProxyChoice
	}
	return profileID
}

func keySection(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	kit.SectionBar(c, m.VaultKeyListTitle(s.KeyCount()), func() {
		if kit.PrimaryButton(c, icons.Plus, m.VaultKeyNew()).Clicked() {
			s.BeginCreateKey()
			c.Invalidate()
		}
	})
	if s.KeyCount() == 0 {
		kit.EmptyHint(c, m.VaultKeyEmpty())
	}
	for _, key := range s.Keys() {
		keyRow(c, s, key, m, t)
	}
}

func keyRow(c *ui.Context, s *vaultstate.State, key domainvault.Key, m locales.Messages, t *ui.Theme) {
	kit.ListRow(c).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, key.Label).Bold()
			ui.Text(c, keySummary(key, m)).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})
		if kit.IconButton(c, icons.Pencil, m.VaultHostEdit()).Clicked() {
			s.BeginEditKey(key.ID)
			c.Invalidate()
		}
		if kit.IconButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
			s.RequestDeleteKey(key.ID)
			c.Invalidate()
		}
	})
}

func keySummary(key domainvault.Key, m locales.Messages) string {
	parts := make([]string, 0, 4)
	if key.Type != "" {
		parts = append(parts, string(key.Type))
	}
	if key.HasPrivateKey {
		parts = append(parts, m.VaultKeyStored())
	}
	if key.HasPassphrase {
		parts = append(parts, m.VaultKeyPassphraseStored())
	}
	if key.Certificate != "" {
		parts = append(parts, m.VaultKeyCertificateStored())
	}
	return strings.Join(parts, " · ")
}

func keyDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteKey() == "" {
		return
	}
	label := ""
	for _, key := range s.Keys() {
		if key.ID == s.PendingDeleteKey() {
			label = key.Label
			break
		}
	}
	message := m.VaultDeleteConfirmUnknown()
	if label != "" {
		message = m.VaultDeleteConfirm(label)
	}
	cancelled, confirmed := kit.ConfirmBar(c, message, nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteKey()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteKey()
		c.Invalidate()
	}
}

func identitySection(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	kit.SectionBar(c, m.VaultIdentityListTitle(s.IdentityCount()), func() {
		if kit.SecondaryButton(c, icons.Plus, m.VaultIdentityNew()).Clicked() {
			s.BeginCreateIdentity()
			c.Invalidate()
		}
	})
	if s.IdentityCount() == 0 {
		kit.EmptyHint(c, m.VaultIdentityEmpty())
	}
	for _, identity := range s.Identities() {
		identityRow(c, s, identity, m, t)
	}
}

func identityRow(c *ui.Context, s *vaultstate.State, identity domainvault.Identity, m locales.Messages, t *ui.Theme) {
	kit.ListRow(c).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, identity.Label).Bold()
			ui.Text(c, identitySummary(identity, m)).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})
		if kit.IconButton(c, icons.Pencil, m.VaultHostEdit()).Clicked() {
			s.BeginEditIdentity(identity.ID)
			c.Invalidate()
		}
		if kit.IconButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
			s.RequestDeleteIdentity(identity.ID)
			c.Invalidate()
		}
	})
}

func identitySummary(identity domainvault.Identity, m locales.Messages) string {
	parts := make([]string, 0, 3)
	if identity.Username != "" {
		parts = append(parts, identity.Username)
	}
	parts = append(parts, identityMethodLabel(identity.AuthMethod, m))
	if identity.HasPassword {
		parts = append(parts, m.VaultHostPasswordStored())
	}
	return strings.Join(parts, " · ")
}

func identityMethodLabel(method domainvault.IdentityAuthMethod, m locales.Messages) string {
	switch method {
	case domainvault.IdentityAuthKey:
		return m.VaultIdentityMethodKey()
	case domainvault.IdentityAuthCertificate:
		return m.VaultIdentityMethodCertificate()
	default:
		return m.VaultIdentityMethodPassword()
	}
}

func identityDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteIdentity() == "" {
		return
	}
	label := ""
	for _, identity := range s.Identities() {
		if identity.ID == s.PendingDeleteIdentity() {
			label = identity.Label
			break
		}
	}
	message := m.VaultDeleteConfirmUnknown()
	if label != "" {
		message = m.VaultDeleteConfirm(label)
	}
	cancelled, confirmed := kit.ConfirmBar(c, message, nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteIdentity()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteIdentity()
		c.Invalidate()
	}
}

func proxySection(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	kit.SectionBar(c, m.VaultProxyListTitle(s.ProxyProfileCount()), func() {
		if kit.PrimaryButton(c, icons.Plus, m.VaultProxyNew()).Clicked() {
			s.BeginCreateProxyProfile()
			c.Invalidate()
		}
	})
	if s.ProxyProfileCount() == 0 {
		kit.EmptyHint(c, m.VaultProxyEmpty())
	}
	for _, profile := range s.ProxyProfiles() {
		proxyRow(c, s, profile, m, t)
	}
}

func proxyRow(c *ui.Context, s *vaultstate.State, profile domainvault.ProxyProfile, m locales.Messages, t *ui.Theme) {
	kit.ListRow(c).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, profile.Label).Bold()
			ui.Text(c, proxySummary(m, profile)).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})
		if kit.IconButton(c, icons.Pencil, m.VaultHostEdit()).Clicked() {
			s.BeginEditProxyProfile(profile.ID)
			c.Invalidate()
		}
		if kit.IconButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
			s.RequestDeleteProxyProfile(profile.ID)
			c.Invalidate()
		}
	})
}

// proxySummary names a profile's type and endpoint for a list row. It never
// includes a credential.
func proxySummary(m locales.Messages, profile domainvault.ProxyProfile) string {
	endpoint := profile.Config.Host
	if endpoint != "" {
		endpoint += ":" + strconv.Itoa(profile.Config.Port)
	}
	switch profile.Config.Type {
	case domainvault.ProxyCommand:
		return m.VaultProxyTypeCommand()
	case domainvault.ProxyHTTP:
		return m.VaultProxySummary(m.VaultProxyTypeHTTP(), endpoint)
	case domainvault.ProxySOCKS5:
		return m.VaultProxySummary(m.VaultProxyTypeSOCKS5(), endpoint)
	default:
		return endpoint
	}
}

func proxyDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteProxyProfile() == "" {
		return
	}
	label := ""
	if profile, ok := s.ProxyProfileByID(s.PendingDeleteProxyProfile()); ok {
		label = profile.Label
	}
	message := m.VaultDeleteConfirmUnknown()
	if label != "" {
		message = m.VaultDeleteConfirm(label)
	}
	cancelled, confirmed := kit.ConfirmBar(c, message, nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteProxyProfile()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteProxyProfile()
		c.Invalidate()
	}
}

func knownHostSection(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	kit.SectionBar(c, m.VaultKnownHostsTitle(s.KnownHostCount()), nil)
	if s.KnownHostCount() == 0 {
		kit.EmptyHint(c, m.VaultKnownHostsEmpty())
	}
	for _, record := range s.KnownHosts() {
		knownHostRow(c, s, record, m, t)
	}
}

func knownHostRow(c *ui.Context, s *vaultstate.State, record domainconn.KnownHost, m locales.Messages, t *ui.Theme) {
	kit.ListRow(c).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, net.JoinHostPort(record.Hostname, strconv.Itoa(record.Port))).Bold()
			detail := record.KeyType + " · " + record.Fingerprint
			if record.IsCertificateAuthority {
				detail = m.VaultKnownHostCertificateAuthority() + " · " + detail
			}
			ui.Text(c, detail).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})
		ui.Text(c, m.VaultKnownHostTrusted()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		if kit.IconButton(c, icons.Trash, m.VaultKnownHostRemove()).Clicked() {
			s.RequestDeleteKnownHost(record.ID)
			c.Invalidate()
		}
	})
}

func knownHostDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteKnownHost() == "" {
		return
	}
	record, ok := s.KnownHostByID(s.PendingDeleteKnownHost())
	if !ok {
		s.CancelDeleteKnownHost()
		return
	}
	endpoint := net.JoinHostPort(record.Hostname, strconv.Itoa(record.Port))
	cancelled, confirmed := kit.ConfirmBar(c, m.VaultKnownHostRemoveConfirm(endpoint), nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteKnownHost()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteKnownHost()
		c.Invalidate()
	}
}

func snippetSection(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	kit.SectionBar(c, m.VaultSnippetListTitle(s.SnippetCount()), func() {
		if kit.SecondaryButton(c, icons.FolderPlus, m.VaultSnippetPackageNew()).Clicked() {
			s.BeginCreateSnippetPackage()
			c.Invalidate()
		}
		if kit.PrimaryButton(c, icons.Plus, m.VaultSnippetNew()).Clicked() {
			s.BeginCreateSnippet()
			c.Invalidate()
		}
	})
	if s.SnippetCount() == 0 && s.SnippetPackageCount() == 0 {
		kit.EmptyHint(c, m.VaultSnippetEmpty())
		return
	}
	for _, pkg := range s.SnippetPackages() {
		snippetPackageRow(c, s, pkg, m, t)
		for _, snippet := range s.SnippetsInPackage(pkg.Path) {
			snippetRow(c, s, snippet, m, t, 1)
		}
	}
	root := s.SnippetsInPackage("")
	if len(root) > 0 {
		ui.Text(c, m.VaultGroupUngrouped()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		for _, snippet := range root {
			snippetRow(c, s, snippet, m, t, 0)
		}
	}
}

func snippetPackageRow(c *ui.Context, s *vaultstate.State, pkg domainvault.SnippetPackage, m locales.Messages, t *ui.Theme) {
	kit.ListRow(c).Wrap().Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, pkg.Path).Bold()
			ui.Text(c, m.VaultSnippetPackageSnippetCount(len(s.SnippetsInPackage(pkg.Path)))).
				FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})
		if kit.IconButton(c, icons.Pencil, m.VaultHostEdit()).Clicked() {
			s.BeginEditSnippetPackage(pkg.Path)
			c.Invalidate()
		}
		if kit.IconButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
			s.RequestDeleteSnippetPackage(pkg.Path)
			c.Invalidate()
		}
	})
}

func snippetRow(c *ui.Context, s *vaultstate.State, snippet domainvault.Snippet, m locales.Messages, t *ui.Theme, indent int) {
	kit.ListRow(c).MarginStart(groupIndent(indent) - 8).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				ui.Text(c, snippet.Label).Bold()
				ui.Column(c).Grow(1)
				if kit.PrimaryButton(c, icons.Play, m.VaultSnippetRunActive()).Clicked() {
					s.BeginSnippetRun(snippet.ID, vaultstate.SnippetDestinationActive)
					c.Invalidate()
				}
				if kit.SecondaryButton(c, "", m.VaultSnippetRunHosts()).Clicked() {
					s.BeginSnippetRun(snippet.ID, vaultstate.SnippetDestinationHosts)
					c.Invalidate()
				}
				if kit.IconButton(c, icons.Pencil, m.VaultHostEdit()).Clicked() {
					s.BeginEditSnippet(snippet.ID)
					c.Invalidate()
				}
				if kit.IconButton(c, icons.Trash, m.VaultHostDelete()).Clicked() {
					s.RequestDeleteSnippet(snippet.ID)
					c.Invalidate()
				}
			})
			tokens := snippetSummary(s, snippet, m)
			tokenRow(c, tokens, t)
		})
	})
}

// snippetSummary names where a Snippet runs and how it is sent, so the list
// answers "will this go to the Session I am looking at?" without opening the
// editor.
func snippetSummary(s *vaultstate.State, snippet domainvault.Snippet, m locales.Messages) []string {
	parts := []string{m.VaultSnippetSummaryTargets(snippetTargetText(s, snippet, m))}
	if count := len(domainvault.ParseSnippetVariables(snippet.Command)); count > 0 {
		parts = append(parts, m.VaultSnippetVariableCount(count))
	}
	if snippet.MultiLineRunMode == domainvault.SnippetRunLineDelay {
		parts = append(parts, m.VaultSnippetLineDelay())
	}
	if snippet.NoAutoRun {
		parts = append(parts, m.VaultSnippetNoAutoRun())
	}
	if len(snippet.Tags) > 0 {
		parts = append(parts, strings.Join(snippet.Tags, ", "))
	}
	return parts
}

func snippetTargetText(s *vaultstate.State, snippet domainvault.Snippet, m locales.Messages) string {
	if snippet.TargetsAllHosts {
		return m.VaultSnippetSummaryAllHosts()
	}
	if !domainvault.SnippetHasRunTargets(snippet) {
		return m.VaultSnippetSummaryNoTargets()
	}
	parts := make([]string, 0, len(snippet.Targets)+len(snippet.TargetGroups))
	for _, path := range snippet.TargetGroups {
		parts = append(parts, path)
	}
	for _, id := range snippet.Targets {
		label := string(id)
		for _, host := range s.Items() {
			if host.ID == id {
				label = host.Label
				break
			}
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, ", ")
}

func snippetDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteSnippet() == "" {
		return
	}
	label := ""
	if snippet, ok := s.SnippetByID(s.PendingDeleteSnippet()); ok {
		label = snippet.Label
	}
	if label == "" {
		s.CancelDeleteSnippet()
		return
	}
	cancelled, confirmed := kit.ConfirmBar(c, m.VaultSnippetDeleteConfirm(label), nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteSnippet()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteSnippet()
		c.Invalidate()
	}
}

func snippetPackageDeleteBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	if s.PendingDeleteSnippetPackage() == "" {
		return
	}
	cancelled, confirmed := kit.ConfirmBar(c, m.VaultSnippetPackageDeleteConfirm(s.PendingDeleteSnippetPackage()),
		nil, m.VaultHostCancel(), m.VaultHostDelete())
	if cancelled {
		s.CancelDeleteSnippetPackage()
		c.Invalidate()
	}
	if confirmed {
		_ = s.ConfirmDeleteSnippetPackage()
		c.Invalidate()
	}
}

func snippetEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.SnippetForm()
	title := m.VaultSnippetFormCreateTitle()
	if form.ID != "" {
		title = m.VaultSnippetFormEditTitle()
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, title).FontSize(kit.M(c).Font.LargeTitle).Bold()

		ui.Form(c, func() {
			kit.FormRow(c, m.VaultSnippetLabel(), func() {
				ui.TextInput(c, &form.Label)
			})
			kit.FormRow(c, m.VaultSnippetCommand(), func() {
				ui.TextArea(c, &form.Command).Height(120)
			}).Description(m.VaultSnippetCommandHint())
			kit.FormRow(c, m.VaultSnippetPackage(), func() {
				ui.TextInput(c, &form.Package).Placeholder("ops/linux")
			}).Description(m.VaultSnippetPackageHint())
			kit.FormRow(c, m.VaultHostTags(), func() {
				ui.TextInput(c, &form.Tags).Placeholder("prod, web")
			})

			ui.Text(c, m.VaultSnippetTargets()).Bold()
			if ui.Checkbox(c, &form.TargetsAllHosts, m.VaultSnippetAllHosts()).Changed() {
				c.Invalidate()
			}
			if !form.TargetsAllHosts {
				ui.Text(c, m.VaultSnippetNoTargetsHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				groups := s.SnippetTargetGroupPaths()
				if len(groups) > 0 {
					ui.Text(c, m.VaultSnippetTargetGroups()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					ui.Row(c).Gap(8).Wrap().Children(func() {
						for _, path := range groups {
							checked := form.TargetGroups[path]
							if ui.Checkbox(c, &checked, path).Changed() {
								form.TargetGroups[path] = checked
								c.Invalidate()
							}
						}
					})
				}
				if s.HostCount() > 0 {
					ui.Row(c).Gap(8).Wrap().Children(func() {
						for _, host := range s.Items() {
							checked := form.TargetHosts[string(host.ID)]
							if ui.Checkbox(c, &checked, host.Label).Changed() {
								form.TargetHosts[string(host.ID)] = checked
								c.Invalidate()
							}
						}
					})
				}
			}

			kit.FormRow(c, m.VaultSnippetRunMode(), func() {
				ui.RadioGroup(c, func() {
					ui.Radio(c, &form.MultiLineRunMode,
						string(domainvault.SnippetRunPaste), m.VaultSnippetRunModePaste())
					ui.Radio(c, &form.MultiLineRunMode,
						string(domainvault.SnippetRunLineDelay), m.VaultSnippetRunModeLineDelay())
				})
			})
			ui.Checkbox(c, &form.NoAutoRun, m.VaultSnippetNoAutoRunLabel())
		})

	})

	problem(c, s, t)
	editorActions(c, func() { _ = s.SaveSnippet() }, s.CancelSnippetEdit, m)
}

func snippetPackageEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.SnippetPackageForm()
	title := m.VaultSnippetPackageFormCreateTitle()
	if form.OriginalPath != "" {
		title = m.VaultSnippetPackageFormEditTitle()
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, title).FontSize(kit.M(c).Font.LargeTitle).Bold()
		ui.Form(c, func() {
			kit.FormRow(c, m.VaultSnippetPackagePath(), func() {
				ui.TextInput(c, &form.Path).Placeholder("ops/linux")
			}).Description(m.VaultSnippetPackagePathHint())
		})
	})

	problem(c, s, t)
	editorActions(c, func() { _ = s.SaveSnippetPackage() }, s.CancelSnippetPackageEdit, m)
}

func snippetRunEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.SnippetRunForm()
	if form == nil {
		return
	}
	label := ""
	if snippet, ok := s.SnippetByID(form.SnippetID); ok {
		label = snippet.Label
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, m.VaultSnippetRunTitle(label)).FontSize(kit.M(c).Font.LargeTitle).Bold()
		destination := m.VaultSnippetRunDestinationActive()
		if form.Destination == vaultstate.SnippetDestinationHosts {
			destination = m.VaultSnippetRunDestinationHosts()
		}
		ui.Text(c, destination).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)

		ui.Form(c, func() {
			for index := range form.Variables {
				variable := &form.Variables[index]
				kit.FormRow(c, m.VaultSnippetRunVariable(variable.Name), func() {
					ui.TextInput(c, &variable.Value)
				})
				if variable.HasDefault {
					ui.Text(c, m.VaultSnippetRunVariableDefault(variable.DefaultValue)).
						FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				}
			}
			ui.Text(c, m.VaultSnippetRunPreview()).Bold()
			ui.Text(c, s.SnippetRunPreview()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		})

		ui.Text(c, m.VaultSnippetVariablesHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	})

	// A run failure must be visible without scrolling, like every editor's
	// save problem.
	snippetRunProblem(c, s, m, t)

	// The run form's primary action is Run, not Save: nothing is persisted here
	// except the remembered variable values, after a successful run.
	ui.Row(c).Gap(8).Children(func() {
		if ui.PrimaryButton(c, m.VaultSnippetRunConfirm()).Clicked() {
			s.ConfirmSnippetRun()
			c.Invalidate()
		}
		if ui.Button(c, m.VaultHostCancel()).Clicked() {
			s.CancelSnippetRun()
			c.Invalidate()
		}
	})
}

func snippetRunProblem(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	problem := s.SnippetRunProblem()
	if problem == vaultstate.ProblemNone {
		return
	}
	if missing := s.SnippetRunMissing(); len(missing) > 0 {
		ui.Text(c, m.VaultSnippetMissingVariables(strings.Join(missing, ", "))).
			TextColor(uitheme.DangerText(t))
	}
	if text := problemText(m, problem); text != "" {
		ui.Text(c, text).TextColor(uitheme.DangerText(t))
	}
}

// secretBanner offers the credential-protection choice when the OS store is
// unavailable, and unlocks a passphrase-wrapped store. Session-only mode is
// stated so the user knows credentials will not survive a restart.
func secretBanner(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	switch s.SecretMode() {
	case appvault.SecretModeUnavailable:
		ui.Column(c).Fill().Padding(12).Gap(8).Background(t.Surface).Children(func() {
			ui.Text(c, m.VaultSecretSetupTitle()).Bold()
			ui.Text(c, m.VaultSecretSetupBody()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
			kit.FormRow(c, m.VaultSecretPassphrase(), func() {
				ui.TextInput(c, s.SecretPassphrase()).Password().Width(260)
			})
			kit.FormRow(c, m.VaultSecretConfirm(), func() {
				ui.TextInput(c, s.SecretConfirmation()).Password().Width(260)
			})
			secretProblem(c, s, t)
			ui.Row(c).Gap(8).Children(func() {
				if ui.PrimaryButton(c, m.VaultSecretUsePassphrase()).Clicked() {
					s.SetSecretPassphrase()
					c.Invalidate()
				}
				if ui.Button(c, m.VaultSecretUseSession()).Clicked() {
					s.UseSessionSecrets()
					c.Invalidate()
				}
			})
		})
	case appvault.SecretModePassphraseLocked:
		ui.Column(c).Fill().Padding(12).Gap(8).Background(t.Surface).Children(func() {
			ui.Text(c, m.VaultSecretLockedTitle()).Bold()
			ui.Text(c, m.VaultSecretLockedBody()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				ui.TextInput(c, s.SecretPassphrase()).Password().Width(260)
				if ui.PrimaryButton(c, m.VaultSecretUnlock()).Clicked() {
					s.UnlockSecrets()
					c.Invalidate()
				}
			})
			secretProblem(c, s, t)
		})
	case appvault.SecretModeSession:
		ui.Text(c, m.VaultSecretSessionNote()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	}
}

func secretProblem(c *ui.Context, s *vaultstate.State, t *ui.Theme) {
	message := problemText(locales.In(c.Locale()), s.SecretProblem())
	if message == "" {
		return
	}
	ui.Text(c, message).TextColor(uitheme.DangerText(t))
}

// plaintextProtocolName renders the protocol a plaintext warning names. The
// display name is presentation only; whether the warning appears is the
// descriptor capability.
func plaintextProtocolName(protocol domainvault.Protocol) string {
	switch protocol {
	case domainvault.ProtocolVNC:
		return "VNC"
	case domainvault.ProtocolTelnet:
		return "Telnet"
	}
	value := string(protocol)
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

// vncSection renders the persisted viewer defaults. View-only, scaling,
// sharing, and the cursor are per-session toggles at connect time, but a Host
// remembers the values a new Session starts from. The transport itself is
// chosen beside the Protocol, because it decides what the endpoint means.
func vncSection(c *ui.Context, form *vaultstate.Form, m locales.Messages) {
	ui.Text(c, m.VaultHostVNC()).Bold()
	fitLabels := []string{
		m.VaultHostVNCFitFit(), m.VaultHostVNCFitOneToOne(), m.VaultHostVNCFitClip(),
	}
	fitModes := []string{
		string(domainvault.VNCFit), string(domainvault.VNCOneToOne), string(domainvault.VNCClip),
	}
	fitLabel := optionLabel(fitLabels, fitModes, string(domainvault.NormalizeFitMode(domainvault.VNCFitMode(form.VNCFitMode))))
	kit.FormRow(c, m.VaultHostVNCFitMode(), func() {
		if ui.Select(c, &fitLabel, fitLabels).Width(200).Changed() {
			form.VNCFitMode = optionValue(fitModes, fitLabels, fitLabel)
		}
	})
	cursorLabels := []string{m.VaultHostVNCCursorLocal(), m.VaultHostVNCCursorServer()}
	cursorModes := []string{string(domainvault.VNCCursorLocal), string(domainvault.VNCCursorServer)}
	cursorLabel := optionLabel(cursorLabels, cursorModes,
		string(domainvault.NormalizeCursorMode(domainvault.VNCCursorMode(form.VNCCursorMode))))
	kit.FormRow(c, m.VaultHostVNCCursorMode(), func() {
		if ui.Select(c, &cursorLabel, cursorLabels).Width(220).Changed() {
			form.VNCCursorMode = optionValue(cursorModes, cursorLabels, cursorLabel)
		}
	})
	ui.Checkbox(c, &form.VNCViewOnly, m.VaultHostVNCViewOnly())
	ui.Checkbox(c, &form.VNCShared, m.VaultHostVNCShared())
}

// securityKeyStatus reports the system OpenSSH agent's hardware identity state
// while the agent option is enabled, so the user learns about a missing
// installation or an empty agent before saving the Host.
func securityKeyStatus(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme) {
	summary, ok := s.SecurityKeyStatus()
	if !ok {
		return
	}
	switch {
	case !summary.Available:
		ui.Text(c, m.VaultHostSecurityKeyUnavailable()).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
	case summary.Count == 0:
		ui.Text(c, m.VaultHostSecurityKeyEmpty()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	default:
		ui.Text(c, m.VaultHostSecurityKeyReady(summary.Count)).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	}
}

// newlineOptions maps the Enter key's wire sequence to its localized labels.
// The default is the first entry, so an unrecognized saved value shows as
// Default instead of an empty selection.
func newlineOptions(m locales.Messages) ([]string, []modelterminal.NewlineMode) {
	return []string{
		m.VaultHostNewlineDefault(),
		m.VaultHostNewlineLF(),
		m.VaultHostNewlineCRLF(),
	}, []modelterminal.NewlineMode{
		modelterminal.NewlineCR,
		modelterminal.NewlineLF,
		modelterminal.NewlineCRLF,
	}
}

// backspaceOptions maps the Backspace key's wire byte to its localized labels.
func backspaceOptions(m locales.Messages) ([]string, []modelterminal.BackspaceMode) {
	return []string{
		m.VaultHostBackspaceDefault(),
		m.VaultHostBackspaceCtrlH(),
	}, []modelterminal.BackspaceMode{
		modelterminal.BackspaceDEL,
		modelterminal.BackspaceCtrlH,
	}
}

// lineEditingOptions maps how Backspace counts characters to its labels.
func lineEditingOptions(m locales.Messages) ([]string, []modelterminal.LineEditingMode) {
	return []string{
		m.VaultHostLineEditingDefault(),
		m.VaultHostLineEditingByte(),
	}, []modelterminal.LineEditingMode{
		modelterminal.LineEditingCharacter,
		modelterminal.LineEditingByte,
	}
}

// optionLabel returns the label for current, or the first label when current
// is not one of the options.
func optionLabel[T comparable](labels []string, values []T, current T) string {
	for index, candidate := range values {
		if candidate == current {
			return labels[index]
		}
	}
	return labels[0]
}

// optionValue returns the value for label, or the first value when label is
// not one of the options.
func optionValue[T comparable](values []T, labels []string, label string) T {
	for index, candidate := range labels {
		if candidate == label {
			return values[index]
		}
	}
	return values[0]
}

// summaryRow lays the Host's summary out as separate wrapped tokens. No token
// is a bare separator, so a narrow window never starts a line with "·".
func summaryRow(c *ui.Context, s *vaultstate.State, host domainvault.Host, m locales.Messages, t *ui.Theme) {
	tokenRow(c, hostSummary(s, host, m), t)
}

// tokenRow wraps summary tokens without inserting separator glyphs of its own.
func tokenRow(c *ui.Context, parts []string, t *ui.Theme) {
	ui.Row(c).Wrap().Gap(6).Children(func() {
		for _, part := range parts {
			ui.Text(c, part).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		}
	})
}

func hostSummary(s *vaultstate.State, host domainvault.Host, m locales.Messages) []string {
	parts := make([]string, 0, 6)
	parts = append(parts, net.JoinHostPort(host.Hostname, strconv.Itoa(host.Port)))
	if host.Username != "" {
		parts = append(parts, host.Username)
	}
	switch host.TransportLabel() {
	case domainvault.TransportMosh:
		parts = append(parts, m.VaultHostTransportMosh())
	case domainvault.TransportET:
		parts = append(parts, m.VaultHostTransportET())
	}
	parts = append(parts, authSummary(s, host, m))
	if len(host.Tags) > 0 {
		parts = append(parts, strings.Join(host.Tags, ", "))
	}
	if host.Pinned {
		parts = append(parts, "★")
	}
	return parts
}

// authSummary reports the method a connection will use after the Identity,
// explicit Key, and Host method are resolved. The precedence itself comes from
// the domain so the list never claims a credential that will not be tried.
func authSummary(s *vaultstate.State, host domainvault.Host, m locales.Messages) string {
	identities := s.Identities()
	var identity *domainvault.Identity
	if host.IdentityID != "" {
		for i := range identities {
			if identities[i].ID == host.IdentityID {
				identity = &identities[i]
				break
			}
		}
	}
	selection := domainvault.ResolveHostAuth(host, identity)
	// The original uses the Identity password first and the Host password as
	// the fallback, so either makes a password attempt possible.
	hasPassword := host.HasPassword || (identity != nil && identity.HasPassword)

	switch selection.Method {
	case domainvault.HostAuthPassword:
		return m.VaultAuthSummaryPassword()
	case domainvault.HostAuthKey, domainvault.HostAuthCertificate:
		return keyAuthSummary(s.Keys(), string(selection.KeyID), selection.Method, m)
	default:
		// Automatic mode: report the first material that will be tried.
		if host.UseSSHAgent {
			return m.VaultAuthSummaryAgent()
		}
		if selection.KeyID != "" {
			return keyAuthSummary(s.Keys(), string(selection.KeyID), domainvault.HostAuthKey, m)
		}
		if hasPassword {
			return m.VaultAuthSummaryPassword()
		}
		return m.VaultAuthSummaryKeyboard()
	}
}

func keyAuthSummary(keys []domainvault.Key, keyID string, method domainvault.HostAuthMethod, m locales.Messages) string {
	label := keyID
	certified := false
	for _, key := range keys {
		if string(key.ID) == keyID {
			label = key.Label
			certified = key.Certificate != ""
			break
		}
	}
	if method == domainvault.HostAuthCertificate || certified {
		return m.VaultAuthSummaryCertificate(label)
	}
	return m.VaultAuthSummaryKey(label)
}

func editor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme,
	scroll *ui.ScrollState, width float32, sections *hostEditorSections) {
	form := s.Form()
	title := m.VaultHostFormCreateTitle()
	if form.ID != "" {
		title = m.VaultHostFormEditTitle()
	}

	kit.Panel(c, width, title, "", m.VaultHostCancel(), scroll, s.CancelEdit, func() {
		problem(c, s, t)
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			hostform.Header(c, s, false)
			hostform.GroupAndTags(c, s, m)
			hostEditorSection(c, m.VaultHostEditorConnection(), func() {
				kit.FormRow(c, m.VaultHostHostname(), func() {
					ui.TextInput(c, &form.Hostname).Placeholder("example.com")
				})
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Start).Children(func() {
					if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC {
						if form.VNCWebSocket {
							// A noVNC/websockify endpoint is an HTTP port; a
							// display number cannot describe it.
							kit.FormRow(c, m.VaultHostPort(), func() {
								ui.TextInput(c, &form.Port).
									Placeholder(s.HostPortPlaceholder()).
									Width(120)
							}).Description(m.VaultHostPortHint(s.HostPortPlaceholder()))
						} else {
							// A VNC endpoint is entered as a display number or as the
							// real TCP port. Both modes describe the same stored port.
							kit.FormRow(c, m.VaultHostVNCInputMode(), func() {
								// The Select writes its choice before the callback runs, so
								// bind a local: the state setter needs the old mode to carry
								// the endpoint across.
								inputLabels := []string{m.VaultHostVNCInputDisplay(), m.VaultHostVNCInputPort()}
								inputModes := []string{string(domainvault.VNCDisplayNumber), string(domainvault.VNCPort)}
								inputLabel := optionLabel(inputLabels, inputModes,
									string(domainvault.NormalizeDisplayMode(domainvault.VNCDisplayMode(form.VNCInputMode))))
								if ui.Select(c, &inputLabel, inputLabels).Width(160).Changed() {
									s.SetVNCInputMode(optionValue(inputModes, inputLabels, inputLabel))
									c.Invalidate()
								}
							})
							if form.VNCInputMode == string(domainvault.VNCPort) {
								portHint := ""
								if placeholder := s.HostPortPlaceholder(); placeholder != "" {
									portHint = m.VaultHostPortHint(placeholder)
								}
								portField := kit.FormRow(c, m.VaultHostPort(), func() {
									ui.TextInput(c, &form.Port).
										Placeholder(s.HostPortPlaceholder()).Width(120)
								})
								if portHint != "" {
									portField.Description(portHint)
								}
							} else {
								kit.FormRow(c, m.VaultHostVNCDisplay(), func() {
									ui.TextInput(c, &form.VNCDisplay).
										Placeholder("0").Width(120)
								}).Description(m.VaultHostPortHint(strconv.Itoa(domainvault.VNCDisplayBasePort)))
							}
						}
					} else {
						portHint := ""
						if placeholder := s.HostPortPlaceholder(); placeholder != "" {
							portHint = m.VaultHostPortHint(placeholder)
						}
						portField := kit.FormRow(c, m.VaultHostPort(), func() {
							// The hint follows the protocol and group selection, so a
							// Telnet Host shows 23 rather than a hardcoded 22. A blank
							// field preserves inheritance; the hint shows what a
							// connection would use.
							ui.TextInput(c, &form.Port).
								Placeholder(s.HostPortPlaceholder()).Width(120)
						})
						if portHint != "" {
							portField.Description(portHint)
						}
					}
					kit.FormRow(c, m.VaultHostUsername(), func() {
						ui.TextInput(c, &form.Username).Placeholder("root").Width(200)
					})
				})
				ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Start).Children(func() {
					kit.FormRow(c, m.VaultHostProtocol(), func() {
						// The Select writes its choice before the callback runs, so
						// bind a local: the state setter needs the old protocol to
						// clear the settings that belonged to it.
						protocol := form.Protocol
						if ui.Select(c, &protocol, []string{
							string(domainvault.ProtocolSSH),
							string(domainvault.ProtocolTelnet),
							string(domainvault.ProtocolVNC),
						}).Width(140).Changed() {
							// A hidden protocol-specific control must not keep a
							// value Save would persist.
							s.SetHostProtocol(protocol)
							c.Invalidate()
						}
					})
					if domainvault.Protocol(form.Protocol) == domainvault.ProtocolSSH {
						// Mosh and ET are SSH transports, not protocols: they keep
						// SSH authentication and routing but bring their own session
						// layer.
						transportLabels := []string{
							m.VaultHostTransportSSH(),
							m.VaultHostTransportMosh(),
							m.VaultHostTransportET(),
						}
						transportValues := []string{
							string(domainvault.TransportPlain),
							string(domainvault.TransportMosh),
							string(domainvault.TransportET),
						}
						transportLabel := optionLabel(transportLabels, transportValues, form.Transport)
						kit.FormRow(c, m.VaultHostTransport(), func() {
							if ui.Select(c, &transportLabel, transportLabels).Width(140).Changed() {
								// Values the newly hidden controls owned must not be
								// saved.
								s.SetHostTransport(optionValue(transportValues, transportLabels, transportLabel))
								c.Invalidate()
							}
						})
					}
					if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC {
						// A raw RFB endpoint and a noVNC/websockify one mean different
						// things (a display versus an HTTP port), so the transport is a
						// choice with the same shape as SSH's rather than a checkbox.
						vncTransportLabels := []string{
							m.VaultHostVNCTransportTCP(),
							m.VaultHostVNCWebSocket(),
						}
						vncTransportLabel := vncTransportLabels[0]
						if form.VNCWebSocket {
							vncTransportLabel = vncTransportLabels[1]
						}
						kit.FormRow(c, m.VaultHostTransport(), func() {
							if ui.Select(c, &vncTransportLabel, vncTransportLabels).Width(220).Changed() {
								// The endpoint controls and the plaintext disclosure
								// both follow the transport, so the editor rerenders.
								s.SetVNCWebSocket(vncTransportLabel == vncTransportLabels[1])
								c.Invalidate()
							}
						})
					}
				})
				if domainvault.Transport(form.Transport) == domainvault.TransportMosh {
					kit.FormRow(c, m.VaultHostMoshServerPath(), func() {
						ui.TextInput(c, &form.MoshServerPath).Placeholder("mosh-server")
					}).Description(m.VaultHostMoshServerPathHint())
					ui.Text(c, m.VaultHostMoshRestrictionHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				}
				if domainvault.Transport(form.Transport) == domainvault.TransportET {
					kit.FormRow(c, m.VaultHostETPort(), func() {
						ui.TextInput(c, &form.ETPort).Placeholder("2022").Width(120)
					}).Description(m.VaultHostETPortHint())
				}
				if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC && form.VNCWebSocket {
					// The upgrade path and TLS choice describe the transport chosen
					// beside the Protocol, so they sit with its endpoint rather than
					// among the viewer defaults.
					kit.FormRow(c, m.VaultHostVNCWebSocketPath(), func() {
						ui.TextInput(c, &form.VNCWebSocketPath).
							Placeholder(domainvault.VNCDefaultWebSocketPath).Width(240)
					}).Description(m.VaultHostVNCWebSocketHint())
					ui.Checkbox(c, &form.VNCWebSocketSecure, m.VaultHostVNCWebSocketSecure())
				}
			})
			authTitle := ""
			if s.HostFormCapabilities().SSHAuth {
				authTitle = m.VaultHostAuthSection()
			}
			hostEditorSection(c, authTitle, func() {
				if s.HostFormCapabilities().SSHAuth {
					hostform.AuthMethod(c, form, m)
				}
				if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC {
					// VNC has its own password slot. The SSH password control is
					// hidden so the two credentials can never be confused or
					// migrated into each other.
					vncHint := m.VaultHostVNCPasswordHint()
					if form.HasVNCPassword {
						vncHint = m.VaultHostVNCPasswordKeep()
					}
					kit.FormRow(c, m.VaultHostVNCPassword(), func() {
						ui.TextInput(c, &form.VNCPassword).Password()
					}).Description(vncHint)
				} else {
					passwordHint := m.VaultHostPasswordHint()
					if form.HasPassword {
						passwordHint = m.VaultHostPasswordKeep()
					}
					kit.FormRow(c, m.VaultHostPassword(), func() {
						// The input is plaintext only while the editor is open. It is
						// never loaded back from storage and never rendered again.
						ui.TextInput(c, &form.Password).Password()
					}).Description(passwordHint)
				}
				plaintext := s.HostFormCapabilities().Plaintext
				if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC &&
					form.VNCWebSocket && form.VNCWebSocketSecure {
					// A wss stream is already encrypted, so the plaintext
					// disclosure would be false.
					plaintext = false
				}
				if plaintext {
					// The disclosure follows the descriptor capability shared with
					// Telnet, so a future plaintext protocol inherits it.
					ui.Text(c, m.VaultHostPlaintextWarning(plaintextProtocolName(domainvault.Protocol(form.Protocol)))).
						FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
				}
				if domainvault.Protocol(form.Protocol) == domainvault.ProtocolVNC {
					vncSection(c, form, m)
				}

				if s.HostFormCapabilities().SSHAuth {
					totpHint := m.VaultHostTOTPHint()
					if form.HasTOTP && !form.ClearTOTP {
						totpHint = m.VaultHostTOTPKeep()
					}
					kit.FormRow(c, m.VaultHostTOTP(), func() {
						// The secret is plaintext only while the editor is open. It is
						// never loaded back from storage and never rendered again.
						ui.TextInput(c, &form.TOTP).
							Password().
							Placeholder(m.VaultHostTOTPPlaceholder())
					}).Description(totpHint)
					ui.Row(c).Gap(8).Children(func() {
						if ui.Button(c, m.VaultHostTOTPImportQR()).Clicked() {
							s.ChooseTOTPQRCode()
							c.Invalidate()
						}
						if form.HasTOTP {
							if ui.Checkbox(c, &form.ClearTOTP, m.VaultHostTOTPRemove()).Changed() {
								if form.ClearTOTP {
									// A removal decision must not be undone by a stale
									// value left in the secret field.
									form.TOTP = ""
								}
								c.Invalidate()
							}
						}
					})
					kit.FormRow(c, m.VaultHostIdentity(), func() {
						ui.RadioGroup(c, func() {
							ui.Radio(c, &form.IdentityID, "", m.VaultNone())
							for _, identity := range s.Identities() {
								ui.Radio(c, &form.IdentityID, string(identity.ID), identity.Label)
							}
						})
					}).Description(m.VaultHostIdentityHint())
					if form.AuthMethod != string(domainvault.HostAuthPassword) {
						kit.FormRow(c, m.VaultHostKey(), func() {
							ui.RadioGroup(c, func() {
								ui.Radio(c, &form.KeyID, "", m.VaultNone())
								for _, key := range s.Keys() {
									ui.Radio(c, &form.KeyID, string(key.ID), key.Label)
								}
							})
						}).Description(m.VaultHostKeyHint())

						ui.Checkbox(c, &form.UseSSHAgent, m.VaultHostUseAgent())
						if form.UseSSHAgent {
							securityKeyStatus(c, s, m, t)
						}
					}

					ui.Checkbox(c, &form.RequiresMFA, m.VaultHostRequiresMFA())
				}
			})
			if s.HostFormCapabilities().Proxy {
				summary := ""
				if form.DirectProxy {
					summary = m.VaultProxyDirect()
				}
				for _, profile := range s.ProxyProfiles() {
					if form.ProxyProfileID == profile.ID {
						summary = profile.Label
						break
					}
				}
				if len(s.HostJumpChain()) > 0 {
					summary = strings.Join(s.JumpHostLabels(s.HostJumpChain()), " → ")
				}
				hostEditorDisclosure(c, m.VaultHostEditorRouting(), summary, &sections.routing, func() {
					kit.FormRow(c, m.VaultHostProxyProfile(), func() {
						proxyChoice := proxyChoiceValue(form.DirectProxy, form.ProxyProfileID)
						ui.RadioGroup(c, func() {
							ui.Radio(c, &proxyChoice, "", m.VaultNone())
							ui.Radio(c, &proxyChoice, directProxyChoice, m.VaultProxyDirect())
							for _, profile := range s.ProxyProfiles() {
								ui.Radio(c, &proxyChoice, profile.ID, profile.Label)
							}
						})
						form.DirectProxy = proxyChoice == directProxyChoice
						form.ProxyProfileID = ""
						if !form.DirectProxy {
							form.ProxyProfileID = proxyChoice
						}
					}).Description(m.VaultHostProxyProfileHint() + " " + m.VaultProxyDirectHint())
					hostJumpHostsField(c, s, m, t, form.Protocol)
					hostNetworkProfileField(c, s, m, t)
				})
			}
			if s.HostFormPlainSSH() {
				fileSummary := strings.ToUpper(form.FileProtocol)
				if form.FileProtocol == "" || form.FileProtocol == string(domainvault.FileProtocolAuto) {
					fileSummary = m.VaultHostIconModeAuto()
				}
				hostEditorDisclosure(c, m.VaultHostEditorFiles(), fileSummary, &sections.files, func() {
					kit.FormRow(c, m.VaultHostFileProtocol(), func() {
						changed := ui.Select(c, &form.FileProtocol, []string{
							string(domainvault.FileProtocolAuto),
							string(domainvault.FileProtocolSFTP),
							string(domainvault.FileProtocolSCP),
						}).Width(160).Changed()
						if changed && form.FileProtocol == string(domainvault.FileProtocolSCP) {
							// SCP cannot elevate, so a contradictory sudo flag
							// must not survive the protocol change.
							form.SFTPSudo = false
							c.Invalidate()
						}
					}).Description(m.VaultHostFileProtocolHint())
					ui.Checkbox(c, &form.SFTPSudo, m.VaultHostSFTPSudo()).
						Disabled(form.FileProtocol == string(domainvault.FileProtocolSCP))
					ui.Text(c, m.VaultHostSFTPSudoHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
				})
			}
			hostEditorDisclosure(c, m.VaultHostEditorNotesAndStartup(), "", &sections.notesAndStartup, func() {
				kit.FormRow(c, m.VaultHostNotes(), func() {
					ui.TextArea(c, &form.Notes).Height(80)
				})
				kit.FormRow(c, m.VaultHostStartupCommand(), func() {
					// Multi-line: the domain accepts up to 16 KiB and scripts
					// routinely contain newlines, which a single-line input cannot
					// hold.
					ui.TextArea(c, &form.StartupCommand).Height(120)
				}).Description(m.VaultHostStartupCommandHint())
			})
			if s.HostFormPlainSSH() {
				hostEditorDisclosure(c, m.VaultHostEditorAdvanced(), "", &sections.advanced, func() {
					if ui.Checkbox(c, &form.X11Forwarding, m.VaultHostX11Forwarding()).Changed() {
						// Turning X11 off clears the acknowledgement, so re-enabling it
						// always asks the user to accept the warning again.
						s.SetX11Forwarding(form.X11Forwarding)
						c.Invalidate()
					}
					if form.X11Forwarding {
						ui.Text(c, m.VaultHostX11Warning()).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
						ui.Checkbox(c, &form.X11WarningAcknowledged, m.VaultHostX11Acknowledge())
					}
					if ui.Checkbox(c, &form.NetworkDevice, m.VaultHostNetworkDevice()).Changed() {
						if form.NetworkDevice {
							// A vendor CLI has no login shell for tmux to wrap.
							form.AutoAttachTmux = false
						}
						c.Invalidate()
					}
					ui.Text(c, m.VaultHostNetworkDeviceHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					ui.Checkbox(c, &form.AutoAttachTmux, m.VaultHostAutoAttachTmux()).
						Disabled(form.NetworkDevice)
					ui.Text(c, m.VaultHostAutoAttachTmuxHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					ui.Text(c, m.VaultHostInputCompatibility()).Bold()
					ui.Text(c, m.VaultHostInputCompatibilityHint()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					newlineLabels, newlineModes := newlineOptions(m)
					newlineLabel := optionLabel(newlineLabels, newlineModes, modelterminal.NewlineMode(form.NewlineMode))
					kit.FormRow(c, m.VaultHostNewlineMode(), func() {
						if ui.Select(c, &newlineLabel, newlineLabels).Width(260).Changed() {
							form.NewlineMode = string(optionValue(newlineModes, newlineLabels, newlineLabel))
							c.Invalidate()
						}
					})
					backspaceLabels, backspaceModes := backspaceOptions(m)
					backspaceLabel := optionLabel(backspaceLabels, backspaceModes, modelterminal.BackspaceMode(form.BackspaceMode))
					kit.FormRow(c, m.VaultHostBackspaceMode(), func() {
						if ui.Select(c, &backspaceLabel, backspaceLabels).Width(260).Changed() {
							form.BackspaceMode = string(optionValue(backspaceModes, backspaceLabels, backspaceLabel))
							c.Invalidate()
						}
					})
					lineEditingLabels, lineEditingModes := lineEditingOptions(m)
					lineEditingLabel := optionLabel(lineEditingLabels, lineEditingModes, modelterminal.LineEditingMode(form.LineEditingMode))
					kit.FormRow(c, m.VaultHostLineEditingMode(), func() {
						if ui.Select(c, &lineEditingLabel, lineEditingLabels).Width(260).Changed() {
							form.LineEditingMode = string(optionValue(lineEditingModes, lineEditingLabels, lineEditingLabel))
							c.Invalidate()
						}
					})
				})
			}
			ui.Checkbox(c, &form.Pinned, m.VaultHostPinned())
		})

		ui.Text(c, m.VaultHostCredentialsNote()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	}, func() {
		if ui.Button(c, m.VaultHostCancel()).Clicked() {
			s.CancelEdit()
			c.Invalidate()
		}
		if ui.PrimaryButton(c, m.VaultHostSave()).Clicked() {
			if err := s.Save(); err != nil {
				scroll.Y = 0
			}
			c.Invalidate()
		}
	})
}

func hostEditorSection(c *ui.Context, title string, body func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(12, 0, 0, 0).Gap(10).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(kit.M(c).Font.Footnote).FontWeight(600).TextColor(t.TextMuted)
		}
		body()
	})
}

func hostEditorDisclosure(c *ui.Context, title, summary string, open *bool, body func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Padding(4, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		row := ui.ButtonBase(c).FillWidth().MinHeight(32).Padding(4, 4, 4, 0).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Radius(kit.M(c).Radius.Control).
			Cursor(ui.CursorPointer).Label(title)
		if row.Hovered() || row.Focused() {
			row.Background(t.Text.Alpha(0.06))
		}
		row.Children(func() {
			ui.Text(c, title).FontWeight(600)
			if summary == "" {
				ui.Box(c).Grow(1)
			} else {
				ui.Text(c, summary).SingleLine().MinWidth(0).Grow(1).TextColor(t.TextMuted)
			}
			chevron := icons.ChevronRight
			if *open {
				chevron = icons.ChevronDown
			}
			kit.Icon(c, chevron).TextColor(t.TextMuted)
		})
		if row.Clicked() {
			*open = !*open
			c.Invalidate()
		}
		if *open {
			ui.Column(c).FillWidth().Gap(10).Children(body)
		}
	})
}

// editorActions renders the fixed action bar every editor shares, below its
// scrolling form, so Save and Cancel stay reachable however long the form is.
func editorActions(c *ui.Context, save, cancel func(), m locales.Messages) {
	ui.Row(c).Gap(8).Children(func() {
		if ui.PrimaryButton(c, m.VaultHostSave()).Clicked() {
			save()
			c.Invalidate()
		}
		if ui.Button(c, m.VaultHostCancel()).Clicked() {
			cancel()
			c.Invalidate()
		}
	})
}

func keyEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.KeyForm()
	title := m.VaultKeyFormCreateTitle()
	if form.ID != "" {
		title = m.VaultKeyFormEditTitle()
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, title).FontSize(kit.M(c).Font.LargeTitle).Bold()

		ui.Form(c, func() {
			kit.FormRow(c, m.VaultHostLabel(), func() {
				ui.TextInput(c, &form.Label)
			})
			materialHint := m.VaultKeyMaterialHint()
			if form.HasPrivateKey {
				materialHint = m.VaultKeyMaterialKeep()
			}
			kit.FormRow(c, m.VaultKeyMaterial(), func() {
				ui.TextArea(c, &form.PrivateKey).Height(120)
			}).Description(materialHint)
			passphraseHint := m.VaultKeyPassphraseHint()
			if form.HasPassphrase {
				passphraseHint = m.VaultKeyPassphraseKeep()
			}
			kit.FormRow(c, m.VaultKeyPassphrase(), func() {
				ui.TextInput(c, &form.Passphrase).Password()
			}).Description(passphraseHint)
			ui.Checkbox(c, &form.SavePassphrase, m.VaultKeySavePassphrase())
			if form.HasPassphrase {
				ui.Checkbox(c, &form.ClearPassphrase, m.VaultKeyClearPassphrase())
			}
			kit.FormRow(c, m.VaultKeyCertificate(), func() {
				ui.TextArea(c, &form.Certificate).Height(60)
			}).Description(m.VaultKeyCertificateHint())
			if form.HasCertificate {
				ui.Checkbox(c, &form.ClearCertificate, m.VaultKeyClearCertificate())
			}
		})

		ui.Text(c, m.VaultKeyNote()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	})

	problem(c, s, t)
	editorActions(c, func() { _ = s.SaveKey() }, s.CancelKeyEdit, m)
}

func identityEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.IdentityForm()
	title := m.VaultIdentityFormCreateTitle()
	if form.ID != "" {
		title = m.VaultIdentityFormEditTitle()
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, title).FontSize(kit.M(c).Font.LargeTitle).Bold()

		ui.Form(c, func() {
			kit.FormRow(c, m.VaultHostLabel(), func() {
				ui.TextInput(c, &form.Label)
			})
			kit.FormRow(c, m.VaultHostUsername(), func() {
				ui.TextInput(c, &form.Username).Placeholder("root")
			})
			kit.FormRow(c, m.VaultIdentityMethod(), func() {
				ui.RadioGroup(c, func() {
					ui.Radio(c, &form.AuthMethod, string(domainvault.IdentityAuthPassword), m.VaultIdentityMethodPassword())
					ui.Radio(c, &form.AuthMethod, string(domainvault.IdentityAuthKey), m.VaultIdentityMethodKey())
					ui.Radio(c, &form.AuthMethod, string(domainvault.IdentityAuthCertificate), m.VaultIdentityMethodCertificate())
				})
			})
			if form.AuthMethod != string(domainvault.IdentityAuthPassword) {
				kit.FormRow(c, m.VaultIdentityKey(), func() {
					ui.RadioGroup(c, func() {
						for _, key := range s.Keys() {
							ui.Radio(c, &form.KeyID, string(key.ID), key.Label)
						}
					})
				}).Description(m.VaultIdentityKeyHint())
			}
			if form.AuthMethod == string(domainvault.IdentityAuthPassword) {
				passwordHint := m.VaultHostPasswordHint()
				if form.HasPassword {
					passwordHint = m.VaultHostPasswordKeep()
				}
				kit.FormRow(c, m.VaultHostPassword(), func() {
					ui.TextInput(c, &form.Password).Password()
				}).Description(passwordHint)
				if form.HasPassword {
					ui.Checkbox(c, &form.ClearPassword, m.VaultIdentityClearPassword())
				}
			}
		})

		ui.Text(c, m.VaultIdentityNote()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	})

	problem(c, s, t)
	editorActions(c, func() { _ = s.SaveIdentity() }, s.CancelIdentityEdit, m)
}

func groupEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme,
	scroll *ui.ScrollState, width float32) {
	form := s.GroupForm()
	title := m.VaultGroupFormCreateTitle()
	if form.OriginalPath != "" {
		title = m.VaultGroupFormEditTitle()
	}

	kit.Panel(c, width, title, "", m.VaultHostCancel(), scroll, s.CancelGroupEdit, func() {
		problem(c, s, t)
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			kit.FormRow(c, m.VaultHostGroup(), func() {
				ui.TextInput(c, &form.Path).Placeholder("prod/web")
			}).Description(m.VaultHostGroupHint())
			kit.FormRow(c, m.VaultHostNotes(), func() {
				ui.TextArea(c, &form.Notes).Height(60)
			})
		})
	}, func() {
		if ui.Button(c, m.VaultHostCancel()).Clicked() {
			s.CancelGroupEdit()
			c.Invalidate()
		}
		if ui.PrimaryButton(c, m.VaultHostSave()).Clicked() {
			_ = s.SaveGroup()
			c.Invalidate()
		}
	})
}

func proxyEditor(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, scroll *ui.ScrollState) {
	form := s.ProxyForm()
	title := m.VaultProxyFormCreateTitle()
	if form.ID != "" {
		title = m.VaultProxyFormEditTitle()
	}

	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(scroll).Children(func() {
		ui.Text(c, title).FontSize(kit.M(c).Font.LargeTitle).Bold()

		ui.Form(c, func() {
			kit.FormRow(c, m.VaultHostLabel(), func() {
				ui.TextInput(c, &form.Label)
			})
			kit.FormRow(c, m.VaultProxyType(), func() {
				ui.Select(c, &form.Type, []string{
					string(domainvault.ProxyCommand),
					string(domainvault.ProxyHTTP),
					string(domainvault.ProxySOCKS5),
				}).Width(160)
			})
			switch domainvault.ProxyType(form.Type) {
			case domainvault.ProxyCommand:
				kit.FormRow(c, m.VaultProxyCommand(), func() {
					ui.TextInput(c, &form.Command).Placeholder("ssh -W %h:%p jump")
				})
			default:
				ui.Row(c).Gap(8).Wrap().Children(func() {
					kit.FormRow(c, m.VaultProxyHost(), func() {
						ui.TextInput(c, &form.Host).Placeholder("proxy.example.com")
					})
					kit.FormRow(c, m.VaultHostPort(), func() {
						ui.TextInput(c, &form.Port).Placeholder("1080").Width(120)
					})
					kit.FormRow(c, m.VaultProxyUsername(), func() {
						ui.TextInput(c, &form.Username).Width(180)
					})
				})
			}
		})

	})

	problem(c, s, t)
	editorActions(c, func() { _ = s.SaveProxyProfile() }, s.CancelProxyEdit, m)
}

// problem renders the current problem's localized message. An unknown problem
// renders nothing, so the UI never shows an untranslated token.
func problem(c *ui.Context, s *vaultstate.State, t *ui.Theme) {
	message := problemText(locales.In(c.Locale()), s.Problem())
	if message == "" {
		return
	}
	ui.Text(c, message).TextColor(uitheme.DangerText(t))
}

func problemText(m locales.Messages, problem vaultstate.Problem) string {
	switch problem {
	case vaultstate.ProblemHostnameRequired:
		return m.VaultProblemHostnameRequired()
	case vaultstate.ProblemHostnameInvalid:
		return m.VaultProblemHostnameInvalid()
	case vaultstate.ProblemLabelRequired:
		return m.VaultProblemLabelRequired()
	case vaultstate.ProblemLabelInvalid:
		return m.VaultProblemLabelInvalid()
	case vaultstate.ProblemPortInvalid:
		return m.VaultProblemPortInvalid()
	case vaultstate.ProblemPortRange:
		return m.VaultProblemPortRange()
	case vaultstate.ProblemProtocol:
		return m.VaultProblemProtocol()
	case vaultstate.ProblemUsername:
		return m.VaultProblemUsername()
	case vaultstate.ProblemGroup:
		return m.VaultProblemGroup()
	case vaultstate.ProblemTags:
		return m.VaultProblemTags()
	case vaultstate.ProblemNotes:
		return m.VaultProblemNotes()
	case vaultstate.ProblemDuplicate:
		return m.VaultProblemDuplicate()
	case vaultstate.ProblemNotFound:
		return m.VaultProblemNotFound()
	case vaultstate.ProblemInternal:
		return m.VaultProblemInternal()
	case vaultstate.ProblemSecretField:
		return m.VaultProblemSecretField()
	case vaultstate.ProblemSecretsUnavailable:
		return m.VaultProblemSecretsUnavailable()
	case vaultstate.ProblemSecretsLocked:
		return m.VaultProblemSecretsLocked()
	case vaultstate.ProblemSecretWrongPassphrase:
		return m.VaultProblemSecretWrongPassphrase()
	case vaultstate.ProblemSecretPassphraseRequired:
		return m.VaultProblemSecretPassphraseRequired()
	case vaultstate.ProblemSecretPassphraseMismatch:
		return m.VaultProblemSecretPassphraseMismatch()
	case vaultstate.ProblemSecretUnreadable:
		return m.VaultProblemSecretUnreadable()
	case vaultstate.ProblemSecretSetupFailed:
		return m.VaultProblemSecretSetupFailed()
	case vaultstate.ProblemKeyRequired:
		return m.VaultProblemKeyRequired()
	case vaultstate.ProblemKeyMaterial:
		return m.VaultProblemKeyMaterial()
	case vaultstate.ProblemKeyPassphrase:
		return m.VaultProblemKeyPassphrase()
	case vaultstate.ProblemKeyCertificate:
		return m.VaultProblemKeyCertificate()
	case vaultstate.ProblemKeyUnsupported:
		return m.VaultProblemKeyUnsupported()
	case vaultstate.ProblemIdentityKeyRequired:
		return m.VaultProblemIdentityKeyRequired()
	case vaultstate.ProblemIdentityUsernameRequired:
		return m.VaultProblemIdentityUsernameRequired()
	case vaultstate.ProblemAuthMethod:
		return m.VaultProblemAuthMethod()
	case vaultstate.ProblemProxy:
		return m.VaultProblemProxy()
	case vaultstate.ProblemNetworkProfile:
		return m.VaultProblemNetworkProfile()
	case vaultstate.ProblemNetworkMTU:
		return m.VaultProblemNetworkMTU()
	case vaultstate.ProblemNetworkKeepalive:
		return m.VaultProblemNetworkKeepalive()
	case vaultstate.ProblemNetworkListenPort:
		return m.VaultProblemNetworkListenPort()
	case vaultstate.ProblemNetworkImportFile:
		return m.VaultProblemNetworkImportFile()
	case vaultstate.ProblemNetworkImportParse:
		return m.VaultProblemNetworkImportParse()
	case vaultstate.ProblemNetworkImportTooLarge:
		return m.VaultProblemNetworkImportTooLarge()
	case vaultstate.ProblemNetworkImportUnavailable:
		return m.VaultProblemNetworkImportUnavailable()
	case vaultstate.ProblemAlgorithms:
		return m.VaultProblemAlgorithms()
	case vaultstate.ProblemX11:
		return m.VaultProblemX11()
	case vaultstate.ProblemX11Acknowledged:
		return m.VaultProblemX11Acknowledged()
	case vaultstate.ProblemFileProtocol:
		return m.VaultProblemFileProtocol()
	case vaultstate.ProblemSudoUnsupported:
		return m.VaultProblemSudoUnsupported()
	case vaultstate.ProblemETPort:
		return m.VaultProblemETPort()
	case vaultstate.ProblemVNCDisplay:
		return m.VaultProblemVncDisplay()
	case vaultstate.ProblemVNCDisplayRange:
		return m.VaultProblemVncDisplayRange()
	case vaultstate.ProblemVNCWebSocketPath:
		return m.VaultProblemVncWebSocketPath()
	case vaultstate.ProblemTOTP:
		return m.VaultProblemTOTP()
	case vaultstate.ProblemTOTPImage:
		return m.VaultProblemTOTPImage()
	case vaultstate.ProblemSnippet:
		return m.VaultSnippetProblem()
	case vaultstate.ProblemSnippetPackage:
		return m.VaultSnippetProblemPackage()
	case vaultstate.ProblemSnippetMissingVariables:
		return m.VaultSnippetProblemMissingVariables()
	case vaultstate.ProblemSnippetTargets:
		return m.VaultSnippetProblemTargets()
	case vaultstate.ProblemSnippetNoSession:
		return m.VaultSnippetProblemNoSession()
	case vaultstate.ProblemNoPassword:
		return m.VaultProblemNoPassword()
	case vaultstate.ProblemSnippetRunFailed:
		return m.VaultSnippetProblemRun()
	case vaultstate.ProblemNote:
		return m.VaultNoteProblem()
	case vaultstate.ProblemNoteContent:
		return m.VaultNoteProblemContent()
	case vaultstate.ProblemNoteGroup:
		return m.VaultNoteProblemGroup()
	case vaultstate.ProblemImportFile:
		return m.VaultProblemImportFile()
	case vaultstate.ProblemImportParse:
		return m.VaultProblemImportParse()
	case vaultstate.ProblemImportStore:
		return m.VaultProblemImportStore()
	case vaultstate.ProblemImportUnavailable:
		return m.VaultProblemImportUnavailable()
	case vaultstate.ProblemExportUnavailable:
		return m.VaultProblemExportUnavailable()
	case vaultstate.ProblemExportWriter:
		return m.VaultProblemExportWriter()
	case vaultstate.ProblemExportFormat:
		return m.VaultProblemExportFormat()
	case vaultstate.ProblemExportUnconfirmed:
		return m.VaultProblemExportUnconfirmed()
	case vaultstate.ProblemExportNoHost:
		return m.VaultProblemExportNoHost()
	case vaultstate.ProblemBackupList:
		return m.VaultBackupProblemList()
	case vaultstate.ProblemBackupRetention:
		return m.VaultBackupProblemRetention()
	case vaultstate.ProblemBackupRetentionInvalid:
		return m.VaultBackupRetentionInvalid(domainbackup.MinRetention, domainbackup.MaxRetention)
	case vaultstate.ProblemBackupRestore:
		return m.VaultBackupProblemRestore()
	case vaultstate.ProblemBackupProtective:
		return m.VaultBackupProblemProtective()
	case vaultstate.ProblemBackupCorrupt:
		return m.VaultBackupProblemCorrupt()
	case vaultstate.ProblemBackupKeyMismatch:
		return m.VaultBackupProblemKeyMismatch()
	case vaultstate.ProblemBackupUnavailable:
		return m.VaultBackupUnavailable()
	case vaultstate.ProblemBackupClear:
		return m.VaultBackupProblemClear()
	}
	return ""
}
