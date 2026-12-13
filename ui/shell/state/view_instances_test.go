package state

import (
	"bytes"
	"context"
	"testing"

	appview "github.com/mslxl/natcatty/application/view"
	appworkspace "github.com/mslxl/natcatty/application/workspace"
	"github.com/mslxl/natcatty/domain/model"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
)

// TestMultiPageInstancesKeepIndependentStateAcrossRestore opens two instances
// of one multi Page, gives each its own state, and restores both by their
// stable instance ids.
func TestMultiPageInstancesKeepIndependentStateAcrossRestore(t *testing.T) {
	source := newPlacementFixture(t, domainplugin.InstanceMulti,
		domainplugin.PlacementPage, domainplugin.PlacementPane, domainplugin.PlacementAside)
	if _, err := source.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPage,
	}); err != nil {
		t.Fatalf("first page open: %v", err)
	}
	pages := source.registry.PageInstances(counterViewID)
	if len(pages) != 1 {
		t.Fatalf("page instances = %d, want 1", len(pages))
	}
	first := pages[0]
	if err := first.SetState([]byte("first state")); err != nil {
		t.Fatalf("first SetState: %v", err)
	}

	if _, err := source.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPage,
		Mode: appview.OpenNewInstance,
	}); err != nil {
		t.Fatalf("second page open: %v", err)
	}
	pages = source.registry.PageInstances(counterViewID)
	if len(pages) != 2 {
		t.Fatalf("page instances after the second open = %d, want 2", len(pages))
	}
	var second *appview.Instance
	for _, page := range pages {
		if page.ID() != first.ID() {
			second = page
		}
	}
	if second == nil {
		t.Fatal("the second page open reused the first instance")
	}
	if err := second.SetState([]byte("second state")); err != nil {
		t.Fatalf("second SetState: %v", err)
	}
	if source.factory != 2 {
		t.Fatalf("factories = %d, want one surface per page instance", source.factory)
	}
	if info, ok := source.state.PageView(second.ID()); !ok || !info.Visible || info.StateDropped {
		t.Fatalf("second page = %+v ok=%v", info, ok)
	}
	if info, ok := source.state.PageView(first.ID()); !ok || info.Visible {
		t.Fatalf("first page = %+v ok=%v", info, ok)
	}

	payload := source.state.WorkspacePayload()
	restoredByID := make(map[string]domainworkspace.RestoredView)
	for _, view := range payload.Views {
		if view.Placement == domainworkspace.ViewPlacementPage {
			restoredByID[view.InstanceID] = view
		}
	}
	if len(restoredByID) != 2 {
		t.Fatalf("page descriptors = %+v, want both instances", payload.Views)
	}
	if got := restoredByID[first.ID()]; got.ViewID != counterViewID ||
		string(got.State) != "first state" || got.StateDropped {
		t.Fatalf("first page descriptor = %+v", got)
	}
	if got := restoredByID[second.ID()]; got.ViewID != counterViewID ||
		string(got.State) != "second state" || got.StateDropped {
		t.Fatalf("second page descriptor = %+v", got)
	}

	target := newPlacementFixture(t, domainplugin.InstanceMulti,
		domainplugin.PlacementPage, domainplugin.PlacementPane, domainplugin.PlacementAside)
	target.state.RestorePlacements(payload.Views)
	restored := target.registry.PageInstances(counterViewID)
	if len(restored) != 2 {
		t.Fatalf("restored page instances = %d, want 2", len(restored))
	}
	states := make(map[string]string)
	for _, page := range restored {
		states[page.ID()] = string(page.State())
		if page.Closed() {
			t.Fatalf("restored page %q is closed", page.ID())
		}
	}
	if states[first.ID()] != "first state" || states[second.ID()] != "second state" {
		t.Fatalf("restored states = %v, want both instance states", states)
	}
	if target.factory != 2 {
		t.Fatalf("restored factories = %d, want one surface per page", target.factory)
	}
	if info, ok := target.state.PageView(first.ID()); !ok || info.Surface == nil ||
		info.Err != nil || info.StateDropped || info.InstanceID != first.ID() {
		t.Fatalf("restored first page = %+v ok=%v", info, ok)
	}
	if !target.state.ShowPage(second.ID()) || target.state.ShownPageViewID() != second.ID() {
		t.Fatalf("the second restored page cannot be shown; shown = %q",
			target.state.ShownPageViewID())
	}
}

// TestAsidePaneAndPageStayLiveTogether keeps one View in each non-Tab
// container at the same time: the Pane split, the side Aside, and the Home
// Page must all show a live instance and surface.
func TestAsidePaneAndPageStayLiveTogether(t *testing.T) {
	fixture := newPlacementFixture(t, domainplugin.InstanceMulti,
		domainplugin.PlacementPane, domainplugin.PlacementPage, domainplugin.PlacementAside)
	paneTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "pane", Placement: domainplugin.PlacementPane,
	})
	if err != nil || paneTab == "" {
		t.Fatalf("pane open = %q, %v", paneTab, err)
	}
	asideTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "aside", Placement: domainplugin.PlacementAside,
	})
	if err != nil || asideTab != "" {
		t.Fatalf("aside open = %q, %v", asideTab, err)
	}
	pageTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "page", Placement: domainplugin.PlacementPage,
	})
	if err != nil || pageTab != "" {
		t.Fatalf("page open = %q, %v", pageTab, err)
	}

	instances := fixture.registry.Instances()
	if len(instances) != 3 || fixture.factory != 3 {
		t.Fatalf("instances = %d factories = %d, want one per container",
			len(instances), fixture.factory)
	}
	byContext := make(map[string]*appview.Instance)
	for _, instance := range instances {
		if instance.Closed() {
			t.Fatalf("instance %q closed while placed", instance.ID())
		}
		byContext[instance.ContextKey()] = instance
	}
	for _, contextKey := range []string{"pane", "aside", "page"} {
		if byContext[contextKey] == nil {
			t.Fatalf("no live instance for context %q; all = %+v", contextKey, instances)
		}
	}

	if fixture.state.TabCount() != 1 {
		t.Fatalf("tabs = %d, want the Pane's Tab only", fixture.state.TabCount())
	}
	paneID, ok := fixture.state.FocusedPaneID(0)
	if !ok {
		t.Fatal("the Pane Tab has no focused Pane")
	}
	paneInfo, ok := fixture.state.PaneInfoAt(0, paneID)
	if !ok || paneInfo.ViewInstanceID != byContext["pane"].ID() ||
		paneInfo.Surface == nil || paneInfo.Err != nil {
		t.Fatalf("Pane = %+v ok=%v", paneInfo, ok)
	}

	asides := fixture.state.AsideViews()
	if len(asides) != 1 || asides[0].InstanceID != byContext["aside"].ID() ||
		asides[0].Surface == nil || asides[0].Err != nil ||
		asides[0].ContextKey != "aside" {
		t.Fatalf("Asides = %+v", asides)
	}

	page, ok := fixture.state.PageView(byContext["page"].ID())
	if !ok || page.Surface == nil || page.Err != nil || !page.Visible ||
		page.ContextKey != "page" {
		t.Fatalf("Page = %+v ok=%v", page, ok)
	}
	if !fixture.state.PageVisible() ||
		fixture.state.ShownPageViewID() != byContext["page"].ID() ||
		!fixture.state.PageVisibleFor(counterViewID) {
		t.Fatalf("shown page = %q", fixture.state.ShownPageViewID())
	}
}

// TestTwoViewPanesSplitBesideTheTerminalInOneHostTab opens two multi
// instances with an explicit Host Tab target, so both split inside the
// Session Tab instead of opening separate View Tabs. A Tab placement target
// still creates its own Tab: pane and tab remain distinct.
func TestTwoViewPanesSplitBesideTheTerminalInOneHostTab(t *testing.T) {
	fixture := newMixedPlacementFixture(t, domainplugin.InstanceMulti,
		domainplugin.PlacementPane, domainplugin.PlacementTab, domainplugin.PlacementPage)
	if err := fixture.state.NewTab(); err != nil {
		t.Fatalf("NewTab: %v", err)
	}
	tabID, ok := fixture.state.TabID(0)
	if !ok {
		t.Fatal("the Session Tab has no id")
	}
	sessionPane := panesOf(t, fixture.state, 0)[0]

	firstTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "global", Placement: domainplugin.PlacementPane,
		Target: appview.ViewTarget{TabID: string(tabID), Side: domainworkspace.SideRight},
	})
	if err != nil {
		t.Fatalf("first split open: %v", err)
	}
	if firstTab != tabID || fixture.state.TabCount() != 1 {
		t.Fatalf("first open tab = %q tabs = %d, want the Host Tab", firstTab, fixture.state.TabCount())
	}
	if panes := panesOf(t, fixture.state, 0); len(panes) != 2 {
		t.Fatalf("panes after the first split = %v, want terminal and View", panes)
	}
	firstInfo := viewPaneInfoAt(t, fixture.state, 0)
	if firstInfo.ViewPlacement != domainplugin.PlacementPane || firstInfo.Surface == nil {
		t.Fatalf("first View Pane = %+v", firstInfo)
	}
	firstID := firstInfo.ViewInstanceID

	secondTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "global", Placement: domainplugin.PlacementPane,
		Mode:   appview.OpenNewInstance,
		Target: appview.ViewTarget{TabID: string(tabID), Side: domainworkspace.SideBottom},
	})
	if err != nil {
		t.Fatalf("second split open: %v", err)
	}
	if secondTab != tabID || fixture.state.TabCount() != 1 {
		t.Fatalf("second open tab = %q tabs = %d, want the Host Tab", secondTab, fixture.state.TabCount())
	}
	panes := panesOf(t, fixture.state, 0)
	if len(panes) != 3 {
		t.Fatalf("panes after the second split = %v, want terminal and two Views", panes)
	}
	focusedPaneID, ok := fixture.state.FocusedPaneID(0)
	if !ok {
		t.Fatal("the Host Tab has no focused Pane")
	}
	secondInfo, ok := fixture.state.PaneInfoAt(0, focusedPaneID)
	if !ok || !secondInfo.Focused || secondInfo.ViewInstanceID == "" ||
		secondInfo.ViewInstanceID == firstID {
		t.Fatalf("second View Pane = %+v ok=%v; first = %q", secondInfo, ok, firstID)
	}
	if !fixture.state.ViewFocused("acme.view") {
		t.Fatal("the freshly split View Pane does not hold keyboard focus")
	}
	terminal, ok := fixture.state.PaneInfoAt(0, sessionPane)
	if !ok || terminal.Kind != domainworkspace.PaneKindSession || terminal.Surface == nil {
		t.Fatalf("terminal Pane = %+v ok=%v", terminal, ok)
	}
	for _, instance := range fixture.registry.Instances() {
		if instance.Placement() != domainplugin.PlacementPane {
			t.Fatalf("split instance %q placement = %s", instance.ID(), instance.Placement())
		}
	}

	// A Tab target never splits: it opens a separate work Tab.
	thirdTab, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "global", Placement: domainplugin.PlacementTab,
		Mode:   appview.OpenNewInstance,
		Target: appview.ViewTarget{TabID: string(tabID), Side: domainworkspace.SideRight},
	})
	if err != nil {
		t.Fatalf("tab open: %v", err)
	}
	if thirdTab == tabID || fixture.state.TabCount() != 2 {
		t.Fatalf("tab open = %q tabs = %d, want a separate View Tab", thirdTab, fixture.state.TabCount())
	}
	if panes := panesOf(t, fixture.state, 0); len(panes) != 3 {
		t.Fatalf("the Host Tab panes changed to %v on a Tab open", panes)
	}
	thirdID := viewPaneInfoAt(t, fixture.state, 1).ViewInstanceID
	if thirdID == "" || thirdID == firstID || thirdID == secondInfo.ViewInstanceID {
		t.Fatalf("third instance = %q", thirdID)
	}
	if got, _ := fixture.state.TabID(1); got != model.TabID("view:"+thirdID) {
		t.Fatalf("View Tab id = %q, want view:%s", got, thirdID)
	}
}

// TestPreferredViewSidePlacesTheSplit proves the contribution's preferred
// side applies when the open request names no side.
func TestPreferredViewSidePlacesTheSplit(t *testing.T) {
	fixture := newMixedPlacementFixture(t, domainplugin.InstanceSingleton,
		domainplugin.PlacementPane)
	if _, err := fixture.registry.Register(appview.Owner{PluginID: "acme.left"},
		domainplugin.ViewContribution{
			ID:         "lefty",
			Title:      "Lefty",
			Placements: []domainplugin.Placement{domainplugin.PlacementPane},
			Instances:  domainplugin.InstanceSingleton,
			Side:       domainplugin.ViewSideLeft,
		}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := fixture.state.NewTab(); err != nil {
		t.Fatalf("NewTab: %v", err)
	}
	tabID, _ := fixture.state.TabID(0)
	sessionPane := panesOf(t, fixture.state, 0)[0]
	if _, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: "plugin.acme.left.lefty", ContextKey: "global",
		Placement: domainplugin.PlacementPane,
		Target:    appview.ViewTarget{TabID: string(tabID)},
	}); err != nil {
		t.Fatalf("OpenView: %v", err)
	}
	panes := panesOf(t, fixture.state, 0)
	if len(panes) != 2 || panes[0] == sessionPane || panes[1] != sessionPane {
		t.Fatalf("panes = %v, want the View first and the terminal second", panes)
	}
}

// TestViewInstanceStateAccessorsAndFocusedInstance proves the guest-facing
// state accessors address live instances only and that the focused-instance
// handle follows the shown Page.
func TestViewInstanceStateAccessorsAndFocusedInstance(t *testing.T) {
	fixture := newPlacementFixture(t, domainplugin.InstanceMulti,
		domainplugin.PlacementPage, domainplugin.PlacementPane)
	if _, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPage,
	}); err != nil {
		t.Fatalf("page open: %v", err)
	}
	if _, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPane, Mode: appview.OpenNewInstance,
	}); err != nil {
		t.Fatalf("pane open: %v", err)
	}
	pages := fixture.registry.PageInstances(counterViewID)
	if len(pages) != 1 {
		t.Fatalf("page instances = %d", len(pages))
	}
	page := pages[0]

	if !fixture.state.ShowPage(page.ID()) {
		t.Fatalf("show page %q failed", page.ID())
	}
	if got := fixture.state.FocusedViewInstance(); got != page.ID() {
		t.Fatalf("focused instance = %q, want the shown page %q", got, page.ID())
	}
	if state, ok := fixture.state.ViewInstanceState(page.ID()); !ok || len(state) != 0 {
		t.Fatalf("initial state = %q ok=%v", state, ok)
	}
	if err := fixture.state.SetViewInstanceState(page.ID(), []byte("restore")); err != nil {
		t.Fatalf("set state: %v", err)
	}
	if state, ok := fixture.state.ViewInstanceState(page.ID()); !ok || string(state) != "restore" {
		t.Fatalf("state after write = %q ok=%v", state, ok)
	}
	if _, ok := fixture.state.ViewInstanceState("missing"); ok {
		t.Fatal("a missing instance reported state")
	}
	oversized := bytes.Repeat([]byte("x"), domainworkspace.MaxViewStateBytes+1)
	if err := fixture.state.SetViewInstanceState(page.ID(), oversized); err != appview.ErrStateTooLarge {
		t.Fatalf("oversized set = %v", err)
	}
	if state, _ := fixture.state.ViewInstanceState(page.ID()); string(state) != "restore" {
		t.Fatalf("oversized write changed the state to %q", state)
	}
}

// TestViewFocusRoutesToTheFocusedView covers the focus predicate behind the
// view.plugin.<id>.focused when-context: the focused View wins, the terminal
// takes it back when focused, and a shown Page owns it regardless of the
// active Tab's Pane.
func TestViewFocusRoutesToTheFocusedView(t *testing.T) {
	fixture := newMixedPlacementFixture(t, domainplugin.InstanceSingleton,
		domainplugin.PlacementPane, domainplugin.PlacementPage)
	if err := fixture.state.NewTab(); err != nil {
		t.Fatalf("NewTab: %v", err)
	}
	tabID, _ := fixture.state.TabID(0)
	sessionPane := panesOf(t, fixture.state, 0)[0]
	if _, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, ContextKey: "global", Placement: domainplugin.PlacementPane,
		Target: appview.ViewTarget{TabID: string(tabID), Side: domainworkspace.SideRight},
	}); err != nil {
		t.Fatalf("OpenView: %v", err)
	}
	instance := fixture.onlyInstance(t)

	if got := fixture.state.FocusedViewPlugin(); got != "acme.view" {
		t.Fatalf("focused plugin = %q, want the View's plugin", got)
	}
	if !fixture.state.ViewFocused("acme.view") ||
		fixture.state.ViewFocused("acme.other") ||
		fixture.state.ViewFocused("") {
		t.Fatalf("ViewFocused routing = %q", fixture.state.FocusedViewPlugin())
	}

	if !fixture.state.FocusPaneID(0, sessionPane) {
		t.Fatal("focusing the terminal Pane failed")
	}
	if fixture.state.ViewFocused("acme.view") {
		t.Fatal("the terminal Pane kept View focus")
	}

	// Moving the View to its Page while the terminal is focused still gives
	// the Page keyboard focus.
	if err := fixture.state.MoveView(instance.ID(), domainplugin.PlacementPage); err != nil {
		t.Fatalf("MoveView page: %v", err)
	}
	if !fixture.state.PageVisible() || !fixture.state.ViewFocused("acme.view") {
		t.Fatalf("page visible = %v focused plugin = %q",
			fixture.state.PageVisible(), fixture.state.FocusedViewPlugin())
	}
	fixture.state.HidePage()
	if fixture.state.ViewFocused("acme.view") {
		t.Fatal("hiding the Page left the View focused")
	}
}

// TestOversizedViewStateOpensTheInstanceEmptyWithAWarning proves oversized
// restore state is dropped for both a View Pane and a View Page, the instance
// still opens, and the shell reports the drop so the renderer can warn.
func TestOversizedViewStateOpensTheInstanceEmptyWithAWarning(t *testing.T) {
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	if _, err := registry.Register(appview.Owner{PluginID: "acme.view"}, domainplugin.ViewContribution{
		ID:         "counter",
		Title:      "Counter",
		Placements: []domainplugin.Placement{domainplugin.PlacementPane, domainplugin.PlacementPage},
		Instances:  domainplugin.InstanceMulti,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	oversized := bytes.Repeat([]byte("x"), domainworkspace.MaxViewStateBytes+1)
	repo := &memoryWorkspaceRepository{payload: domainworkspace.Payload{
		Version:   domainworkspace.PayloadVersion,
		ActiveTab: 0,
		Tabs: []domainworkspace.RestoredTab{{
			ID: "view:vi-pane", Number: 1, Title: "Counter",
			Root: domainworkspace.NewPaneNode("pane-view"),
		}},
		Panes: []domainworkspace.RestoredPane{{
			ID: "pane-view",
			PaneDescriptor: domainworkspace.PaneDescriptor{
				Kind: domainworkspace.PaneKindView,
				View: &domainworkspace.ViewPaneDescriptor{
					InstanceID: "vi-pane", ViewID: counterViewID,
					ContextKey: "global", Placement: domainworkspace.ViewPlacementPane,
					State: oversized,
				},
			},
		}},
		Views: []domainworkspace.RestoredView{{
			Placement: domainworkspace.ViewPlacementPage,
			ViewID:    counterViewID, ContextKey: "page", Title: "Counter Page",
			State: oversized,
		}},
	}}
	factories := 0
	st := NewState(
		WithViews(registry, func(*appview.Instance) (Surface, error) {
			factories++
			return &fakeViewSurface{}, nil
		}),
		WithWorkspace(appworkspace.NewService(repo), nil),
	)
	st.Restore(context.Background())

	if factories != 2 || len(st.tabs) != 1 {
		t.Fatalf("factories = %d tabs = %d, want both surfaces and the View Tab",
			factories, len(st.tabs))
	}
	paneInfo, ok := st.PaneInfoAt(0, "pane-view")
	if !ok || !paneInfo.StateDropped || paneInfo.Surface == nil || paneInfo.Err != nil {
		t.Fatalf("restored View Pane = %+v ok=%v", paneInfo, ok)
	}
	pageInfo, ok := st.PageView(counterViewID)
	if !ok || !pageInfo.StateDropped || pageInfo.Surface == nil || pageInfo.Err != nil {
		t.Fatalf("restored View Page = %+v ok=%v", pageInfo, ok)
	}
	if len(pageInfo.InstanceID) == 0 {
		t.Fatal("the restored Page has no instance id")
	}
	instances := registry.Instances()
	if len(instances) != 2 {
		t.Fatalf("instances = %d, want the Pane and the Page", len(instances))
	}
	for _, instance := range instances {
		if len(instance.State()) != 0 {
			t.Fatalf("instance %q reopened with %d bytes of state", instance.ID(), len(instance.State()))
		}
	}
}

// TestMultiPageContributionIsListedOnceOnHome proves a multi Page appears in
// the Home navigation exactly once, carrying its Home metadata, while every
// open instance keeps its own entry in the page registry.
func TestMultiPageContributionIsListedOnceOnHome(t *testing.T) {
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	const viewID = "plugin.acme.home.board"
	if _, err := registry.Register(appview.Owner{PluginID: "acme.home"}, domainplugin.ViewContribution{
		ID:         "board",
		Title:      "Board",
		Placements: []domainplugin.Placement{domainplugin.PlacementPage, domainplugin.PlacementPane},
		Instances:  domainplugin.InstanceMulti,
		Home: domainplugin.ViewHome{
			Icon: "▦", Order: 3, LabelKey: "home_board",
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	registry.SetLocalizer(func(_ appview.Owner, key, literal string) string {
		if key == "home_board" {
			return "Boards"
		}
		return literal
	})
	st := NewState(WithViews(registry, func(*appview.Instance) (Surface, error) {
		return &fakeViewSurface{}, nil
	}))
	for open := 0; open < 2; open++ {
		if _, err := st.OpenView(appview.OpenRequest{
			ViewID: viewID, Placement: domainplugin.PlacementPage,
			Mode: appview.OpenNewInstance,
		}); err != nil {
			t.Fatalf("page open %d: %v", open, err)
		}
	}
	if got := len(registry.PageInstances(viewID)); got != 2 {
		t.Fatalf("page instances = %d, want 2", got)
	}
	if got := len(st.PageViews()); got != 2 {
		t.Fatalf("page entries = %d, want 2", got)
	}

	pages := st.HomePages()
	if len(pages) != 1 {
		t.Fatalf("Home pages = %+v, want one entry per contribution", pages)
	}
	page := pages[0]
	if page.ViewID != viewID || !page.Multi || page.InstanceID != "" ||
		page.Icon != "▦" || page.Order != 3 || page.LabelKey != "home_board" ||
		page.Title != "Boards" {
		t.Fatalf("Home page = %+v", page)
	}
}

// TestHostViewContextComesFromTheActiveHostTab proves a host-scoped View
// resolves its context from the Host Tab, never from a guest key, and a
// global View resolves to the global context.
func TestHostViewContextComesFromTheActiveHostTab(t *testing.T) {
	fixture := newMixedPlacementFixture(t, domainplugin.InstanceSingleton,
		domainplugin.PlacementPane)
	const hostViewID = "plugin.acme.host.hostview"
	if _, err := fixture.registry.Register(appview.Owner{PluginID: "acme.host"},
		domainplugin.ViewContribution{
			ID:         "hostview",
			Title:      "Host View",
			Placements: []domainplugin.Placement{domainplugin.PlacementPane},
			Instances:  domainplugin.InstanceSingleton,
			Context:    domainplugin.ViewContextHost,
		}); err != nil {
		t.Fatalf("Register host view: %v", err)
	}
	const globalViewID = "plugin.acme.global.globalview"
	if _, err := fixture.registry.Register(appview.Owner{PluginID: "acme.global"},
		domainplugin.ViewContribution{
			ID:         "globalview",
			Title:      "Global View",
			Placements: []domainplugin.Placement{domainplugin.PlacementPage, domainplugin.PlacementPane},
			Instances:  domainplugin.InstanceSingleton,
			Context:    domainplugin.ViewContextGlobal,
		}); err != nil {
		t.Fatalf("Register global view: %v", err)
	}

	if contextKey, ok := fixture.state.ResolveViewContext(globalViewID, appview.ViewTarget{}); !ok ||
		contextKey != "global" {
		t.Fatalf("global context = %q ok=%v", contextKey, ok)
	}
	if contextKey, ok := fixture.state.ResolveViewContext(hostViewID, appview.ViewTarget{}); ok ||
		contextKey != "" {
		t.Fatalf("a host View resolved %q with no Host Tab", contextKey)
	}

	host := domainvault.Host{
		ID: "host-1", Label: "prod", Hostname: "example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}
	if err := fixture.state.OpenHost(host); err != nil {
		t.Fatalf("OpenHost: %v", err)
	}
	waitFor(t, "the SSH Tab", func() bool {
		fixture.state.Flush()
		return fixture.state.TabCount() == 1
	})
	tabID, ok := fixture.state.TabID(0)
	if !ok {
		t.Fatal("the SSH Tab has no id")
	}
	if contextKey, ok := fixture.state.ResolveViewContext(hostViewID, appview.ViewTarget{}); !ok ||
		contextKey != "host-1" {
		t.Fatalf("active Host context = %q ok=%v", contextKey, ok)
	}
	if contextKey, ok := fixture.state.ResolveViewContext(hostViewID,
		appview.ViewTarget{TabID: string(tabID)}); !ok || contextKey != "host-1" {
		t.Fatalf("targeted Host context = %q ok=%v", contextKey, ok)
	}
	if contextKey, ok := fixture.state.ResolveViewContext(globalViewID,
		appview.ViewTarget{TabID: string(tabID)}); !ok || contextKey != "global" {
		t.Fatalf("global context with a Host Tab = %q ok=%v", contextKey, ok)
	}

	// The active Host Tab is also the split target for a Pane action on the
	// same Host. Another Host, or no active Host, has no target.
	if _, ok := fixture.state.HostViewTarget("host-2"); ok {
		t.Fatal("an unrelated Host got the active Host Tab as its target")
	}
	target, ok := fixture.state.HostViewTarget("host-1")
	if !ok || target.TabID != string(tabID) {
		t.Fatalf("Host view target = %+v ok=%v, want tab %q", target, ok, tabID)
	}
}
