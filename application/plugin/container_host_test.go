package plugin_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	"github.com/mslxl/natcatty/application/plugin/fake"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// hostRegistrar is a registrar that also serves Host Actions and Host Items.
type hostRegistrar struct {
	*registrar
	mu       sync.Mutex
	actions  []domainplugin.HostAction
	items    []domainplugin.HostItem
	refs     []appplugin.PluginRef
	disposed int
}

func (r *hostRegistrar) RegisterHostAction(ref appplugin.PluginRef,
	action domainplugin.HostAction) (appplugin.Disposer, error) {
	r.mu.Lock()
	r.actions = append(r.actions, action)
	r.refs = append(r.refs, ref)
	r.mu.Unlock()
	return r.disposer(false, action.ID), nil
}

func (r *hostRegistrar) RegisterHostItem(ref appplugin.PluginRef,
	item domainplugin.HostItem) (appplugin.Disposer, error) {
	r.mu.Lock()
	r.items = append(r.items, item)
	r.refs = append(r.refs, ref)
	r.mu.Unlock()
	return r.disposer(true, item.ID), nil
}

func (r *hostRegistrar) disposer(item bool, id string) appplugin.Disposer {
	var once sync.Once
	return func(context.Context) error {
		once.Do(func() {
			r.mu.Lock()
			if item {
				for i := range r.items {
					if r.items[i].ID == id {
						r.items = append(r.items[:i], r.items[i+1:]...)
						break
					}
				}
			} else {
				for i := range r.actions {
					if r.actions[i].ID == id {
						r.actions = append(r.actions[:i], r.actions[i+1:]...)
						break
					}
				}
			}
			r.disposed++
			r.mu.Unlock()
		})
		return nil
	}
}

func hostContributionManifest(id string) domainplugin.Manifest {
	manifest := validManifest(id)
	manifest.Contributions.HostActions = []domainplugin.HostAction{{
		ID: "open", Label: "Open", Command: "greet",
	}}
	manifest.Contributions.HostItems = []domainplugin.HostItem{{
		ID: "summary", Label: "Summary", Command: "greet",
	}}
	return manifest
}

func TestHostContributionsRegisterAndDisposeOnUnload(t *testing.T) {
	manifest := hostContributionManifest("acme.host")
	dir := pluginDir(t, "host", manifest)
	registrar := &hostRegistrar{registrar: &registrar{}}
	container := newTestContainer(t, manifest, dir, registrar)
	t.Cleanup(func() { _ = container.Close(context.Background()) })

	fiber, err := container.LoadDevelopment(context.Background(), dir)
	if err != nil {
		t.Fatalf("LoadDevelopment: %v", err)
	}
	if len(registrar.actions) != 1 || registrar.actions[0].ID != "open" ||
		registrar.actions[0].Command != "greet" {
		t.Fatalf("registered actions = %+v", registrar.actions)
	}
	if len(registrar.items) != 1 || registrar.items[0].ID != "summary" {
		t.Fatalf("registered items = %+v", registrar.items)
	}
	if len(registrar.refs) != 2 || registrar.refs[0].ID != "acme.host" {
		t.Fatalf("owner refs = %+v", registrar.refs)
	}

	if err := container.Unload(context.Background(), fiber.ID()); err != nil {
		t.Fatalf("Unload: %v", err)
	}
	registrar.mu.Lock()
	disposed := registrar.disposed
	actions, items := len(registrar.actions), len(registrar.items)
	registrar.mu.Unlock()
	if disposed != 2 || actions != 0 || items != 0 {
		t.Fatalf("after unload disposed=%d actions=%d items=%d", disposed, actions, items)
	}
}

// TestDispatchPayloadRecyclesATrappedHostAction proves a Host action dispatch
// goes through the same recycle path as a command: the trap fails the fiber,
// disposes its Host contributions, and does not leave a wedged instance that
// the next click would call.
func TestDispatchPayloadRecyclesATrappedHostAction(t *testing.T) {
	manifest := hostContributionManifest("acme.trap")
	dir := pluginDir(t, "trap-host", manifest)
	registrar := &hostRegistrar{registrar: &registrar{}}
	container := appplugin.NewContainer(
		&fixtureMapRuntime{fixtures: map[string]string{"acme.trap": fake.Trap}},
		manifestSource{manifests: map[string]domainplugin.Manifest{
			filepath.Base(dir): manifest,
		}},
		registrar)
	t.Cleanup(func() { _ = container.Close(context.Background()) })

	fiber, err := container.LoadDevelopment(context.Background(), dir)
	if err != nil {
		t.Fatalf("LoadDevelopment: %v", err)
	}
	if len(registrar.refs) == 0 {
		t.Fatal("the loaded fiber registered no Host contributions")
	}
	ref := registrar.refs[0]
	var trapped *appplugin.TrapError
	if err := container.DispatchPayload(context.Background(), ref,
		"hostaction:payload"); !errors.As(err, &trapped) {
		t.Fatalf("DispatchPayload = %v, want TrapError", err)
	}
	if fiber.State() != domainplugin.StateFailed {
		t.Fatalf("state = %s, want FAILED", fiber.State())
	}
	registrar.mu.Lock()
	actions := len(registrar.actions)
	registrar.mu.Unlock()
	if actions != 0 {
		t.Fatalf("the trapped fiber kept %d Host actions", actions)
	}
	if err := container.DispatchPayload(context.Background(), ref,
		"hostaction:payload"); !errors.Is(err, appplugin.ErrNotActive) {
		t.Fatalf("dispatch after recycle = %v, want ErrNotActive", err)
	}
}

func TestHostContributionsAreSkippedWithoutAHostSurface(t *testing.T) {
	manifest := hostContributionManifest("acme.headless")
	dir := pluginDir(t, "headless-host", manifest)
	registrar := &registrar{}
	container := newTestContainer(t, manifest, dir, registrar)
	t.Cleanup(func() { _ = container.Close(context.Background()) })

	if _, err := container.LoadDevelopment(context.Background(), dir); err != nil {
		t.Fatalf("LoadDevelopment without a Host surface: %v", err)
	}
	if registrar.count() != 3 {
		t.Fatalf("registrations = %d, want the three non-host contributions", registrar.count())
	}
}
