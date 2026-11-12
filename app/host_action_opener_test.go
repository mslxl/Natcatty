package app

import (
	"testing"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	appsession "github.com/mslxl/natcatty/application/session"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// newHostActionTargetShell wires a real plugin surface and a real shell the
// same way app.go does: the surface's Host View opener is openHostActionView
// bound to the shell, and the View Contribution accepts the Host context.
func newHostActionTargetShell(t *testing.T,
	placement domainplugin.Placement) (*state.State, *appview.Registry, *pluginSurface) {
	t.Helper()
	service := appsession.NewService(&wiringFactory{
		transport: &wiringTransport{closed: make(chan struct{})},
	})
	t.Cleanup(service.CloseAll)
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	ref := appplugin.PluginRef{
		ID: "acme.host.actions", Name: "Host Actions", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	if _, err := registry.Register(appview.Owner{PluginID: ref.ID},
		domainplugin.ViewContribution{
			ID:      "panel",
			Title:   "Panel",
			Context: domainplugin.ViewContextHost,
			Placements: []domainplugin.Placement{
				domainplugin.PlacementPane,
				domainplugin.PlacementTab,
				domainplugin.PlacementWindow,
			},
			Instances: domainplugin.InstanceSingleton,
		}); err != nil {
		t.Fatalf("Register View Contribution: %v", err)
	}
	shellState := state.NewState(
		state.WithSessions(service, func(*appsession.Session) (state.Surface, error) {
			return &wiringSurface{id: 1}, nil
		}),
		state.WithViews(registry, func(*appview.Instance) (state.Surface, error) {
			return &wiringSurface{id: 2}, nil
		}),
	)
	surface := newPluginSurface(nil)
	surface.SetViewRegistry(registry)
	surface.SetHostViewOpener(func(viewID, contextKey string,
		placement domainplugin.Placement) error {
		return openHostActionView(shellState, viewID, contextKey, placement)
	})
	if _, err := surface.RegisterHostAction(ref, domainplugin.HostAction{
		ID: "open-panel", Label: "Open panel", View: "panel",
		Placement: placement,
	}); err != nil {
		t.Fatalf("RegisterHostAction: %v", err)
	}
	return shellState, registry, surface
}

// openHostActionTestTab opens a real Host Tab through the shell session path.
func openHostActionTestTab(t *testing.T, shellState *state.State) {
	t.Helper()
	if err := shellState.OpenHost(domainvault.Host{
		ID: "host-1", Label: "Prod", Hostname: "prod.example.test", Port: 22,
		Username: "deploy", Protocol: domainvault.ProtocolSSH,
	}); err != nil {
		t.Fatalf("OpenHost: %v", err)
	}
	for index := 0; index < 500 && shellState.TabCount() == 0; index++ {
		shellState.Flush()
		time.Sleep(time.Millisecond)
	}
	shellState.Flush()
	if shellState.TabCount() == 0 {
		t.Fatal("the Host Tab did not open")
	}
}

// viewPaneIn returns the View Pane of one main-window Tab.
func viewPaneIn(t *testing.T, shellState *state.State, tabIndex int) state.PaneInfo {
	t.Helper()
	root, _, ok := shellState.TabTree(tabIndex)
	if !ok {
		t.Fatalf("Tab %d has no tree", tabIndex)
	}
	for _, paneID := range domainworkspace.CollectPaneIDs(root) {
		info, ok := shellState.PaneInfoAt(tabIndex, paneID)
		if ok && info.Kind == domainworkspace.PaneKindView {
			return info
		}
	}
	return state.PaneInfo{}
}

// TestHostActionViewTargetOpensThroughTheAppGlue runs the registered Host
// action's own Run target, which resolves through the plugin surface into
// openHostActionView. A Pane target splits the active Host Tab; a Tab target
// creates a View Tab; a Window target detaches the View with the Host as its
// context.
func TestHostActionViewTargetOpensThroughTheAppGlue(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		placement domainplugin.Placement
		check     func(t *testing.T, shellState *state.State, registry *appview.Registry)
	}{
		{
			name: "pane splits the active Host Tab", placement: domainplugin.PlacementPane,
			check: func(t *testing.T, shellState *state.State, registry *appview.Registry) {
				if shellState.TabCount() != 1 {
					t.Fatalf("pane target changed the Tab count to %d", shellState.TabCount())
				}
				root, _, _ := shellState.TabTree(0)
				if panes := domainworkspace.CollectPaneIDs(root); len(panes) != 2 {
					t.Fatalf("Host Tab has %d Panes, want a split", len(panes))
				}
				info := viewPaneIn(t, shellState, 0)
				assertHostViewInstance(t, registry, info, domainplugin.PlacementPane)
			},
		},
		{
			name: "tab creates a work Tab", placement: domainplugin.PlacementTab,
			check: func(t *testing.T, shellState *state.State, registry *appview.Registry) {
				if shellState.TabCount() != 2 {
					t.Fatalf("tab target Tab count = %d, want 2", shellState.TabCount())
				}
				info := viewPaneIn(t, shellState, 1)
				assertHostViewInstance(t, registry, info, domainplugin.PlacementTab)
			},
		},
		{
			name:      "window creates a detached surface",
			placement: domainplugin.PlacementWindow,
			check: func(t *testing.T, shellState *state.State, registry *appview.Registry) {
				if shellState.TabCount() != 1 {
					t.Fatalf("window target moved the Host Tab: count %d", shellState.TabCount())
				}
				detached := shellState.DetachedTabIDs()
				if len(detached) != 1 {
					t.Fatalf("detached Tabs = %v, want one", detached)
				}
				root, _, ok := shellState.DetachedTabTree(detached[0])
				if !ok {
					t.Fatal("the detached Tab has no tree")
				}
				var view state.PaneInfo
				for _, paneID := range domainworkspace.CollectPaneIDs(root) {
					info, ok := shellState.DetachedPaneInfoAt(detached[0], paneID)
					if ok && info.Kind == domainworkspace.PaneKindView {
						view = info
					}
				}
				assertHostViewInstance(t, registry, view,
					domainplugin.PlacementWindow)
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			shellState, registry, surface := newHostActionTargetShell(t, testCase.placement)
			openHostActionTestTab(t, shellState)
			actions := surface.HostActions(domainvault.Host{
				ID: "host-1", Label: "Prod",
			})
			if len(actions) != 1 || actions[0].Run == nil {
				t.Fatalf("Host actions = %+v, want one runnable action", actions)
			}
			actions[0].Run()
			testCase.check(t, shellState, registry)
		})
	}
}

// assertHostViewInstance proves a View Pane opened with the declared
// placement and the Host id as its context.
func assertHostViewInstance(t *testing.T, registry *appview.Registry,
	info state.PaneInfo, placement domainplugin.Placement) {
	t.Helper()
	if info.ViewInstanceID == "" {
		t.Fatalf("no View Pane was opened: %+v", info)
	}
	instance, ok := registry.Instance(info.ViewInstanceID)
	if !ok {
		t.Fatalf("View instance %q is not registered", info.ViewInstanceID)
	}
	if instance.ContextKey() != "host-1" {
		t.Fatalf("View context = %q, want host-1", instance.ContextKey())
	}
	if instance.Placement() != placement {
		t.Fatalf("View placement = %q, want %q", instance.Placement(), placement)
	}
}
