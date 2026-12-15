package shell

import (
	"sort"
	"strconv"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	appview "github.com/mslxl/natcatty/application/view"
	"github.com/mslxl/natcatty/domain/model"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	uiconnection "github.com/mslxl/natcatty/ui/connection"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/layout"
	"github.com/mslxl/natcatty/ui/locales"
	uisearch "github.com/mslxl/natcatty/ui/search"
	sessionui "github.com/mslxl/natcatty/ui/session"
	"github.com/mslxl/natcatty/ui/shell/state"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/titlebar"
	"github.com/mslxl/natcatty/ui/vault/section"
)

// sidebarWidth is the home Tab's navigation column width.
const sidebarWidth = layout.SidebarWidth

// topBarHeight is the height of the window's Tab bar, and tabHeight of a Tab
// in it, as the original's h-9 bar and h-7 Tabs.
const (
	topBarHeight         = titlebar.Height
	tabHeight    float32 = 28
)

// The content card's geometry, as the layout draws it.
const (
	shellPadding = layout.ShellPadding
	cardGap      = layout.CardGap
	cardPadding  = layout.CardPadding
	cardBorder   = layout.CardBorder
)

// View returns the main window's shell, laid out as the original's: one Tab
// bar across the window holding the home Tab (the Vault and the pages its
// sidebar lists), SFTP, and the terminal Tabs; below it the chosen Tab's
// surface. Only the home Tab has a sidebar, so a terminal gets the whole
// window.
func View(s *state.State) func(*ui.Context) {
	return shellView(state.RenderOwnerMain, s, newWorkspacePaneMotion(s, paneMotionMode{}))
}

// shellView is the full shell layout rendered by owner. The main window uses
// RenderOwnerMain. The Dropdown Panel's top-down route wraps it in TopdownView
// with RenderOwnerDropdown, so the per-frame preamble, the side-frame
// bookkeeping, and the side panel's tool lifetime all match the window that
// actually draws the frame.
func shellView(owner state.RenderOwner, s *state.State, wm *workspacePaneMotion) func(*ui.Context) {
	// The work Tab strip scrolls sideways at the minimum window. This tracker
	// belongs to this window's content function, so the active Tab is revealed
	// when it changes or the window is resized.
	reveal := newWorkTabReveal()
	if wm.mode.stripReveal != nil {
		// Tests inject the strip's reveal to read its runtime; a window
		// always keeps its own.
		reveal = wm.mode.stripReveal
	}
	reveal.labels = wm.mode.labels
	// A strip warp that has nothing else moving in the window rests MyGo's
	// records instead of renaming the row, so a focused item control keeps
	// its focus. The runtime asks this each frame: a Pane or body transition
	// in flight holds the warp back (the one-switch rule).
	if wm != nil {
		reveal.canInstant = wm.stripWarpCanBeInstant
	}
	focus := &focusEpochTracker{}
	return func(c *ui.Context) {
		m, t := shellPreamble(c, s, func() bool { return terminalVisible(s) })
		connectionToast(c, s, m)
		// The app draws the neutral placeholder (or no frame at all) while
		// another route owns the Workspace. A notice from that gap makes this
		// first restored frame warp every runtime: the events it missed were
		// never on screen, so replaying them would animate stale boxes.
		if s.TakeMotionViewUnrendered(state.MotionViewMain) {
			wm.noteSkipped()
			reveal.strip.noteUnrendered()
		}
		wm.preFrame(c, s)
		shellLayout(c, s, m, t, owner, reveal, focus.next(s), wm)
		// A side panel tool no longer drawn, such as System sampling a Host,
		// stops once the frame is done. FinishSideFrameFor is per renderer, so
		// this call cannot stop a tool another window still draws.
		s.FinishSideFrameFor(owner)
	}
}

// focusEpochTracker counts the frames in which the visible Tab, its focused
// Pane, or the presence of a terminal changes. A live Surface compares the
// epoch with the one that built its terminal and rebuilds when the Tab is
// shown again, so a terminal that was hidden under a prompt or another surface
// comes back focused.
type focusEpochTracker struct {
	last struct {
		tab     model.TabID
		pane    model.PaneID
		visible bool
	}
	epoch uint64
}

// next reports the epoch of this frame, one higher than the last frame's
// whenever the focus key changed.
func (f *focusEpochTracker) next(s *state.State) uint64 {
	activeID, _ := s.TabID(s.ActiveTab())
	activePane, _ := s.FocusedPaneID(s.ActiveTab())
	key := struct {
		tab     model.TabID
		pane    model.PaneID
		visible bool
	}{activeID, activePane, terminalVisible(s)}
	if key != f.last {
		f.last = key
		f.epoch++
	}
	return f.epoch
}

// shellLayout draws the shell below the preamble: the Tab bar, the chosen
// surface, and every global overlay above it. It runs the per-frame Flush
// through shellPreamble only, so both renderers execute it exactly once.
func shellLayout(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	owner state.RenderOwner, reveal *workTabReveal, focusEpoch uint64, wm *workspacePaneMotion) {
	// Hiding the SFTP Tab while it is shown leaves for the Vault, as the
	// original's; the Session panel still browses files.
	if !s.SFTPTabShown() && s.SFTPVisible() {
		s.ShowHome()
		c.Invalidate()
	}
	homeTabsSlot := func() { homeTabs(c, s, m) }
	if wm != nil && wm.mode.omitHomeTabs {
		homeTabsSlot = func() {}
	}
	layout.MainLayout(c, layout.MainSlots{
		HomeTabs: homeTabsSlot,
		Tabs:     func() { workTabs(c, s, m, t, reveal) },
		Flush:    terminalVisible(s),
		Body:     func() { body(c, s, m, t, owner, focusEpoch, wm) },
	})

	if prompt := s.TrustPrompt(); prompt != nil {
		sessionui.TrustView(prompt)(c)
	}
	if prompt := s.AuthPrompt(); prompt != nil {
		sessionui.AuthPromptModal(prompt)(c)
	}
	if prompt := s.VNCPlaintextPrompt(); prompt != nil {
		sessionui.VNCPlaintextView(prompt)(c)
	}
	if dialogs := s.ScriptDialog(); dialogs != nil {
		sessionui.ScriptDialogView(dialogs)(c)
	}
	if prompt := s.GrantPrompt(); prompt != nil {
		sessionui.GrantConsentView(prompt)(c)
	}
	if picker := s.GrantPicker(); picker != nil {
		sessionui.GrantPickerView(picker)(c)
	}
	if serial := s.SerialView(); serial != nil {
		serial(c)
	}
	quickConnectView(c, s, m)
	// The editor sits above the work surfaces so a remote-change conflict
	// from an external edit is visible wherever the user is.
	if editor := s.EditorView(); editor != nil {
		editor(c)
	}
	// The Quick Switcher sits above every surface, including a prompt, so
	// its chord works wherever the focus is.
	if search := s.SearchState(); search != nil {
		uisearch.Overlay(search)(c)
	}
}

// shellPreamble is the per-frame work every shell renderer must run exactly
// once: it applies connection outcomes queued off the UI thread and, while a
// terminal is the frame's surface, takes the terminal scheme's chrome colors.
// The main view and a second renderer such as the follow view call it, so the
// side effects cannot diverge. terminal is evaluated after Flush, so a Tab
// attached by this frame already colors the window. It returns the localized
// messages and the theme the renderer draws with.
func shellPreamble(c *ui.Context, s *state.State, terminal func() bool) (locales.Messages, *ui.Theme) {
	// Connections complete off the UI thread; applying them here keeps every
	// Tab mutation on this thread.
	s.Flush()
	m := locales.In(c.Locale())
	// While a terminal is shown the window takes its scheme's colors, as the
	// original's active chrome theme, so the Tab bar, the Pane headers, and
	// the side panel read as one surface with the terminal.
	if preset, ok := s.TerminalTheme(); ok && (terminal == nil || terminal()) {
		c.SetTheme(uitheme.Chrome(c.Theme(), preset))
	}
	return m, c.Theme()
}

// homeVisible reports whether the home Tab is the chosen one. With no work
// Tab and no other surface shown, the window falls back to it.
func homeVisible(s *state.State) bool {
	return !terminalVisible(s) && !s.SFTPVisible()
}

// body draws the chosen Tab's surface below the Tab bar. A Tab event animates
// it as one whole body through the pane motion runtime; an idle frame is the
// state's final surface. A renderer without a runtime, such as the Dropdown
// Panel's top-down route, draws the final surface directly.
func body(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	owner state.RenderOwner, focusEpoch uint64, wm *workspacePaneMotion) {
	if wm == nil || wm.body == nil {
		bodySurface(c, s, m, t, owner, focusEpoch, wm)
		return
	}
	wm.body.view(c, s, m, t, owner, focusEpoch, wm)
}

// bodySurface draws the surface the state shows now at its final layout.
func bodySurface(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	owner state.RenderOwner, focusEpoch uint64, wm *workspacePaneMotion) {
	switch {
	case terminalVisible(s):
		activeTab(c, s, m, t, owner, focusEpoch, wm)
	case s.SFTPVisible():
		sftpBody(c, s, m, t)
	default:
		homeBody(c, s, m, t)
	}
}

// sftpBody draws the SFTP Tab: its notices above the file browser.
func sftpBody(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) {
	layout.HomeLayout(c, layout.HomeSlots{
		Notices: func() { notices(c, s, m, t) },
		Content: func() {
			if view := s.SFTPView(); view != nil {
				view(c)
				return
			}
			placeholder(c, icons.FolderOpen, m.NavSftp(), "")
		},
	})
}

// homeBody draws the Vault Tab: its sidebar, notices, and page.
func homeBody(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) {
	layout.HomeLayout(c, layout.HomeSlots{
		Sidebar: func() { layout.Sidebar(c, homeSidebar(c, s, m, t)) },
		Notices: func() { notices(c, s, m, t) },
		Content: func() { homeSurface(c, s, m, t) },
	})
}

// notices shows the window's desktop problems above the surface. A target
// failure is news that expires as a toast; the local-shell fallback stays a
// banner because it names a setting that is still in effect.
func notices(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) {
	if notice, ok := s.TakeDesktopTargetToast(); ok {
		if text := desktopNoticeText(m, notice); text != "" {
			c.AddToast(ui.Toast{ID: desktopTargetProblemToastID, Title: text, Type: "error"})
		}
	}
	if s.DesktopNotice() == state.DesktopNoticeLocalShellFallback {
		if notice := desktopNoticeText(m, s.DesktopNotice()); notice != "" {
			kit.Notice(c, icons.TriangleAlert, t.Danger, notice, nil)
		}
	}
}

// connectionProblemToastID names the connection failure toast, so a later
// failure updates the toast showing instead of stacking beside it.
const connectionProblemToastID = "connection-problem"

// desktopTargetProblemToastID names the deep-link or command-line target
// failure toast, so a later failure updates the toast showing instead of
// stacking beside it.
const desktopTargetProblemToastID = "desktop-target-problem"

// sessionNoticeToastID prefixes a Session notice toast with the Session it
// belongs to, so a notice from another Session queues beside it instead of
// updating it.
const sessionNoticeToastID = "session-notice-"

// connectionToast announces the latest connection failure as this window's
// toast. It is news, not chrome: it shows once and expires on its own, while
// the failed Pane keeps its own error and Reconnect.
func connectionToast(c *ui.Context, s *state.State, m locales.Messages) {
	err, ok := s.TakeProblemToast()
	if !ok {
		return
	}
	if problem := uiconnection.ProblemTextFor(m, err); problem != "" {
		c.AddToast(ui.Toast{ID: connectionProblemToastID, Title: problem, Type: "error"})
	}
}

func placeholder(c *ui.Context, icon, title, description string) {
	ui.Column(c).Fill().Justify(ui.Center).Children(func() {
		kit.EmptyState(c, icon, title, description, nil)
	})
}

// homeSidebar is the home Tab's navigation, as the original's Vault sidebar:
// the brand, the Vault's pages with monitoring and Logs among them, and
// Settings at the foot.
func homeSidebar(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) layout.SidebarSlots {
	nav := func(key, icon, label string, active bool, show func()) {
		if kit.NavItem(c, kit.NavHome, key, icon, label, active).Clicked() {
			show()
		}
	}
	return layout.SidebarSlots{
		Brand: func() { brand(c, s, m, t) },
		Pages: func() {
			vaultPage := func(page section.Section) {
				nav("nav-vault-"+string(page), vaultPageIcon(page), vaultPageLabel(m, page),
					s.VaultVisible() && s.VaultSection() == page,
					func() { s.ShowVaultSection(page) })
			}
			type pageItem struct {
				order int
				page  section.Section
				entry domainplugin.VaultSectionEntry
			}
			pages := []pageItem{{order: 100, page: section.Hosts}}
			builtinOrder := map[section.Section]int{
				section.Keychain: 200, section.Proxies: 300, section.Networks: 400,
				section.Forwarding: 500, section.Snippets: 600, section.KnownHosts: 700,
			}
			for _, page := range section.Pages() {
				if page == section.Hosts {
					continue
				}
				pages = append(pages, pageItem{order: builtinOrder[page], page: page})
			}
			for _, entry := range s.VaultSections() {
				pages = append(pages, pageItem{order: entry.Order, entry: entry})
			}
			sort.SliceStable(pages, func(i, j int) bool {
				if pages[i].order != pages[j].order {
					return pages[i].order < pages[j].order
				}
				if pages[i].page != "" {
					return true
				}
				return pages[i].entry.ID < pages[j].entry.ID
			})
			for _, item := range pages {
				if item.page != "" {
					vaultPage(item.page)
					if item.page == section.Hosts {
						badge := ""
						if count := s.MonitorRunningCount(); count > 0 {
							badge = strconv.Itoa(count)
						}
						if kit.NavItemBadge(c, kit.NavHome, "nav-monitor", icons.Gauge, m.NavMonitor(), badge, s.MonitorVisible()).Clicked() {
							s.ShowMonitor()
						}
					}
					continue
				}
				entry := item.entry
				icon := icons.AppWindow
				if entry.Icon != "" && icons.Has(entry.Icon) {
					icon = entry.Icon
				}
				title := entry.Title
				if title == "" {
					title = entry.TitleKey
				}
				active := s.PageVisibleFor(entry.ViewID)
				if selected, _, ok := s.VaultPluginSection(); ok && selected.ID == entry.ID && !s.PageVisible() {
					active = true
				}
				nav("nav-vault-section-"+entry.ID, icon, title, active, func() {
					s.ShowVaultSection(section.All)
					if entry.Status != domainplugin.VaultSectionActive {
						s.ShowVaultPluginSection(entry, "")
						return
					}
					request := appview.OpenRequest{
						ViewID: entry.ViewID, Placement: domainplugin.PlacementPage,
					}
					if _, err := s.OpenView(request); err != nil {
						s.ShowVaultPluginSection(entry, err.Error())
						return
					}
					c.Invalidate()
				})
			}
			nav("nav-logs", icons.Activity, m.NavLogs(), s.LogsVisible(), s.ShowLogs)
			// Plugin Pages are contribution-driven: the sidebar lists every
			// registered View that declares the Page placement, including a
			// restored page whose contribution has gone missing.
			for _, page := range s.HomePages() {
				viewID := page.ViewID
				title := page.Title
				if title == "" {
					title = viewID
				}
				icon := icons.AppWindow
				if page.Icon != "" {
					icon = page.Icon
				}
				// A multi-instance Page is listed once by its contribution and
				// choosing it opens a new instance instead of focusing an
				// existing one; an open instance is listed and focused by its
				// stored entry.
				key := viewID
				active := s.PageVisibleFor(viewID)
				if page.InstanceID != "" {
					key = page.InstanceID
					active = s.PageVisible() && s.ShownPageViewID() == page.InstanceID
				}
				nav("nav-view-"+key, icon, title, active, func() {
					// An already-open page, including a restored page whose
					// contribution is missing, is focused by its stored entry.
					// A contribution entry with no instance opens a fresh one,
					// which multi Pages always do.
					if page.InstanceID != "" && s.ShowPage(page.InstanceID) {
						c.Invalidate()
						return
					}
					request := appview.OpenRequest{
						ViewID:    viewID,
						Placement: domainplugin.PlacementPage,
					}
					if page.Multi {
						request.Mode = appview.OpenNewInstance
					}
					if _, err := s.OpenView(request); err == nil {
						c.Invalidate()
					}
				})
			}
		},
		SettingsLabel: m.NavSettings(),
		Settings:      s.RequestSettings,
	}
}

// brand heads the sidebar: the app's mark and name.
func brand(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) {
	ui.Row(c).FillWidth().Height(40).Padding(0, 8).Gap(10).AlignItems(ui.Center).Margin(0, 0, 8, 0).Children(func() {
		if mark := s.BrandMark(); mark != nil {
			ui.Image(c, mark).Size(28, 28).Shrink(0)
		} else {
			ui.Box(c).Size(28, 28).Radius(8).Background(t.Accent).Center().TextColor(t.AccentText).
				Children(func() { kit.IconSized(c, icons.SquareTerminal, kit.M(c).Icon.Regular) })
		}
		ui.Text(c, m.AppName()).FontSize(kit.M(c).Font.Title3).FontWeight(700).SingleLine()
	})
}

// homeTabs are the Tab bar's fixed home and SFTP Tabs.
func homeTabs(c *ui.Context, s *state.State, m locales.Messages) {
	if _, tab := kit.Tab(c, kit.TabWork, kit.TabSpec{Key: "tab-home", Icon: icons.LayoutGrid, Title: m.NavVault(), Fixed: true, Active: homeVisible(s)}); tab.Clicked {
		s.ShowHome()
		c.Invalidate()
	}
	if s.SFTPTabShown() {
		if _, tab := kit.Tab(c, kit.TabWork, kit.TabSpec{Key: "tab-sftp", Icon: icons.FolderOpen, Title: m.NavSftp(), Fixed: true, Active: s.SFTPVisible()}); tab.Clicked {
			s.ShowSFTP()
			c.Invalidate()
		}
	}
}

// homeSurface draws the home Tab's chosen page.
func homeSurface(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme) {
	if entry, reason, ok := s.VaultPluginSection(); ok {
		status := m.SettingsPluginsStatusDisabled()
		if entry.Status == domainplugin.VaultSectionUnavailable {
			status = m.PluginWebviewUnavailable()
		}
		if reason == "" {
			reason = status
		}
		icon := icons.AppWindow
		if entry.Icon != "" && icons.Has(entry.Icon) {
			icon = entry.Icon
		}
		placeholder(c, icon, entry.Title, reason)
		return
	}
	if s.PageVisible() {
		info, _ := s.PageView(s.ShownPageViewID())
		if info.Surface != nil {
			// The shown Page owns the home area, so its View holds the
			// keyboard. The warning above it reports restore state that was
			// dropped without hiding the empty instance.
			page := func() {
				if info.StateDropped {
					kit.Notice(c, icons.TriangleAlert, t.Warning, m.ViewStateDropped(), nil)
				}
				if target, ok := info.Surface.(state.FocusedSurface); ok {
					target.ViewFocused(c, true)
					return
				}
				info.Surface.View(c)
			}
			if info.StateDropped {
				ui.Column(c).FillWidth().FillHeight().Gap(8).Children(page)
				return
			}
			page()
			return
		}
		// A missing or unknown View keeps the page reachable and explains what
		// is unavailable instead of blanking the Workspace.
		placeholder(c, icons.AppWindow, info.Title, m.ViewUnavailable())
		return
	}
	switch {
	case s.LogsVisible():
		if view := s.LogsView(); view != nil {
			view(c)
			return
		}
		placeholder(c, icons.Activity, m.NavLogs(), "")
	case s.MonitorVisible():
		if view := s.MonitorView(); view != nil {
			view(c)
			return
		}
		placeholder(c, icons.Gauge, m.NavMonitor(), "")
	default:
		if view := s.VaultView(); view != nil {
			view(c)
			return
		}
		placeholder(c, icons.LayoutGrid, m.NavVault(), m.VaultPlaceholder())
	}
}

// vaultPageIcon and vaultPageLabel are a Vault page's sidebar entry, as the
// original's Vault sidebar drew them.
func vaultPageIcon(page section.Section) string {
	switch page {
	case section.Keychain:
		return icons.KeyRound
	case section.Proxies:
		return icons.Globe
	case section.Networks:
		return icons.Network
	case section.Forwarding:
		return icons.Plug
	case section.Snippets:
		return icons.FileCode
	case section.KnownHosts:
		return icons.BookMarked
	default:
		return icons.LayoutGrid
	}
}

func vaultPageLabel(m locales.Messages, page section.Section) string {
	switch page {
	case section.Keychain:
		return m.NavKeychain()
	case section.Proxies:
		return m.NavProxies()
	case section.Networks:
		return m.NavNetworks()
	case section.Forwarding:
		return m.NavForwarding()
	case section.Snippets:
		return m.NavSnippets()
	case section.KnownHosts:
		return m.NavKnownHosts()
	default:
		return m.NavHosts()
	}
}

// activeTab draws the active Tab with the window's Pane commands. The owner
// scopes the side panel's per-renderer bookkeeping; the top-down renderer
// draws the same commands from the Dropdown Panel, where it is the only
// window rendering the Workspace. focusEpoch is the renderer's count of focus
// changes, which tells a live Surface its terminal is shown again.
func activeTab(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	owner state.RenderOwner, focusEpoch uint64, wm *workspacePaneMotion) {
	activeTabBody(c, s, m, t, mainTabRef(owner, s, s.ActiveTab(), focusEpoch, wm))
}

// activeTabBody draws one Tab's split tree, the side panel beside it, and the
// notices above them. It is the one renderer shared by the main window and a
// second shell renderer such as the follow view, so neither duplicates the
// split or side panel logic. ref carries the commands that renderer is
// allowed to wire: the main window's ref manages Panes, while a read-only ref
// only looks up, focuses, renames, and retries them.
func activeTabBody(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme, ref tabRef) {
	slots := layout.WorkSlots{Top: func() {
		notices(c, s, m, t)
		terminalPanels(c, s, m, t)
		if snapshot, ok := s.ActiveSnapshot(); ok {
			fresh := s.TakeNoticeToast(snapshot)
			if notice := noticeText(m, snapshot.Notice); notice != "" {
				if sessionNoticeIsBanner(snapshot.Notice.Code) {
					ui.Box(c).FillWidth().Padding(0, 0, 6, 0).Children(func() {
						kit.Notice(c, icons.TriangleAlert, t.Warning, notice, nil)
					})
				} else if fresh {
					c.AddToast(ui.Toast{
						ID:    sessionNoticeToastID + string(snapshot.ID),
						Title: notice,
						Type:  "warning",
					})
				}
			}
		}
	}}
	var panelSpec sidePanelSpec
	var panelDrawn bool
	if root, focus, ok := ref.tree(); ok {
		ordinal := 0
		ref.split = !root.IsPane()
		ref.status = activeStatus(s, m, t)
		slots.Panes = func() {
			// The wrapper records the region every final split box is
			// computed in. It fills the WorkLayout's Pane area exactly, so
			// the tree's layout is unchanged.
			region := ui.Column(c).Fill()
			if ref.motion != nil {
				ref.motion.recordRegion(region)
			}
			region.Children(func() { paneTree(c, s, m, t, ref, root, focus, &ordinal) })
		}
		dock := s.FilesDock()
		window, _ := c.Size()
		width := window
		if dock != state.DockBottom {
			width = *s.FilesWidth(window)
		}
		files := s.FilesViewFor(ref.owner, ref.id, width)
		spec := sidePanelSpec{
			tab: ref.id, dock: dock,
			ids: s.SideTools(ref.id), chosen: s.SideTool(ref.id), tool: files,
		}
		var reveal *layout.PanelReveal
		draw := files != nil
		if ref.motion != nil {
			// A close keeps drawing the panel the user saw while its slot
			// shrinks, even though the state has closed it.
			spec, reveal, draw = ref.motion.panel.panelFrame(files != nil, spec)
		}
		if draw {
			panelSpec = spec
			panelDrawn = true
			slots.Panel = func() { sidePanelView(c, s, m, t, spec) }
			slots.Dock = layoutDock(spec.dock)
			slots.PanelReveal = reveal
			if ref.motion != nil && ref.motion.mode.labels {
				slots.PanelLabel = "side-panel"
			}
			slots.Width, slots.Ratio = s.FilesWidth(window), s.FilesRatio()
		}
	}
	layout.WorkLayout(c, slots)
	// The Pane overlays are window-level and are built after the final
	// layout, so every Pane's box and grid are already the final ones.
	if ref.motion != nil {
		ref.motion.drawOverlay(c, ref, t, m)
		if panelDrawn {
			ref.motion.panel.notePanel(panelSpec)
			// The drawer paints the tool from its captured spec after the
			// state has closed the panel; hold it alive until the panel
			// leaves.
			s.HoldSideToolFor(ref.owner, panelSpec.chosen)
		}
	}
}

// layoutDock is the layout's edge for the side panel's dock.
func layoutDock(dock state.PanelDock) layout.Dock {
	switch dock {
	case state.DockRight:
		return layout.DockRight
	case state.DockBottom:
		return layout.DockBottom
	}
	return layout.DockLeft
}

// sidePanelView is a Session Tab's side panel, as the original's: a strip of
// tools along the top (SFTP, Scripts, History, Theme, System, Notes), the
// panel's dock and close at its end, and the chosen tool below. spec is the
// frame's captured panel, so a closing drawer keeps painting the same strip
// and tool the user last saw after the state has closed the panel.
func sidePanelView(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	spec sidePanelSpec) ui.Element {
	// The panel shares the terminal's background, as the original's, with a
	// line under its strip; the macOS style raises it as a card.
	panel := ui.Column(c).Fill().MinWidth(0).Background(kit.CardInnerFill(t, t.Background))
	panel.Children(func() {
		chosen, tools := -1, make([]kit.Segment, len(spec.ids))
		for i, id := range spec.ids {
			icon, label := sideToolFace(s, m, id)
			// Each button keys its tool's identity, so a tool's state
			// follows it however the strip changes.
			tools[i] = kit.Segment{Key: "side-tool-" + string(id), Label: label, Icon: icon}
			if id == spec.chosen {
				chosen = i
			}
		}
		if kit.ToolStrip(c, tools, &chosen, m.SessionFilesPanel(), func() {
			sidePanelControls(c, s, m, spec.tab, spec.dock)
		}) {
			if chosen >= 0 && chosen < len(spec.ids) {
				s.SetSideTool(spec.tab, spec.ids[chosen])
				c.Invalidate()
			}
		}
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			// A View aside whose contribution is gone still owns its slot; the
			// placeholder explains it instead of leaving the panel blank.
			if s.SideViewUnavailable(spec.chosen) {
				placeholder(c, icons.AppWindow, s.SideViewLabel(spec.chosen), m.ViewUnavailable())
				return
			}
			spec.tool(c)
		})
	})
	return panel
}

// sidePanelControls are the side panel's dock menu and close button.
func sidePanelControls(c *ui.Context, s *state.State, m locales.Messages, tab model.TabID, dock state.PanelDock) {
	sidePanelButton(c, dockIcon(dock), m.SettingsSidePanelDock()).Menu(func(menu *ui.Menu) {
		for _, option := range []struct {
			dock  state.PanelDock
			label string
		}{
			{state.DockLeft, m.SettingsDockLeft()},
			{state.DockRight, m.SettingsDockRight()},
			{state.DockBottom, m.SettingsDockBottom()},
		} {
			if menu.Item(option.label).Checked(dock == option.dock).Chosen() {
				s.SetFilesDock(option.dock)
			}
		}
	})
	if sidePanelButton(c, icons.X, m.SidePanelClose()).Clicked() {
		s.CloseFiles(tab)
	}
}

// dockIcon is the glyph of a side panel docked at dock.
func dockIcon(dock state.PanelDock) string {
	switch dock {
	case state.DockRight:
		return icons.PanelRight
	case state.DockBottom:
		return icons.PanelBottom
	}
	return icons.PanelLeft
}

// sideToolFace is a side panel tool's icon and name in the strip. A View
// contribution's title comes from its own declaration or instance.
func sideToolFace(s *state.State, m locales.Messages, id state.SideToolID) (string, string) {
	if label := s.SideViewLabel(id); label != "" {
		return icons.AppWindow, label
	}
	switch id {
	case state.SideScripts:
		return icons.Zap, m.SidePanelScripts()
	case state.SideHistory:
		return icons.History, m.SidePanelHistory()
	case state.SideTheme:
		return icons.Palette, m.SidePanelTheme()
	case state.SideSystem:
		return icons.Activity, m.SidePanelSystem()
	}
	return icons.FolderTree, "SFTP"
}

// sidePanelButton is one of the strip's 28-DIP icon buttons.
func sidePanelButton(c *ui.Context, icon, label string) ui.Element {
	return kit.IconButtonWith(c, icon, label, kit.IconOptions{Role: kit.IconCard})
}

// sessionTone is the color of a Session's status dot: green while it runs
// connected, amber while it connects, red once it failed or stopped.
func sessionTone(t *ui.Theme, snapshot appsession.Snapshot, ok bool) ui.Color {
	if !ok {
		return t.TextMuted
	}
	if snapshot.Connection == appsession.ConnectionStatusError {
		return t.Danger
	}
	switch snapshot.Status {
	case appsession.StatusRunning:
		switch snapshot.Connection {
		case appsession.ConnectionStatusConnecting, appsession.ConnectionStatusReconnecting:
			return t.Warning
		}
		return t.Success
	case appsession.StatusExited, appsession.StatusClosed:
		return t.Danger
	}
	return t.TextMuted
}

// paneStatus is the focused Pane's localized Session status and its tone.
// settled marks a running, connected Session: the header says nothing then,
// as the terminal itself shows the Session is live.
type paneStatus struct {
	text    string
	tone    ui.Color
	settled bool
}

func activeStatus(s *state.State, m locales.Messages, t *ui.Theme) paneStatus {
	snapshot, ok := s.ActiveSnapshot()
	if !ok {
		return paneStatus{}
	}
	settled := snapshot.Status == appsession.StatusRunning &&
		(snapshot.Connection == appsession.ConnectionStatusActive || snapshot.Connection == "")
	// A pixel Pane has no terminal cursor or prompt to say it is live, so its
	// header keeps the connection badge visible. Byte-stream Panes stay
	// settled: their own live screen is the indicator.
	if snapshot.Kind == appsession.KindVNC {
		settled = false
	}
	return paneStatus{text: statusText(m, snapshot), tone: sessionTone(t, snapshot, true), settled: settled}
}

// desktopNoticeText localizes a desktop target failure. Unknown codes render
// nothing, so the UI never shows an untranslated token.
func desktopNoticeText(m locales.Messages, notice state.DesktopNotice) string {
	switch notice {
	case state.DesktopNoticeInvalidTarget:
		return m.DeepLinkProblemInvalid()
	case state.DesktopNoticeUnsupportedTarget:
		return m.DeepLinkProblemUnsupported()
	case state.DesktopNoticeLocalShellFallback:
		return m.CustomShellUnavailable()
	}
	return ""
}

// sessionNoticeIsBanner reports whether a Session notice stays above the
// terminal for the Session's lifetime instead of announcing itself once. Only
// the VNC plaintext warning names a condition the Session lives with, which a
// toast would hide after a few seconds; every other notice reports an outcome
// of opening or running the Session — a failure, a fallback, or a one-time
// import marker — and is news.
func sessionNoticeIsBanner(code appsession.NoticeCode) bool {
	return code == appsession.NoticeVNCPlaintext
}

// noticeText localizes a non-fatal Session notice. Unknown codes render
// nothing, so the UI never shows an untranslated token.
func noticeText(m locales.Messages, notice *appsession.Notice) string {
	if notice == nil {
		return ""
	}
	switch notice.Code {
	case appsession.NoticeX11LocalDisplay:
		return m.ConnectionX11DisplayUnavailable(notice.Target)
	case appsession.NoticeX11Cookie:
		return m.ConnectionX11CookieUnavailable(notice.Target)
	case appsession.NoticeX11Channel:
		return m.ConnectionX11ChannelFailed(notice.Target)
	case appsession.NoticeTmuxRestored:
		return m.ConnectionTmuxSessionRestored()
	case appsession.NoticeTmuxNested:
		return m.ConnectionTmuxNested()
	case appsession.NoticeTmuxUnavailable:
		return m.ConnectionTmuxUnavailable()
	case appsession.NoticeETDisplaced:
		return m.ConnectionEternalTerminalDisplaced()
	case appsession.NoticeETResumeFallback:
		return m.ConnectionEternalTerminalResumeUnsupported()
	case appsession.NoticeCaptureHookUnavailable:
		return m.ConnectionCaptureHookUnavailable()
	case appsession.NoticeHostAtuinDetected:
		return m.ConnectionHostAtuinDetected()
	case appsession.NoticeHostAtuinImportFailed:
		return m.ConnectionHostAtuinImportFailed()
	case appsession.NoticeVNCPlaintext:
		return m.ConnectionVNCPlaintextWarning()
	default:
		return ""
	}
}

// statusText localizes a Session snapshot's status. While a Session is
// running the connection indicator (active, reconnecting, error) is the useful
// state; an empty value is treated as active for compatibility. It returns ""
// for a state this slice does not know, so the UI never shows an untranslated
// token.
func statusText(m locales.Messages, snapshot appsession.Snapshot) string {
	// A terminal failure is the useful state even when the Session has already
	// stopped: the exit placeholder must not hide why it stopped.
	if snapshot.Connection == appsession.ConnectionStatusError {
		return m.ConnectionStatusError()
	}
	switch snapshot.Status {
	case appsession.StatusRunning:
		switch snapshot.Connection {
		case appsession.ConnectionStatusConnecting:
			return m.ConnectionStatusConnecting()
		case appsession.ConnectionStatusReconnecting:
			return m.ConnectionStatusReconnecting()
		}
		return m.ConnectionStatusActive()
	case appsession.StatusExited:
		if snapshot.HasExitCode {
			return m.SessionExitedWithCode(snapshot.ExitCode)
		}
		return m.SessionExited()
	case appsession.StatusClosed:
		return m.SessionClosed()
	}
	return ""
}
