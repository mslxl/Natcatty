package state

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

type closePreflightSurface struct {
	mu      sync.Mutex
	started chan struct{}
	release chan error
	closed  bool
}

func newClosePreflightSurface() *closePreflightSurface {
	return &closePreflightSurface{
		started: make(chan struct{}, 4),
		release: make(chan error, 4),
	}
}

func (s *closePreflightSurface) View(c *ui.Context) ui.Element {
	return ui.Text(c, "guarded-view")
}

func (s *closePreflightSurface) BeforeClose(ctx context.Context) error {
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case err := <-s.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *closePreflightSurface) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func (s *closePreflightSurface) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func newClosePreflightFixture(t *testing.T, surface Surface,
	placements ...domainplugin.Placement) (*State, *appview.Registry) {
	t.Helper()
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	if _, err := registry.Register(appview.Owner{PluginID: "acme.view"}, domainplugin.ViewContribution{
		ID:         "counter",
		Title:      "Counter",
		Placements: placements,
		Instances:  domainplugin.InstanceSingleton,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	state := NewState(WithViews(registry, func(*appview.Instance) (Surface, error) {
		return surface, nil
	}))
	return state, registry
}

func awaitPreflight(t *testing.T, surface *closePreflightSurface) {
	t.Helper()
	select {
	case <-surface.started:
	case <-time.After(2 * time.Second):
		t.Fatal("BeforeClose did not start")
	}
}

func TestClosePageWaitsForPreflightAndKeepsRefusedView(t *testing.T) {
	surface := newClosePreflightSurface()
	state, registry := newClosePreflightFixture(t, surface, domainplugin.PlacementPage)
	if _, err := state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPage,
	}); err != nil {
		t.Fatalf("OpenView: %v", err)
	}
	pages := state.PageViews()
	if len(pages) != 1 {
		t.Fatalf("pages = %+v, want one", pages)
	}
	instanceID := pages[0].InstanceID

	if !state.ClosePage(instanceID) {
		t.Fatal("ClosePage reported false")
	}
	awaitPreflight(t, surface)
	if _, ok := state.PageView(instanceID); !ok {
		t.Fatal("the page was removed before BeforeClose settled")
	}
	if surface.isClosed() {
		t.Fatal("the surface closed before BeforeClose settled")
	}
	if instances := registry.Instances(); len(instances) != 1 || instances[0].Closed() {
		t.Fatalf("instances while preflight is pending = %+v", instances)
	}

	surface.release <- errors.New("save failed")
	waitFor(t, "the refused close to settle", func() bool {
		state.Flush()
		return len(state.closePending) == 0
	})
	if _, ok := state.PageView(instanceID); !ok {
		t.Fatal("a refused close removed the page")
	}
	if surface.isClosed() || len(registry.Instances()) != 1 || registry.Instances()[0].Closed() {
		t.Fatal("a refused close destroyed the View")
	}

	if !state.ClosePage(instanceID) {
		t.Fatal("the retried ClosePage reported false")
	}
	awaitPreflight(t, surface)
	surface.release <- nil
	waitFor(t, "the accepted close", func() bool {
		state.Flush()
		_, ok := state.PageView(instanceID)
		return !ok
	})
	if !surface.isClosed() {
		t.Fatal("the accepted close did not close the surface")
	}
	if instances := registry.Instances(); len(instances) != 0 {
		t.Fatalf("instances after close = %+v", instances)
	}
}

func TestCloseAsideAndCloseViewWaitForPreflight(t *testing.T) {
	t.Run("aside", func(t *testing.T) {
		surface := newClosePreflightSurface()
		state, registry := newClosePreflightFixture(t, surface, domainplugin.PlacementAside)
		if _, err := state.OpenView(appview.OpenRequest{
			ViewID: counterViewID, Placement: domainplugin.PlacementAside,
		}); err != nil {
			t.Fatalf("OpenView: %v", err)
		}
		asides := state.AsideViews()
		if len(asides) != 1 {
			t.Fatalf("asides = %+v, want one", asides)
		}
		instanceID := asides[0].InstanceID

		if !state.CloseAside(instanceID) {
			t.Fatal("CloseAside reported false")
		}
		awaitPreflight(t, surface)
		if _, ok := state.AsideView(instanceID); !ok || surface.isClosed() {
			t.Fatal("the aside closed before preflight allowed it")
		}
		surface.release <- nil
		waitFor(t, "the aside close", func() bool {
			state.Flush()
			_, ok := state.AsideView(instanceID)
			return !ok
		})
		if !surface.isClosed() || len(registry.Instances()) != 0 {
			t.Fatal("the aside close did not dispose its surface and instance")
		}
	})

	t.Run("view", func(t *testing.T) {
		surface := newClosePreflightSurface()
		state, registry := newClosePreflightFixture(t, surface, domainplugin.PlacementPane)
		if _, err := state.OpenView(appview.OpenRequest{
			ViewID: counterViewID, Placement: domainplugin.PlacementPane,
		}); err != nil {
			t.Fatalf("OpenView: %v", err)
		}
		instances := registry.Instances()
		if len(instances) != 1 {
			t.Fatalf("instances = %+v, want one", instances)
		}
		instanceID := instances[0].ID()

		if err := state.CloseView(instanceID); err != nil {
			t.Fatalf("CloseView: %v", err)
		}
		awaitPreflight(t, surface)
		if state.TabCount() != 1 || surface.isClosed() || instances[0].Closed() {
			t.Fatal("CloseView removed the View before preflight allowed it")
		}
		surface.release <- nil
		waitFor(t, "the View close", func() bool {
			state.Flush()
			return state.TabCount() == 0 && len(registry.Instances()) == 0
		})
		if !surface.isClosed() {
			t.Fatal("CloseView did not close the surface")
		}
	})
}

func TestUnguardedPageClosesImmediately(t *testing.T) {
	fixture := newPlacementFixture(t, domainplugin.InstanceSingleton)
	if _, err := fixture.state.OpenView(appview.OpenRequest{
		ViewID: counterViewID, Placement: domainplugin.PlacementPage,
	}); err != nil {
		t.Fatalf("OpenView: %v", err)
	}
	pages := fixture.state.PageViews()
	if len(pages) != 1 {
		t.Fatalf("pages = %+v, want one", pages)
	}
	if !fixture.state.ClosePage(pages[0].InstanceID) {
		t.Fatal("ClosePage reported false")
	}
	if _, ok := fixture.state.PageView(pages[0].InstanceID); ok {
		t.Fatal("an unguarded page close was deferred")
	}
	if !fixture.surfaces[0].closed {
		t.Fatal("an unguarded page close did not close its surface")
	}
	if len(fixture.registry.Instances()) != 0 || len(fixture.state.closePending) != 0 {
		t.Fatal("an unguarded page close left state pending")
	}
}
