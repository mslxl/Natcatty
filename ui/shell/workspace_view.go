package shell

import (
	"errors"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"

	"github.com/mslxl/natcatty/domain/model"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	uiconnection "github.com/mslxl/natcatty/ui/connection"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/motion"
	sessionui "github.com/mslxl/natcatty/ui/session"
	"github.com/mslxl/natcatty/ui/shell/state"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// tabRef binds the split renderer to either a main-window Tab, a detached
// Tab, or the main Workspace's active Tab seen through ReadOnlyTab. The
// renderer asks it for the tree and Pane state and hands back focus and
// resize.
type tabRef struct {
	id model.TabID
	// owner is the renderer this ref belongs to. Side-frame bookkeeping is
	// per owner, so the main window and a second renderer cannot stop each
	// other's live tool.
	owner state.RenderOwner
	// focusEpoch counts this renderer's focus changes; a live Surface rebuilds
	// its terminal when the epoch it is shown with differs from the one its
	// terminal was built under.
	focusEpoch uint64
	tree       func() (*domainworkspace.Node, []int, bool)
	pane       func(model.PaneID) (state.PaneInfo, bool)
	// setRatio is nil for a read-only ref: the renderer still draws the split
	// tree but cannot change the Workspace's ratios.
	setRatio func(model.SplitID, float32) bool
	focus    func(model.PaneID) bool
	// managesPanes marks a Tab whose window owns Pane commands, drag/drop, and
	// Pane close. A detached window and a read-only follow renderer hold no
	// split or close commands.
	managesPanes bool
	splitRight   func() error
	splitDown    func() error
	closeFocused func() bool
	detach       func(model.PaneID) bool
	rename       func(model.PaneID, string) bool
	retry        func(model.PaneID) bool
	// reconnect reopens a stopped Pane whose Session cannot recover by itself.
	reconnect func(model.PaneID) bool
	// magnified reports the Tab's zoomed Pane, or "". While set, the Tree
	// renders that Pane alone; its hidden members show no drop zones.
	magnified func() model.PaneID
	// split marks a Tab with more than one Pane: only then does the focused
	// Pane need an outline to tell it apart.
	split bool
	// status is the focused Pane's Session status, shown in its header while
	// it is not settled.
	status paneStatus
	// motion is the window's Pane motion runtime; nil in a renderer that
	// does not animate (the Follow and top-down routes, until their ticket).
	motion *workspacePaneMotion
	// inert draws a still copy of a Tab for a Tab-body transition. It shows
	// the split tree and headers the live Tab shows, but its Surfaces use
	// ViewInert, its header holds no commands, and it never records motion
	// geometry or asks for focus.
	inert bool
}

// mainTabRef binds the split renderer to a Tab in the window that owns it. A
// window renderer holds the full Pane commands; owner scopes the side panel's
// per-renderer bookkeeping, so the main window and the Dropdown Panel's
// top-down route never stop each other's live tool.
func mainTabRef(owner state.RenderOwner, s *state.State, tabIndex int, focusEpoch uint64,
	wm *workspacePaneMotion) tabRef {
	id, _ := s.TabID(tabIndex)
	return tabRef{
		id:         id,
		owner:      owner,
		focusEpoch: focusEpoch,
		motion:     wm,
		tree:       func() (*domainworkspace.Node, []int, bool) { return s.TabTree(tabIndex) },
		pane:       func(id model.PaneID) (state.PaneInfo, bool) { return s.PaneInfoAt(tabIndex, id) },
		setRatio: func(id model.SplitID, ratio float32) bool {
			return s.SetSplitRatio(tabIndex, id, ratio)
		},
		focus:        func(id model.PaneID) bool { return s.FocusPaneID(tabIndex, id) },
		managesPanes: true,
		splitRight:   s.SplitRight,
		splitDown:    s.SplitDown,
		closeFocused: func() bool {
			return s.CloseFocusedPane()
		},
		detach: func(paneID model.PaneID) bool { return s.DetachPane(tabIndex, paneID) },
		rename: func(paneID model.PaneID, title string) bool {
			return s.RenamePane(tabIndex, paneID, title)
		},
		retry:     func(paneID model.PaneID) bool { return s.RetryPane(id, paneID) },
		reconnect: func(paneID model.PaneID) bool { return s.ReconnectPane(id, paneID) },
		magnified: func() model.PaneID {
			// The motion runtime may keep the split (or the Pane that was
			// magnified) on screen while a zoom overlay covers it. It computes
			// that per frame; without it the view would rebuild the tree on
			// the event frame, which the no-reflow contract forbids.
			if wm != nil {
				return wm.effectiveMagnified
			}
			return s.MagnifiedPaneID(tabIndex)
		},
	}
}

// readOnlyTabRef binds the split renderer to a Tab through a ReadOnlyTab. A
// second renderer uses it to draw the main Workspace's active Tab with only
// the non-destructive commands: Pane lookup, focus, rename, and retry. Split,
// close, detach, drag/drop, and ratio writes are left unwired, so the
// renderer cannot change the Workspace's Tab order, active index, or split
// tree.
func readOnlyTabRef(owner state.RenderOwner, tab state.ReadOnlyTab, focusEpoch uint64) tabRef {
	return tabRef{
		id:         tab.ID(),
		owner:      owner,
		focusEpoch: focusEpoch,
		tree:       tab.Tree,
		pane:       tab.PaneInfo,
		focus:      tab.FocusPane,
		rename:     tab.RenamePane,
		retry:      tab.RetryPane,
	}
}

func detachedTabRef(s *state.State, tabID model.TabID) tabRef {
	return tabRef{
		id:       tabID,
		tree:     func() (*domainworkspace.Node, []int, bool) { return s.DetachedTabTree(tabID) },
		pane:     func(id model.PaneID) (state.PaneInfo, bool) { return s.DetachedPaneInfoAt(tabID, id) },
		setRatio: func(id model.SplitID, ratio float32) bool { return s.SetDetachedSplitRatio(tabID, id, ratio) },
		focus:    func(id model.PaneID) bool { return s.FocusDetachedPaneID(tabID, id) },
		rename: func(paneID model.PaneID, title string) bool {
			return s.RenameDetachedPane(tabID, paneID, title)
		},
		retry:     func(paneID model.PaneID) bool { return s.RetryPane(tabID, paneID) },
		reconnect: func(paneID model.PaneID) bool { return s.ReconnectPane(tabID, paneID) },
	}
}

// workTabReveal remembers which work Tab the strip last showed and how wide
// the window was. The strip scrolls sideways, so without this a Tab opened or
// chosen while the strip is scrolled could stay out of view; the active Tab is
// scrolled into view whenever either changes.
type workTabReveal struct {
	active model.TabID
	width  float32
	reveal bool
	// scroll tracks the strip's horizontal scrolling. Its MaxX is the last
	// built frame's overflow. MaxX and the strip's boxes tell a reveal before
	// building whether its scroll and the strip's position transition would
	// fight, and whether the first Tab past the viewport is about to appear;
	// workTabs warps that frame.
	scroll ui.ScrollState
	// boxes are the strip's previous-frame viewport and content boxes. Boxes
	// is written during each build from MyGo's Bounds, which reads the layout
	// of the build before, so the boxes a build reads describe the build
	// before last. They are not trusted for a Tab-open decision unless
	// boxesWidth names the window width that produced them.
	boxes kit.TabStripBoxes
	// boxesWidth is the window width of the build whose layout boxes
	// describes: the width two builds back. A build compares it with the
	// window's width now and warps an open when they differ, because neither
	// the viewport nor the content box then describes the row this frame will
	// lay out. It is updated after every build from the width of the build
	// just ended, which is exactly the layout the next build's Bounds reads
	// (ticket 20).
	boxesWidth float32
	// strip is this view's Tab strip motion bookkeeping.
	strip tabStripMotion
	// canInstant reports that no MyGo transition outside the strip is moving
	// in this window this frame. A strip warp may then call
	// DisableAnimations, which is window-wide, without resting a Pane or body
	// transition; nil keeps the conservative new-generation remount.
	canInstant func() bool
	// labels gives every strip item a test-only Label naming its Tab, so the
	// offscreen Tester can measure the item's animated box (the text inside it
	// collapses with it, and an exit copy is inert). The shell's tests set it
	// through paneMotionMode; a window never does.
	labels bool
}

func newWorkTabReveal() *workTabReveal { return &workTabReveal{} }

// openWillOverflow reports whether a TabOpen's reveal will overflow the strip
// on the frame it is laid out, so the strip event must warp instead of
// starting an enter under the reveal's scroll jump. It answers from the state
// the frame is about to draw, not from widths and boxes measured for earlier
// content:
//
//   - the boxes and the window width that produced them must agree with this
//     frame's window width; a resize makes both the viewport and the content
//     box describe the old layout, and the width-ago layout no longer bounds
//     this frame's row. The build after the boxes' width is current again.
//   - a row without a usable viewport or content box, such as the first build
//     of a remounted generation, has no layout to compare against: warp.
//   - otherwise the row's content width is bounded from the Tabs' current
//     titles and markers and the current Pending Connection labels, each
//     charged its own maximum. A title rename, a dirty marker or a style
//     change is part of that bound on its own frame, and a leaving Tab's
//     record can never be subtracted from content that no longer holds it
//     (ticket 20).
//
// The bound is conservative: an open that would really fit may warp when the
// bound cannot prove it fits, which the narrow-window conflict rule accepts.
// The strip runtime keeps the post-layout actual-MaxX cancel as a backstop for
// a layout this bound could not see, such as the title bar's other controls
// changing width in the same frame.
func (r *workTabReveal) openWillOverflow(c *ui.Context, s *state.State, m locales.Messages, pending []string) bool {
	width, _ := c.Size()
	if width <= 0 || r.boxesWidth <= 0 || width != r.boxesWidth {
		// The boxes were not laid out at this window width (or there are no
		// boxes yet), so their viewport cannot decide this frame's reveal.
		return true
	}
	if r.boxes.Viewport.W <= 0 || r.boxes.Content.W <= 0 {
		// A remounted row has no previous content box; the viewport alone
		// cannot say whether the new row fits.
		return true
	}
	return r.contentWidthBound(c, s, m, pending) > r.boxes.Viewport.W+0.5
}

// The row items a Work Tab contributes beyond its body, and the add control's
// bound. A Tab draws two insertion placeholders in the row; their laid-out
// room is 2 DIPs each in Classic and macOS, and tabInsertionStripsBound
// charges a safe 12 DIPs for both. The add control is a Control.Mini icon
// button; workTabAddSafety covers its margins and rounding, above the 4-DIP
// horizontal margin the row gives it in both styles.
const (
	tabInsertionStripsBound float32 = 12
	workTabAddSafety        float32 = 12
)

// tabRowChildCount is how many children one Work Tab contributes to the strip
// row: the before insertion placeholder, the body and the after placeholder.
// The open bound charges a Tab this many children, and the close-clamp
// prediction takes this many row gaps with the Tab it removes, so a change to
// the row's shape updates both forecasts from one number.
const tabRowChildCount = 3

// tabRowRemoveWidth is the exact content width a Work Tab close takes out of
// the strip row:
//
//	body + 2*tabInsertionStripWidth + tabRowChildCount*WorkTabGap
//
// The row is Row.Gap(g) over [before strip, body, after strip] for every Tab,
// and each insertion strip's margin is bottom-only, so its horizontal room is
// exactly tabInsertionStripWidth. Removing k adjacent children from a gapped
// row removes k gaps: the two between the Tab's three children and the one
// that joins its neighbours. The open bound charges the same child count and a
// conservative tabInsertionStripsBound; a close must use the laid-out widths,
// because subtracting the 12-DIP bound would warp a close that does not clamp
// (ticket 20).
func tabRowRemoveWidth(c *ui.Context, bodyWidth float32) float32 {
	return bodyWidth + 2*tabInsertionStripWidth + tabRowChildCount*kit.WorkTabGap(c)
}

// contentWidthBound is an upper bound of the strip row's content width for the
// Tabs and Pending Connections the state holds now, in the active Interface
// Style. Every row child is charged its own bound and the row's gap between
// every pair of children: each Tab is tabRowChildCount children (two insertion
// strips and the body), each Pending Connection is one, and the add control is
// one.
func (r *workTabReveal) contentWidthBound(c *ui.Context, s *state.State, m locales.Messages, pending []string) float32 {
	children := 1 // the add control
	bound := kit.M(c).Control.Mini + workTabAddSafety
	for index := 0; index < s.TabCount(); index++ {
		info, ok := s.TabInfo(index)
		if !ok {
			continue
		}
		bound += kit.WorkTabWidthBound(c, tabTitle(m, info), tabMarker(m, info)) + tabInsertionStripsBound
		children += tabRowChildCount
	}
	for _, label := range pending {
		bound += pendingRowWidthBound(c, m, label)
		children++
	}
	return bound + kit.WorkTabGap(c)*float32(children-1)
}

// pendingRowWidthBound is an upper bound of one Pending Connection row: its
// horizontal padding, the row gap, the loader icon, the left margin the row
// takes in the strip, and the measured localized label. The laid-out row is
// 46 DIPs of fixed room plus its text in both styles; the extra 8 is safety.
func pendingRowWidthBound(c *ui.Context, m locales.Messages, label string) float32 {
	text, _ := c.MeasureText(0, ui.Span{
		Text: m.ConnectionConnectingTo(label), Size: kit.M(c).Font.Footnote,
	})
	const fixed = 24 + 8 + 4 + 8 // padding + gap + left margin + safety
	return fixed + kit.M(c).Icon.Medium + text
}

// tabEntry is one Tab in the order a build renders. A Tab drop mutates the
// order while the pass runs, so a build renders the snapshot it began with:
// the drop invalidates the frame, and the next build draws the new order.
// Reading the live order mid-pass could reach one Tab twice and give its item
// and insertion strips duplicate keys under one parent.
type tabEntry struct {
	index int
	info  state.TabInfo
}

// workTabs renders the ordered terminal Tabs in the window's Tab bar and the
// button that opens a new one. Each terminal Tab is a drag source; the
// thin gaps on either side of it are the insertion targets that light up
// where a dropped Tab will land. A drop directly on a Tab inserts before it.
func workTabs(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme, reveal *workTabReveal) {
	if reveal == nil {
		reveal = newWorkTabReveal()
	}
	activeID, _ := s.TabID(s.ActiveTab())
	if activeID != "" && activeID != reveal.active {
		reveal.active = activeID
		reveal.reveal = true
	}
	// A resize changes the room the strip has for its Tabs. Reveal the active
	// Tab again so one chosen at a wider window does not stay half cut. The
	// boxes an open's bound reads were laid out for an older width; boxesWidth
	// records that width so the open can tell they no longer describe this
	// frame, and a strip run cannot slide under the resize's reflow (ticket
	// 20).
	width, _ := c.Size()
	previousWidth := reveal.width
	resized := false
	if width > 0 {
		if reveal.width > 0 && width != reveal.width {
			reveal.reveal = true
			resized = true
		}
		reveal.width = width
	}
	revealActive := reveal.reveal
	reveal.reveal = false
	terminal := terminalVisible(s)
	// The strip consumes the same event stream as the body but keeps its own
	// sequence: a strip-only reorder never starts a body run, and a body
	// switch never moves the strip. An overflowing strip whose reveal
	// scrolls on this frame warps instead of sliding under the jump. The
	// reveal's overflow is bounded from the state this frame draws, not from
	// a previous frame's widths, so an open after a resize, a rename, a dirty
	// marker or a style change cannot outgrow the forecast (ticket 20). The
	// strip runtime still reads the actual overflow after the build and
	// cancels an enter the bound could not foresee.
	// The pending rows and the Tab order are read once, before the build: a
	// drop mutates the order mid-pass, and the prediction, the run rules and
	// the row must describe the same frame. The row this build will draw is
	// recorded before beginFrame so a running strip can tell whether the row
	// it started on changed without a strip event, and a reorder can tell
	// whether it moves a pure permutation of the committed row (ticket 20).
	pending := s.PendingConnections()
	overflow := reveal.scroll.MaxX > 0.5
	if event, ok := s.MotionEvent(); ok && event.Kind == motion.TabOpen && revealActive &&
		reveal.openWillOverflow(c, s, m, pending) {
		overflow = true
	}
	// The strip scrolls sideways at the minimum window width. Tabs keep a
	// readable title width instead of shrinking or clipping the last Tab;
	// every Tab stays reachable with the wheel, trackpad or keyboard.
	entries := make([]tabEntry, 0, s.TabCount())
	for index := 0; index < s.TabCount(); index++ {
		if info, ok := s.TabInfo(index); ok {
			entries = append(entries, tabEntry{index: index, info: info})
		}
	}
	reveal.strip.noteCurrentRow(c, m, entries, pending)
	reveal.strip.beginFrame(c, s, tabStripSignals{
		revealActive: revealActive,
		overflow:     overflow,
		resized:      resized,
		scrollX:      reveal.scroll.X,
		maxX:         reveal.scroll.MaxX,
		row:          &reveal.strip.current,
		instant:      reveal.canInstant != nil && reveal.canInstant(),
	})
	// The add control keeps one element identity while Tabs come and go, so an
	// at-rest warp does not lose its keyboard focus; a warp that must remount
	// the row asks it to take the focus back. The strip runtime records the
	// control's focus each build for the next remount.
	var addFocused bool
	added := kit.TabStrip(c, kit.TabWork, kit.TabStripOptions{
		Label: m.WorkTabsLabel(), Height: topBarHeight, Add: m.MenuNewTab(),
		AddKey: workTabAddKey, FocusAdd: reveal.strip.focusAdd(), AddFocused: &addFocused,
		Scroll: &reveal.scroll, Boxes: &reveal.boxes, Generation: reveal.strip.generation,
	}, func() {
		for _, entry := range entries {
			info := entry.info
			if !terminal {
				info.Active = false
			}
			tabInsertionStrip(c, s, t, info.ID, false)
			tabBody(c, s, m, t, entry.index, info, &reveal.strip, revealActive && terminal, reveal.labels)
			tabInsertionStrip(c, s, t, info.ID, true)
		}
		for _, label := range pending {
			pendingTab(c, m, t, label, s.Motion().Enabled)
		}
	})
	// Commit the row this build drew for a later close's clamp prediction: its
	// Tabs in order with the title/marker/bound each was laid out with, the
	// Pending rows, and the style/gap. A close may only be predicted from it
	// while the state still describes this row minus the closing Tab.
	reveal.strip.commitRow(c, pending)
	// The boxes this build wrote describe the build before it, which was laid
	// out at previousWidth. The next build compares that width with its own.
	if width > 0 {
		reveal.boxesWidth = previousWidth
	}
	reveal.strip.noteAddFocus(addFocused)
	if added {
		_ = s.NewTab()
		c.Invalidate()
	}
	quickConnectButton(c, s, m)
}

// tabRadius rounds a Tab's top corners, as the original's rounded-t-md.
const tabRadius float32 = 6

// terminalVisible reports whether the active Tab's Panes are the visible
// surface rather than one of the root surfaces.
func terminalVisible(s *state.State) bool {
	return s.TabCount() > 0 && !s.VaultVisible() && !s.LogsVisible() &&
		!s.MonitorVisible() && !s.SFTPVisible() && !s.PageVisible()
}

// tabInsertionStripWidth is the horizontal room one insertion target takes in
// the row: its 2 DIP placeholder. tabInsertionStripMargin is its 3 DIP bottom
// margin, which adds no horizontal room; the open bound's
// tabInsertionStripsBound is the conservative charge for both placeholders,
// while the close-clamp prediction uses the laid-out
// 2*tabInsertionStripWidth (ticket 20).
const (
	tabInsertionStripWidth  float32 = 2
	tabInsertionStripMargin float32 = 3
)

func tabInsertionStrip(c *ui.Context, s *state.State, t *ui.Theme, target model.TabID, after bool) {
	// The 2px placeholder is a layout target as well as a drop zone. Keying it
	// keeps MyGo's reconciliation stable while keyed Tabs enter, leave and
	// reorder around it; it carries no Transition, so it warps with the layout.
	strip := ui.Column(c).Key(tabInsertionStripKey(target, after)).
		Width(tabInsertionStripWidth).Height(22).Margin(0, 0, tabInsertionStripMargin, 0).Radius(1)
	if drag, over := ui.DragOver[state.DragItem](strip); over &&
		drag.Kind == state.DragKindTab && drag.TabID != target {
		strip.Background(t.Accent)
	}
	if drag, dropped := ui.Drop[state.DragItem](strip); dropped &&
		drag.Kind == state.DragKindTab {
		if s.MoveTab(drag.TabID, target, after) {
			c.Invalidate()
		}
	}
}

// workTabAddKey is the add control's stable element key. It sits after every
// Tab, so its positional identity would otherwise change whenever the Tab
// count does, and a warp that rests the row in place would lose the focus.
const workTabAddKey = "work-tab-add"

// tabInsertionStripKey is the stable element key of one insertion target.
// The target Tab's ID names it, so the placeholder follows the Tab it sits
// beside through a reorder instead of changing identity with its index.
func tabInsertionStripKey(target model.TabID, after bool) string {
	side := "before"
	if after {
		side = "after"
	}
	return "work-tab-gap:" + string(target) + ":" + side
}

// tabStripBoxLabel names a strip item's whole box for the shell's tests; the
// view labels an item only under paneMotionMode's labels.
func tabStripBoxLabel(id model.TabID) string { return "work-tab:" + string(id) }

func tabBody(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme, index int, info state.TabInfo,
	strip *tabStripMotion, reveal, label bool) {
	tabMenu := func(menu *ui.Menu) {
		if menu.Item(m.MenuCloseTab()).Chosen() {
			s.CloseTab(index)
			c.Invalidate()
		}
		if menu.Item(m.TabCloseOthers()).Disabled(s.TabCount() <= 1).Chosen() {
			s.CloseOtherTabs(index)
			c.Invalidate()
		}
		if menu.Item(m.TabCloseRight()).Disabled(index >= s.TabCount()-1).Chosen() {
			s.CloseTabsRight(index)
			c.Invalidate()
		}
		menu.Separator()
		if info.ViewInstanceID != "" {
			// A View Tab follows the View duplicate rule: only a multi-instance
			// View can be copied, and a copy never inherits state. Copying to a
			// Window is the same rule with the Window placement.
			canCopyToWindow := info.ViewMulti &&
				s.ViewAllowsPlacement(info.ViewInstanceID, domainplugin.PlacementWindow)
			if menu.Item(m.TabDuplicate()).Disabled(!info.ViewMulti).Chosen() {
				if _, err := s.DuplicateView(info.ViewInstanceID, info.ViewPlacement); err == nil {
					c.Invalidate()
				}
			}
			if menu.Item(m.TabCopyToNewWindow()).Disabled(!canCopyToWindow).Chosen() {
				if _, err := s.DuplicateView(info.ViewInstanceID, domainplugin.PlacementWindow); err == nil {
					c.Invalidate()
				}
			}
			if menu.Item(m.TabDetach()).Disabled(!s.ViewAllowsPlacement(info.ViewInstanceID, domainplugin.PlacementWindow)).Chosen() {
				if err := s.DetachView(info.ViewInstanceID); err == nil {
					c.Invalidate()
				}
			}
		} else {
			if menu.Item(m.TabDuplicate()).Chosen() {
				_ = s.DuplicateTab(index)
				c.Invalidate()
			}
			if menu.Item(m.TabCopyToNewWindow()).Chosen() {
				_ = s.DuplicateTabToWindow(index)
				c.Invalidate()
			}
			if menu.Item(m.TabDetach()).Chosen() {
				s.DetachTab(index)
				c.Invalidate()
			}
		}
	}
	marker := tabMarker(m, info)
	focus := kit.TabFocusNone
	if strip != nil {
		focus = strip.focusControl(info.ID)
	}
	// The menu and close controls show on the active and the hovered Tab,
	// as the original's; a right-click opens the same menu on any Tab. The
	// strip scrolls sideways, so reveal keeps the active Tab whole when it is
	// opened or selected while the strip is scrolled, and after a resize.
	title := tabTitle(m, info)
	body, tab := kit.Tab(c, kit.TabWork, kit.TabSpec{
		Key:    "work-tab-" + string(info.ID),
		Title:  title,
		Active: info.Active,
		Lead: func() {
			snapshot, ok := s.TabSnapshot(index)
			tone := sessionTone(t, snapshot, ok)
			if s.TabPending(index) {
				tone = t.Warning
			}
			kit.StatusDot(c, tone)
		},
		Marker:      marker,
		Close:       m.CloseGlyph(),
		MenuLabel:   m.TabMenuGlyph(),
		Menu:        tabMenu,
		ContextMenu: tabMenu,
		Focus:       focus,
		Reveal:      reveal,
	})
	body.Drag(state.TabDrag(info.ID))
	if label {
		body.Label(tabStripBoxLabel(info.ID))
	}
	if strip != nil {
		// Record the Tab this pass draws and an upper bound of the body width
		// for the layout it will produce, from the title and marker the build
		// lays out in its current style. LayoutBounds on this pass still
		// describes the layout before it, so a rename or dirty change built on
		// the previous frame would leave a measured record one build old. The
		// close-clamp prediction reads this row; the measured width stays as
		// the strip's observable record (ticket 20).
		strip.noteTabRow(info.ID, title, marker, kit.WorkTabWidthBound(c, title, marker))
		strip.noteWidth(info.ID, body.LayoutBounds().W)
		// Record the focused item control, so a warp that must remount the
		// row can give the same control the focus back.
		strip.noteFocus(info.ID, tab)
		// The strip moves Position and Size only, so the selected fill and the
		// drag-over border change in the same frame. A Tab under the pointer
		// keeps its layout instant: its drag copy follows the pointer, and a
		// Position transition underneath would fight it.
		dragging := body.Dragging()
		if transition, ok := strip.transition(s.Motion(), dragging); ok {
			body.Transition(transition)
		}
		if strip.zIndex(info.ID, dragging) > 0 {
			// The dragged item and a reorder's moving Tab paint above their
			// siblings, so they do not pass under them.
			body.ZIndex(1)
		}
	}
	if tab.Clicked {
		s.SelectTab(index)
		c.Invalidate()
	}
	if tab.Closed {
		s.CloseTab(index)
		c.Invalidate()
	}
	if drag, over := ui.DragOver[state.DragItem](body); over && drag.TabID != info.ID {
		body.Border(1, t.Accent)
	}
	if drag, dropped := ui.Drop[state.DragItem](body); dropped && drag.TabID != info.ID {
		moved := false
		switch drag.Kind {
		case state.DragKindTab:
			moved = s.MoveTab(drag.TabID, info.ID, false)
		case state.DragKindPane:
			moved = s.MovePaneToTab(drag.TabID, drag.PaneID, info.ID)
		}
		if moved {
			c.Invalidate()
		}
	}
}

// pendingTab is a connection still opening, shown after the Tabs. It returns
// its row so the strip's width bound can be checked against the row this
// build drew.
func pendingTab(c *ui.Context, m locales.Messages, t *ui.Theme, label string, animate bool) ui.Element {
	return ui.Row(c).Height(tabHeight).Padding(0, 12).Gap(8).Margin(0, 0, 0, 4).Radius(tabRadius, tabRadius, 0, 0).
		AlignItems(ui.Center).TextColor(t.TextMuted).Children(func() {
		loader := kit.IconSized(c, icons.Loader, kit.M(c).Icon.Medium).TextColor(t.Warning)
		if animate {
			loader.Rotate(loader.Loop("pending-tab-spinner", time.Second, ui.Linear) * 360)
		}
		ui.Text(c, m.ConnectionConnectingTo(label)).FontSize(kit.M(c).Font.Footnote).SingleLine()
	})
}

func tabTitle(m locales.Messages, info state.TabInfo) string {
	number := info.TitleNumber
	if number == 0 {
		number = info.Number
	}
	title := info.Title
	if title == "" {
		title = info.Label
	}
	return composeTabTitle(m, title, number)
}

// tabMarker is the mark a Tab's row draws after its title. It takes room in
// the row, so it is part of the width signature a strip prediction compares:
// a Tab that becomes dirty or clean can widen or narrow without a new title.
func tabMarker(m locales.Messages, info state.TabInfo) string {
	if info.Dirty {
		return m.TabDirtyMarker()
	}
	return ""
}

// TabTitle names a Tab summary the way the tab strip names the Tab. The Quick
// Switcher reuses it, so a Session is found by the title the user sees.
func TabTitle(m locales.Messages, info state.TabSummary) string {
	return composeTabTitle(m, info.Label, info.Number)
}

// composeTabTitle adds the numbered fallback for a Tab with no resolved title.
// A duplicate keeps its source's title, as the original does.
func composeTabTitle(m locales.Messages, label string, number int) string {
	if label == "" {
		return m.LocalSessionTab(number)
	}
	return label
}

// paneTree renders a Tab's split tree with nested binary MyGo splits. A
// horizontal split in the domain is top/bottom, so it renders with
// SplitVerticalPercent; a vertical split is left/right. Dragging a divider
// updates the domain ratio so it survives restore.
func paneTree(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme, ref tabRef, node *domainworkspace.Node, focus []int, ordinal *int) {
	if node == nil {
		return
	}
	// A magnified Pane fills its Tab alone. The other members still exist in
	// the tree and in their Sessions; they are only hidden, so no drop zone
	// or focus target for them is drawn.
	if ref.magnified != nil {
		if ID := ref.magnified(); ID != "" {
			paneView(c, s, m, t, ref, ID, ordinal)
			return
		}
	}
	if node.IsPane() {
		paneView(c, s, m, t, ref, node.PaneID, ordinal)
		return
	}
	ratio := node.Ratio
	if ratio <= 0 || ratio >= 100 {
		ratio = domainworkspace.DefaultRatio
	}
	splitID := node.SplitID
	first := func() { paneTree(c, s, m, t, ref, node.First, focus, ordinal) }
	second := func() { paneTree(c, s, m, t, ref, node.Second, focus, ordinal) }
	var split ui.Element
	if node.Direction == domainworkspace.Horizontal {
		split = ui.SplitVerticalPercent(c, &ratio, first, second)
	} else {
		split = ui.SplitPercent(c, &ratio, first, second)
	}
	if split.Changed() && ref.setRatio != nil {
		ref.setRatio(splitID, ratio)
	}
	split.Fill()
}

func paneView(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme, ref tabRef, paneID model.PaneID, ordinal *int) {
	info, ok := ref.pane(paneID)
	if !ok {
		return
	}
	// The Session menu lives inside the terminal surface, so the shell hands
	// it the Pane commands for this exact Pane. A detached Pane gets the zero
	// value and its split/close items show disabled.
	title := paneTitle(m, info)
	*ordinal++
	paneNumber := *ordinal
	if aware, ok := info.Surface.(interface {
		SetPaneActions(sessionui.PaneActions)
	}); ok && !ref.inert {
		// Rename starts from the connection label, as the original's does, not
		// from a live OSC title that the user did not choose.
		renameStart := info.Label
		if renameStart == "" {
			renameStart = title
		}
		actions := sessionui.PaneActions{
			Title:     renameStart,
			MenuLabel: m.SessionMenuFor(paneNumber),
		}
		// A remote that cannot give each Pane its own screen must not split:
		// every Pane would show the same desktop. The viewer's chrome explains
		// the refusal once the remote has answered.
		splittable := true
		if splitter, ok := info.Surface.(state.ScreenSplitter); ok {
			splittable = splitter.CanSplit()
		}
		if ref.managesPanes && splittable {
			actions.SplitRight = func() {
				ref.focus(info.ID)
				_ = ref.splitRight()
				c.Invalidate()
			}
			actions.SplitDown = func() {
				ref.focus(info.ID)
				_ = ref.splitDown()
				c.Invalidate()
			}
			actions.Detach = func() {
				if ref.detach(info.ID) {
					c.Invalidate()
				}
			}
			actions.Close = func() {
				ref.focus(info.ID)
				ref.closeFocused()
				c.Invalidate()
			}
			actions.Rename = func(newTitle string) {
				if ref.rename != nil && ref.rename(info.ID, newTitle) {
					c.Invalidate()
				}
			}
			if target, ok := paneFiles(s, info); ok {
				tabID := ref.id
				actions.FilesOpen = s.FilesOpen(tabID)
				actions.FilesIcon = dockIcon(s.FilesDock())
				actions.ToggleFiles = func() {
					ref.focus(info.ID)
					s.ToggleFilesTarget(tabID, target)
					c.Invalidate()
				}
			}
		}
		// A stopped Session needs a new dial rather than the eager reconnect
		// the transport owns. Detached Panes keep this action too, so a failed
		// VNC desktop can be reopened from its own window.
		if ref.reconnect != nil {
			actions.Reconnect = func() {
				if ref.reconnect(info.ID) {
					c.Invalidate()
				}
			}
		}
		aware.SetPaneActions(actions)
	}
	tabID := ref.id
	paneCtx := c
	if ref.motion != nil {
		if key, ok := ref.motion.paneKey(paneID); ok {
			paneCtx = c.Key(key)
		}
	}
	column := ui.Column(paneCtx).Fill()
	column.Children(func() {
		if ref.managesPanes {
			paneDropZone(c, s, t, tabID, paneID, domainworkspace.SideTop, true)
		}
		// FillWidth and Grow, not Fill: the drop zones above and below take
		// their 4 DIPs out of the column. A Fill-height row asks for the
		// column's whole height and laid the Pane's bottom 4 DIPs past it
		// (and past the window), where the flow's last padding was clipped.
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			if ref.managesPanes {
				paneDropZone(c, s, t, tabID, paneID, domainworkspace.SideLeft, false)
			}
			bg, draw := wallpaper.Surface(c, t.Background)
			pane := ui.Column(c).Grow(1).FillHeight().MinWidth(0).
				Background(bg)
			if draw != nil {
				pane.Draw(draw)
			}
			pane.Clip()
			// The host-list chord lives on the Pane's focus subtree, not at
			// window scope, so the compose bar's text field and the Vault's
			// search field keep it for typing. A scoped handler also wins over
			// the Backups menu accelerator when the terminal has the keyboard.
			// Detached windows leave the main Vault alone.
			if ref.managesPanes {
				if mods, key, ok := s.HostListChord(); ok {
					pane.OnShortcut(mods, key, func() { s.ToggleHostList() })
				}
			}
			// Naming the Pane region gives assistive technology and the
			// layout tests the Pane's exact box. Several Panes in one window
			// must be distinguishable by their titles.
			pane.Label(m.PaneRegion(paneNumber))
			if ref.split {
				kit.PaneFrame(c, pane, info.Focused)
			}
			if ref.motion != nil {
				if transition, ok := ref.motion.nativeTransition(paneID); ok {
					pane.Transition(transition)
				}
			}
			var body ui.Element
			pane.Children(func() {
				paneHeader(c, s, m, t, ref, info)
				// The real Pane stays whole, live, and focused every frame.
				// While it animates, an opaque mask above it covers its frame,
				// header, and body, and the moving copy draws the same Pane;
				// the keyboard and pointer still reach this one.
				body = ui.Column(c).Grow(1).FillWidth().MinHeight(0)
				body.Children(func() { paneContent(c, s, m, t, ref, info) })
			})
			if ref.motion != nil {
				ref.motion.recordPane(paneID, column.LayoutBounds(), pane.LayoutBounds(), body.LayoutBounds(), ref.split)
			}
			if ref.managesPanes {
				paneDropZone(c, s, t, tabID, paneID, domainworkspace.SideRight, false)
			}
		})
		if ref.managesPanes {
			paneDropZone(c, s, t, tabID, paneID, domainworkspace.SideBottom, true)
		}
	})
}

// paneDropZone is one side target for moving a Pane: a thin gutter that
// lights while a Pane is dragged over it. A drag of the Pane itself never
// lights it: a Pane cannot be dropped on itself.
func paneDropZone(c *ui.Context, s *state.State, t *ui.Theme,
	tabID model.TabID, paneID model.PaneID, side domainworkspace.Side, horizontal bool) {
	var zone ui.Element
	if horizontal {
		zone = ui.Column(c).Height(4).FillWidth().Radius(2)
	} else {
		// FillHeight, not Fill: a side zone is a few DIPs wide, and Fill
		// would claim the row's whole width and squeeze the Pane beside it.
		zone = ui.Column(c).Width(4).FillHeight().Radius(2)
	}
	if drag, over := ui.DragOver[state.DragItem](zone); over &&
		drag.Kind == state.DragKindPane &&
		s.CanMovePane(drag.TabID, drag.PaneID, tabID, paneID, side) {
		// Ask the same plan the drop will use, so a Pane on itself, a hidden
		// member of a zoomed Tab, or a Tab that closed mid-drag never lights.
		zone.Background(t.Accent)
	}
	if drag, dropped := ui.Drop[state.DragItem](zone); dropped &&
		drag.Kind == state.DragKindPane {
		if s.CanMovePane(drag.TabID, drag.PaneID, tabID, paneID, side) &&
			s.MovePane(drag.TabID, drag.PaneID, tabID, paneID, side) {
			c.Invalidate()
		}
	}
}

// loneHeaderShown reports that a lone Pane draws its header row: a Pending
// placeholder names itself, and a focused Pane with an unresolved Session
// status reports that status. A settled running Session shows no row (the
// terminal already shows it is live). The header and the motion runtime's
// final-rect math both ask this, so the two cannot drift and leave a pinned
// grid one row off.
func loneHeaderShown(info state.PaneInfo, status paneStatus) bool {
	return info.Pending || (info.Focused && status.text != "" && !status.settled)
}

// paneHeader is the Pane's one header row, as the original's terminal
// toolbar: the drag grip of a split Tab, the title, a status only while the
// Session is not simply connected, and at the right the Session's controls
// (Files, the splits, its menu), the window's broadcast and compose toggles
// on the focused Pane, and Close.
func paneHeader(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	ref tabRef, info state.PaneInfo) {
	// A detached window's lone Pane is already named by the window's title
	// bar, as the original's terminal popup, so it shows no header of its own
	// unless it has a status to report. A viewer that owns a per-kind chrome
	// row (VNC) is the exception: that row carries controls the window cannot
	// get anywhere else, so it renders even when the title is suppressed.
	lone := !ref.managesPanes && !ref.split && !ref.inert
	viewerChrome := isViewerChrome(info)
	if lone && !viewerChrome && !loneHeaderShown(info, ref.status) {
		return
	}
	header := kit.Bar(c, kit.BarPane).Padding(0, 4, 0, 8).Gap(4)
	header.Children(func() {
		// The grip shows where a drop can land: another Pane of a split Tab,
		// or another Tab.
		if ref.managesPanes && (ref.split || s.TabCount() > 1) {
			handle := ui.Box(c).Label(m.PaneDragHandle()).Size(16, 22).Center().TextColor(t.TextMuted).
				Children(func() { kit.IconSized(c, icons.GripVertical, kit.M(c).Icon.Medium) })
			handle.Drag(state.PaneDrag(ref.id, info.ID))
		}

		if !lone {
			titleElement := ui.Text(c, paneTitle(m, info)).FontSize(kit.M(c).Font.Caption).FontWeight(600).SingleLine().MinWidth(0).Shrink(1)
			if info.Focused {
				titleElement.TextColor(t.Text)
			} else {
				titleElement.TextColor(t.TextMuted)
			}
			if titleElement.Clicked() && !ref.inert && ref.focus != nil {
				if ref.focus(info.ID) {
					c.Invalidate()
				}
			}
		}
		switch {
		case info.Pending:
			kit.Badge(c, t.Warning, m.PaneConnecting())
		case info.Focused && ref.status.text != "" && !ref.status.settled:
			kit.Badge(c, ref.status.tone, ref.status.text)
		}

		ui.Column(c).Grow(1).MinWidth(0)

		if !ref.managesPanes {
			// A detached window keeps the viewer's own chrome, so scaling,
			// view-only, clipboard, Ctrl-Alt-Del, fullscreen, and grab stay
			// reachable there. Terminal panes keep the original popup layout.
			// The Dropdown Panel's follow and top-down routes also render a
			// Pane here; they are not host windows, so they use the embedded
			// toolbar without fullscreen.
			if viewerChrome {
				renderPaneToolbar(c, ref.owner, info.Surface)
			}
			return
		}
		if info.Focused && info.ByteStream {
			terminalToolbar(c, s, m, t)
		}
		if info.Focused {
			hostToolbar(c, s)
		}
		if info.Err != nil || !renderPaneToolbar(c, ref.owner, info.Surface) {
			paneMenu(c, s, m, ref, info)
		}
		if kit.IconButtonWith(c, icons.X, m.CloseGlyph(), kit.IconOptions{Role: kit.IconTab}).Clicked() {
			ref.focus(info.ID)
			ref.closeFocused()
			c.Invalidate()
		}
	})
}

// isViewerChrome reports whether a Surface asks the shell to render its
// per-kind toolbar even in a window that does not manage Pane commands. The
// marker keeps terminal Surfaces on their existing header placement: only a
// VNC viewer asks for its row in a detached window or the Quake panel.
func isViewerChrome(info state.PaneInfo) bool {
	if info.Err != nil || info.Surface == nil {
		return false
	}
	marker, ok := info.Surface.(interface{ ViewerChrome() bool })
	return ok && marker.ViewerChrome()
}

// renderPaneToolbar draws a Surface's own toolbar and reports whether it did.
// A renderer that is not a host window (the Dropdown Panel) uses the embedded
// form when the Surface offers one, so a control such as fullscreen that only
// works on a real window is not drawn there. Surfaces without an embedded form
// keep their original toolbar.
func renderPaneToolbar(c *ui.Context, owner state.RenderOwner, surface state.Surface) bool {
	if surface == nil {
		return false
	}
	if owner == state.RenderOwnerDropdown {
		if embedded, ok := surface.(interface{ ToolbarEmbedded(*ui.Context) }); ok {
			embedded.ToolbarEmbedded(c)
			return true
		}
	}
	if bar, ok := surface.(interface{ Toolbar(*ui.Context) }); ok {
		bar.Toolbar(c)
		return true
	}
	return false
}

// paneMenu is the Pane commands. A View Pane gets the view menu: move the
// same instance between its declared placements, duplicate only when the
// contribution allows it, detach, and close. Session-only commands stay
// visible but disabled, so a View Pane cannot host a terminal or split into
// one. A failed or connecting Session Pane keeps the original menu.
func paneMenu(c *ui.Context, s *state.State, m locales.Messages, ref tabRef, info state.PaneInfo) {
	kit.IconButtonWith(c, icons.EllipsisVertical, m.PaneMenuGlyph(), kit.IconOptions{Role: kit.IconTab}).Menu(func(menu *ui.Menu) {
		if info.ViewInstanceID != "" {
			menu.Item(m.PaneSplitRight()).Disabled(true)
			menu.Item(m.PaneSplitDown()).Disabled(true)
			menu.Separator()
			for _, placement := range info.ViewPlacements {
				if placement == info.ViewPlacement {
					continue
				}
				if placement == domainplugin.PlacementPage && info.ViewMulti {
					// Page is a singleton slot; a multi-instance view can never
					// enter it, so the menu must not offer the move.
					continue
				}
				label := viewPlacementLabel(m, placement)
				if label == "" {
					continue
				}
				if menu.Item(label).Chosen() {
					if err := s.MoveView(info.ViewInstanceID, placement); err == nil {
						c.Invalidate()
					}
				}
			}
			if info.ViewMulti {
				if menu.Item(m.ViewDuplicate()).Chosen() {
					if _, err := s.DuplicateView(info.ViewInstanceID, info.ViewPlacement); err == nil {
						c.Invalidate()
					}
				}
			}
			menu.Separator()
			if menu.Item(m.PaneDetach()).Disabled(
				!s.ViewAllowsPlacement(info.ViewInstanceID, domainplugin.PlacementWindow)).Chosen() {
				if err := s.DetachView(info.ViewInstanceID); err == nil {
					c.Invalidate()
				}
			}
		} else {
			sessionPane := info.Kind == "" || info.Kind == domainworkspace.PaneKindSession
			if menu.Item(m.PaneSplitRight()).Disabled(!sessionPane).Chosen() {
				ref.focus(info.ID)
				_ = ref.splitRight()
				c.Invalidate()
			}
			if menu.Item(m.PaneSplitDown()).Disabled(!sessionPane).Chosen() {
				ref.focus(info.ID)
				_ = ref.splitDown()
				c.Invalidate()
			}
			menu.Separator()
			if menu.Item(m.PaneDetach()).Chosen() {
				if ref.detach(info.ID) {
					c.Invalidate()
				}
			}
		}
		menu.Separator()
		if menu.Item(m.PaneClose()).Chosen() {
			ref.focus(info.ID)
			ref.closeFocused()
			c.Invalidate()
		}
	})
}

// viewPlacementLabel is a View Pane's Move-to label for one placement.
func viewPlacementLabel(m locales.Messages, placement domainplugin.Placement) string {
	switch placement {
	case domainplugin.PlacementPane:
		return m.ViewMovePane()
	case domainplugin.PlacementTab:
		return m.ViewMoveTab()
	case domainplugin.PlacementPage:
		return m.ViewMovePage()
	case domainplugin.PlacementWindow:
		return m.ViewMoveWindow()
	case domainplugin.PlacementAside:
		return m.ViewMoveAside()
	}
	return ""
}

// paneFiles reports what the Pane's Files button browses: the Session's
// endpoint for an SSH-based transport (SSH, Mosh, ET), or this computer for a
// local one. An unsaved Quick Connect Session has no Host record but still
// reaches its endpoint with the credential the Session holds. Other Sessions,
// such as serial, Telnet, and VNC, have no file system to show.
func paneFiles(s *state.State, info state.PaneInfo) (state.FilesTarget, bool) {
	if !s.FilesAvailable() {
		return state.FilesTarget{}, false
	}
	owner, ok := info.Surface.(interface{ Session() *appsession.Session })
	if !ok || owner.Session() == nil {
		return state.FilesTarget{}, false
	}
	return state.FilesTargetFor(owner.Session(), info.Label)
}

// paneTitle is the Pane's display name: the Session's resolved title (which
// may be the shell-reported OSC title), or the numbered local-session name
// when the Session has neither.
func paneTitle(m locales.Messages, info state.PaneInfo) string {
	if info.Title != "" {
		return info.Title
	}
	if info.Label != "" {
		return info.Label
	}
	if info.Kind != "" && info.Kind != domainworkspace.PaneKindSession {
		// A View or unknown placeholder has no Session number to name it.
		return m.PaneOpenFailed()
	}
	return m.LocalSessionTab(info.Number)
}

func paneContent(c *ui.Context, s *state.State, m locales.Messages, t *ui.Theme,
	ref tabRef, info state.PaneInfo) {
	if ref.inert {
		// A still copy: the Surface paints its retained screen without taking
		// focus, rebuilding a terminal, or resizing a grid.
		// A still copy shares the frame with the live Pane, which owns the
		// history's scroll state; this copy must not bind it a second time.
		paneMotionBody(c, m, t, info, s.Motion().Enabled, nil)
		return
	}
	switch {
	case info.Err != nil:
		// A missing Host cannot come back by retrying, so it keeps the shell's
		// own text and offers no control. Every other failure is localized from
		// its typed connection error and can be retried in place.
		message := m.PaneOpenFailed()
		retryable := true
		if errors.Is(info.Err, state.ErrHostUnavailable) {
			message = m.PaneHostMissing()
			retryable = false
		} else if errors.Is(info.Err, state.ErrUnavailablePane) {
			// A View or unknown content kind cannot be opened by this build;
			// retrying would only repeat the same outcome. A View explains that
			// its contribution is missing instead of showing a Session failure.
			if info.Kind == domainworkspace.PaneKindView {
				message = m.ViewUnavailable()
			}
			retryable = false
		} else if problem := uiconnection.ProblemTextFor(m, info.Err); problem != "" {
			message = problem
		}
		ui.Column(c).Fill().Padding(24).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(44, 44).Radius(12).Background(t.Danger.Alpha(0.1)).Center().TextColor(t.Danger).
				Children(func() { ui.Icon(c, icons.Lucide(icons.TriangleAlert)).Size(20, 20) })
			ui.Text(c, message).FontSize(kit.M(c).Font.Callout).MaxWidth(420).TextColor(uitheme.DangerText(t))
			if info.Target != "" {
				ui.Text(c, info.Target).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted).SingleLine()
			}
			if !retryable {
				return
			}
			retry := kit.PrimaryButton(c, icons.RefreshCw, m.SessionMenuReconnect())
			// The focused Pane owns the keyboard, so Enter and Space reconnect
			// it. A Pane that is not focused must not steal the keyboard.
			if info.Focused {
				retry.AutoFocus()
			}
			if retry.Clicked() && ref.retry != nil && ref.retry(info.ID) {
				c.Invalidate()
			}
		})
	case info.Surface != nil:
		// The focused Pane's terminal takes the keyboard; every other Pane
		// renders without asking for it, so a split cannot steal the focus.
		if setter, ok := info.Surface.(state.FocusEpochSetter); ok {
			setter.SetFocusEpoch(ref.focusEpoch)
		}
		// Oversized restore state is reported above the empty View.
		content := func() {
			if target, ok := info.Surface.(state.FocusedSurface); ok {
				target.ViewFocused(c, info.Focused)
				return
			}
			info.Surface.View(c)
		}
		if info.StateDropped {
			ui.Column(c).FillWidth().FillHeight().Gap(8).Children(func() {
				kit.Notice(c, icons.TriangleAlert, t.Warning, m.ViewStateDropped(), nil)
				content()
			})
			return
		}
		content()
	default:
		// A Pane whose Session is still opening shows the state, the endpoint,
		// and the dial's stages so far, so the Tab is useful while the dial
		// runs.
		ui.Column(c).Fill().Padding(24).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			spinner := ui.Icon(c, icons.Lucide(icons.Loader)).Size(22, 22).TextColor(t.Warning)
			if s.Motion().Enabled {
				spinner.Rotate(spinner.Loop("pane-connecting-spinner", time.Second, ui.Linear) * 360)
			}
			ui.Text(c, m.PaneConnecting()).TextColor(t.TextMuted).FontSize(kit.M(c).Font.Callout)
			if info.Target != "" {
				ui.Text(c, info.Target).TextColor(t.TextMuted).FontSize(kit.M(c).Font.Footnote).SingleLine()
			}
			connectTimeline(c, m, t, info.Connect, ref.motion.connectScrollFor(info.ID))
		})
	}
}

// connectTimelineShown bounds how many dial stages a Pane without a retained
// scroll state lists at once.
const connectTimelineShown = 8

// connectTimelineMaxHeight bounds the dial history's visible height. A long
// jump chain or a multi-factor login can report dozens of steps; the history
// scrolls, following the newest stage until the user scrolls up.
const connectTimelineMaxHeight = 170

// connectTimeline draws a dial's reported stages, oldest first, so a Pane
// shows how far a multi-hop connection has come rather than only its latest
// step. Earlier stages are muted history with a check; the newest is the
// current stage and is highlighted. A nil scroll state (a read-only renderer)
// falls back to the newest few steps without scrolling.
func connectTimeline(c *ui.Context, m locales.Messages, t *ui.Theme,
	progress []appsession.ConnectProgress, scroll *ui.ScrollState) {
	if len(progress) == 0 {
		return
	}
	if scroll == nil {
		hidden := len(progress) - connectTimelineShown
		if hidden < 0 {
			hidden = 0
		}
		connectTimelineLines(c, m, t, progress[hidden:], hidden > 0)
		return
	}
	// Follow the newest stage unless the user scrolled up from the end.
	if scroll.Y >= scroll.MaxY {
		scroll.Y = math.MaxFloat32
	}
	ui.Scroll(c).MaxHeight(connectTimelineMaxHeight).TrackScroll(scroll).Children(func() {
		connectTimelineLines(c, m, t, progress, false)
	})
}

func connectTimelineLines(c *ui.Context, m locales.Messages, t *ui.Theme,
	progress []appsession.ConnectProgress, truncated bool) {
	ui.Column(c).Gap(3).AlignItems(ui.Center).Children(func() {
		if truncated {
			ui.Text(c, "…").TextColor(t.TextMuted).FontSize(kit.M(c).Font.Footnote)
		}
		for i, step := range progress {
			text := uiconnection.ConnectStageText(m, step)
			if text == "" {
				continue
			}
			current := i == len(progress)-1
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				if !current {
					ui.Icon(c, icons.Lucide(icons.CircleCheck)).Size(11, 11).TextColor(t.TextMuted.Alpha(0.7))
				}
				color := t.TextMuted
				if current {
					color = t.Text
				}
				ui.Text(c, text).TextColor(color).FontSize(kit.M(c).Font.Footnote).SingleLine()
			})
		}
	})
}
