package shell

import (
	"bytes"
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	appview "github.com/mslxl/natcatty/application/view"
	appworkspace "github.com/mslxl/natcatty/application/workspace"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// newMultiPageShellGraph builds the Home shell with one multi-instance Page
// contribution, so each sidebar activation opens a fresh page instance.
func newMultiPageShellGraph(t *testing.T) *viewShellGraph {
	t.Helper()
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	if _, err := registry.Register(appview.Owner{PluginID: "acme.shell"}, domainplugin.ViewContribution{
		ID:         "counter",
		Title:      "Counter",
		Placements: []domainplugin.Placement{domainplugin.PlacementPane, domainplugin.PlacementPage},
		Instances:  domainplugin.InstanceMulti,
		Home:       domainplugin.ViewHome{Icon: "▦", Order: 1},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	st := state.NewState(state.WithViews(registry, func(*appview.Instance) (state.Surface, error) {
		return shellViewSurface{}, nil
	}))
	return &viewShellGraph{state: st, registry: registry}
}

// TestShellHomeSidebarOpensANewInstanceForAMultiPage proves a multi Page is
// listed once on Home and every activation opens another instance instead of
// focusing the first.
func TestShellHomeSidebarOpensANewInstanceForAMultiPage(t *testing.T) {
	graph := newMultiPageShellGraph(t)
	tt := ui.NewTester(View(graph.state), 900, 600)
	tt.SetLocale("en")
	graph.state.ShowHome()
	tt.Frame()
	// Each sidebar entry reports its label twice: the button's accessible
	// label and its visible text. One Home entry therefore counts 2, and its
	// contribution glyph renders once.
	if got := countText(tt.Texts(), "Counter"); got != 2 {
		t.Fatalf("Home lists the multi Page %d times, want once: %q", got/2, tt.Texts())
	}
	if got := countText(tt.Texts(), "▦"); got != 1 {
		t.Fatalf("Home draws the contribution glyph %d times, want once: %q", got, tt.Texts())
	}
	for want := 1; want <= 2; want++ {
		item, ok := tt.Find("Counter")
		if !ok {
			t.Fatalf("the Home sidebar lost the View page before open %d: %q", want, tt.Texts())
		}
		tt.ClickAt(item.X+item.W/2, item.Y+item.H/2)
		tt.Frame()
		if got := len(graph.registry.PageInstances(shellCounterViewID)); got != want {
			t.Fatalf("page instances after activation %d = %d, want %d", want, got, want)
		}
		if got := countText(tt.Texts(), "Counter"); got != 2 {
			t.Fatalf("Home lists the multi Page %d times after activation %d: %q",
				got/2, want, tt.Texts())
		}
	}
	if !graph.state.PageVisible() || graph.state.ShownPageViewID() == "" {
		t.Fatalf("no page is visible after the activations (shown %q)",
			graph.state.ShownPageViewID())
	}
}

// TestShellPageWarnsWhenRestoreStateWasDropped proves an oversized Page state
// still opens the instance and renders the visible warning above it.
func TestShellPageWarnsWhenRestoreStateWasDropped(t *testing.T) {
	graph := newMultiPageShellGraph(t)
	oversized := bytes.Repeat([]byte("x"), domainworkspace.MaxViewStateBytes+1)
	graph.state.RestorePlacements([]domainworkspace.RestoredView{{
		Placement:  domainworkspace.ViewPlacementPage,
		InstanceID: "vi-big",
		ViewID:     shellCounterViewID,
		ContextKey: "global",
		Title:      "Counter",
		State:      oversized,
	}})
	if !graph.state.ShowPage("vi-big") {
		t.Fatal("the restored page cannot be shown")
	}
	info, ok := graph.state.PageView("vi-big")
	if !ok || !info.StateDropped || info.Surface == nil || info.Err != nil {
		t.Fatalf("restored page = %+v ok=%v", info, ok)
	}
	tt := ui.NewTester(View(graph.state), 900, 600)
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText(locales.In("en").ViewStateDropped()) {
		t.Fatalf("the page does not warn about dropped state: %q", tt.Texts())
	}
	if countText(tt.Texts(), "view-surface") != 1 {
		t.Fatalf("the empty page instance does not render its surface: %q", tt.Texts())
	}
}

// TestShellPaneWarnsWhenRestoreStateWasDropped proves the View Pane wrapper
// shows the same warning while the instance opens with an empty state.
func TestShellPaneWarnsWhenRestoreStateWasDropped(t *testing.T) {
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	if _, err := registry.Register(appview.Owner{PluginID: "acme.shell"}, domainplugin.ViewContribution{
		ID:         "counter",
		Title:      "Counter",
		Placements: []domainplugin.Placement{domainplugin.PlacementPane},
		Instances:  domainplugin.InstanceSingleton,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	service := appsession.NewService(multiFactory{})
	t.Cleanup(service.CloseAll)
	oversized := bytes.Repeat([]byte("x"), domainworkspace.MaxViewStateBytes+1)
	repo := &viewWorkspaceRepository{payload: domainworkspace.Payload{
		Version:   domainworkspace.PayloadVersion,
		ActiveTab: 0,
		Tabs: []domainworkspace.RestoredTab{{
			ID: "view:vi-big", Number: 1, Title: "Counter",
			Root: domainworkspace.NewPaneNode("pane-view"),
		}},
		Panes: []domainworkspace.RestoredPane{{
			ID: "pane-view",
			PaneDescriptor: domainworkspace.PaneDescriptor{
				Kind: domainworkspace.PaneKindView,
				View: &domainworkspace.ViewPaneDescriptor{
					InstanceID: "vi-big", ViewID: shellCounterViewID,
					ContextKey: "global", Placement: domainworkspace.ViewPlacementPane,
					State: oversized,
				},
			},
		}},
	}}
	st := state.NewState(
		state.WithSessions(service, func(*appsession.Session) (state.Surface, error) {
			return fakeSurface{}, nil
		}),
		state.WithViews(registry, func(*appview.Instance) (state.Surface, error) {
			return shellViewSurface{}, nil
		}),
		state.WithWorkspace(appworkspace.NewService(repo), nil),
	)
	st.Restore(context.Background())
	info, ok := st.PaneInfoAt(0, "pane-view")
	if !ok || !info.StateDropped || info.Surface == nil || info.Err != nil {
		t.Fatalf("restored View Pane = %+v ok=%v", info, ok)
	}
	tt := ui.NewTester(View(st), 900, 600)
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText(locales.In("en").ViewStateDropped()) {
		t.Fatalf("the Pane does not warn about dropped state: %q", tt.Texts())
	}
	if countText(tt.Texts(), "view-surface") != 1 {
		t.Fatalf("the empty Pane instance does not render its surface: %q", tt.Texts())
	}
}
