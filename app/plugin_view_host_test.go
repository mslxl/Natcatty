package app

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// viewHostTestSurface is the shell's placeholder renderer for a View.
type viewHostTestSurface struct{}

func (viewHostTestSurface) View(c *ui.Context) ui.Element { return ui.Text(c, "view") }
func (viewHostTestSurface) Close()                        {}

// newViewHostPortFixture wires the real shell state and View registry behind
// the guest View port without a running app loop.
func newViewHostPortFixture(t *testing.T) (*state.State, *appview.Registry,
	appplugin.PluginRef, appplugin.PluginRef, string, string) {
	t.Helper()
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	alpha := appplugin.PluginRef{ID: "acme.alpha", Name: "Alpha", Source: domainplugin.SourceLocalFile}
	beta := appplugin.PluginRef{ID: "acme.beta", Name: "Beta", Source: domainplugin.SourceLocalFile}
	register := func(ref appplugin.PluginRef, localID string) string {
		_, err := registry.Register(appview.Owner{
			PluginID: ref.ID, PluginName: ref.Name,
			Source: ref.Source, Development: ref.Development,
		}, domainplugin.ViewContribution{
			ID:         localID,
			Title:      localID,
			Placements: []domainplugin.Placement{domainplugin.PlacementPage},
			Instances:  domainplugin.InstanceMulti,
			Context:    domainplugin.ViewContextGlobal,
		})
		if err != nil {
			t.Fatalf("Register %s: %v", localID, err)
		}
		return domainplugin.QualifiedViewID(ref.ID, localID)
	}
	alphaView := register(alpha, "notes")
	betaView := register(beta, "logs")
	shell := state.NewState(state.WithViews(registry, func(*appview.Instance) (state.Surface, error) {
		return viewHostTestSurface{}, nil
	}))
	return shell, registry, alpha, beta, alphaView, betaView
}

// TestGuestViewPortRefusesAnotherPluginsView proves a guest can only open its
// own contributions. A foreign View and an unknown View look the same, so the
// guest cannot probe which Views are registered.
func TestGuestViewPortRefusesAnotherPluginsView(t *testing.T) {
	shell, _, alpha, beta, alphaView, betaView := newViewHostPortFixture(t)
	port := pluginViewHostPort{shell: func() *state.State { return shell },
		runOnMain: func(fn func()) { fn() }}

	if _, err := port.OpenView(beta, appplugin.ViewOpenRequest{
		ViewID: alphaView, Placement: "page",
	}); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign open error = %v", err)
	}
	if _, err := port.OpenView(beta, appplugin.ViewOpenRequest{
		ViewID: "plugin.acme.gamma.missing", Placement: "page",
	}); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("unknown open error = %v", err)
	}
	// The owner opens its own View normally.
	view, err := port.OpenView(alpha, appplugin.ViewOpenRequest{
		ViewID: alphaView, Placement: "page", State: []byte("alpha state"),
	})
	if err != nil || view.Handle == "" {
		t.Fatalf("owner open = %+v, %v", view, err)
	}
	if view.ContextKey != "global" || view.HostLabel != "" {
		t.Fatalf("global view display = %+v", view)
	}
	// A foreign explicit instance id is refused without revealing a collision.
	if _, err := port.OpenView(beta, appplugin.ViewOpenRequest{
		ViewID: betaView, Placement: "page", InstanceID: view.Handle,
	}); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign instance id error = %v", err)
	}
	// The victim instance is untouched, and the host UI may still focus it.
	owner, ok := shell.ViewInstanceOwner(view.Handle)
	if !ok || owner.PluginID != alpha.ID {
		t.Fatalf("victim owner = %+v ok=%v", owner, ok)
	}
	if err := shell.FocusView(view.Handle); err != nil {
		t.Fatalf("host-side focus of the victim: %v", err)
	}
}

// TestGuestViewPortRefusesAnotherPluginsHandle proves close and focus only
// address the caller's own instances, with a stale-looking refusal that leaves
// the victim alive. Host-side UI operations remain unrestricted.
func TestGuestViewPortRefusesAnotherPluginsHandle(t *testing.T) {
	shell, registry, alpha, beta, alphaView, _ := newViewHostPortFixture(t)
	port := pluginViewHostPort{shell: func() *state.State { return shell },
		runOnMain: func(fn func()) { fn() }}

	view, err := port.OpenView(alpha, appplugin.ViewOpenRequest{
		ViewID: alphaView, Placement: "page", State: []byte("kept"),
	})
	if err != nil {
		t.Fatalf("owner open: %v", err)
	}
	handle := view.Handle
	if err := port.CloseView(beta, handle); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign close error = %v", err)
	}
	if err := port.FocusView(beta, handle); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign focus error = %v", err)
	}
	// The victim survives every foreign attempt with its state intact.
	victim, ok := registry.Instance(handle)
	if !ok || victim.Closed() || string(victim.State()) != "kept" {
		t.Fatalf("victim after foreign control = %+v ok=%v", victim, ok)
	}
	// The host UI may still address any instance.
	if err := shell.FocusView(handle); err != nil {
		t.Fatalf("host focus: %v", err)
	}
	// Unknown handles are the same typed refusal, and the owner still closes.
	if err := port.CloseView(alpha, "vi-missing"); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("unknown close error = %v", err)
	}
	if err := port.FocusView(alpha, "vi-missing"); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("unknown focus error = %v", err)
	}
	if err := port.CloseView(alpha, handle); err != nil {
		t.Fatalf("owner close: %v", err)
	}
	if _, ok := registry.Instance(handle); ok {
		t.Fatal("the owner close did not dispose the instance")
	}
}

// TestGuestViewPortOwnsStateAndEnforcesTheCap proves ViewState and
// SetViewState are owner-gated like every other View handle operation and map
// the shell's size failure onto the typed guest limit.
func TestGuestViewPortOwnsStateAndEnforcesTheCap(t *testing.T) {
	shell, _, alpha, beta, alphaView, _ := newViewHostPortFixture(t)
	port := pluginViewHostPort{shell: func() *state.State { return shell },
		runOnMain: func(fn func()) { fn() }}

	view, err := port.OpenView(alpha, appplugin.ViewOpenRequest{
		ViewID: alphaView, Placement: "page", State: []byte("initial"),
	})
	if err != nil {
		t.Fatalf("owner open: %v", err)
	}
	handle := view.Handle
	state, err := port.ViewState(alpha, handle)
	if err != nil || string(state) != "initial" {
		t.Fatalf("owner ViewState = %q, %v", state, err)
	}
	if err := port.SetViewState(alpha, handle, []byte("next")); err != nil {
		t.Fatalf("owner SetViewState: %v", err)
	}
	state, err = port.ViewState(alpha, handle)
	if err != nil || string(state) != "next" {
		t.Fatalf("updated ViewState = %q, %v", state, err)
	}
	if _, err := port.ViewState(beta, handle); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign ViewState error = %v", err)
	}
	if err := port.SetViewState(beta, handle, []byte("steal")); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("foreign SetViewState error = %v", err)
	}
	tooLarge := make([]byte, domainworkspace.MaxViewStateBytes+1)
	if err := port.SetViewState(alpha, handle, tooLarge); !errors.Is(err, appplugin.ErrViewStateLimit) {
		t.Fatalf("oversized SetViewState error = %v", err)
	}
	if _, err := port.ViewState(alpha, "vi-missing"); !errors.Is(err, appplugin.ErrViewTargetUnknown) {
		t.Fatalf("unknown ViewState error = %v", err)
	}
}

// TestClosingAViewSurfaceForgetsItsPluginUISession proves the shell-side close
// runs the service close path, so ui.attach goes stale after the user closes
// the View instead of keeping a dead tree attached.
func TestClosingAViewSurfaceForgetsItsPluginUISession(t *testing.T) {
	run := startCounterSample(t, true)
	shell := openCounterShell(t, run)
	if _, err := shell.OpenView(appview.OpenRequest{
		ViewID: counterSampleViewID, Placement: domainplugin.PlacementPane,
	}); err != nil {
		t.Fatalf("OpenView: %v", err)
	}
	instances := run.views.Instances()
	if len(instances) != 1 {
		t.Fatalf("instances = %d", len(instances))
	}
	ref := pluginRefForInstance(instances[0])
	container := run.manager.Container()
	if _, ok := container.NativeUIFor(ref, instances[0].ID()); !ok {
		t.Fatal("the View has no native UI session")
	}
	if !container.AttachUI(ref, instances[0].ID()) {
		t.Fatal("the View session cannot be attached")
	}

	if !shell.CloseTab(0) {
		t.Fatal("CloseTab reported false")
	}
	if container.AttachUI(ref, instances[0].ID()) {
		t.Fatal("attach succeeded after the shell closed the View")
	}
	if !container.UIViewClosed(ref, instances[0].ID()) {
		t.Fatal("the shell close did not run the service close path")
	}
}
