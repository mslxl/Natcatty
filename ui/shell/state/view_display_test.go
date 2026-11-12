package state

import (
	"testing"

	appview "github.com/mslxl/natcatty/application/view"
	"github.com/mslxl/natcatty/domain/model"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// TestHostDisplayFollowsARenameKeepsTheContextAndUsesTheLiveAside proves the
// stable Host id is the View context while the display label is read at call
// time: a rename reaches an open aside and the guest display, but never
// re-keys the instance.
func TestHostDisplayFollowsARenameKeepsTheContextAndUsesTheLiveAside(t *testing.T) {
	registry := appview.NewRegistry()
	t.Cleanup(registry.Close)
	register := func(pluginID, localID string, context domainplugin.ViewContextKind,
		placements ...domainplugin.Placement) string {
		t.Helper()
		if _, err := registry.Register(appview.Owner{PluginID: pluginID},
			domainplugin.ViewContribution{
				ID:         localID,
				Title:      localID,
				Placements: placements,
				Instances:  domainplugin.InstanceSingleton,
				Context:    context,
			}); err != nil {
			t.Fatalf("Register %s: %v", localID, err)
		}
		return domainplugin.QualifiedViewID(pluginID, localID)
	}
	hostView := register("acme.host", "detail", domainplugin.ViewContextHost,
		domainplugin.PlacementAside, domainplugin.PlacementPane)
	globalView := register("acme.global", "notes", domainplugin.ViewContextGlobal,
		domainplugin.PlacementPane)

	labels := map[model.HostID]string{"host-1": "Old name"}
	s := NewState(
		WithHostLabel(func(id model.HostID) (string, bool) {
			label, ok := labels[id]
			return label, ok
		}),
		WithViews(registry, func(*appview.Instance) (Surface, error) {
			return &fakeViewSurface{}, nil
		}),
	)
	handle, err := s.OpenViewHandle(appview.OpenRequest{
		ViewID: hostView, ContextKey: "host-1", Placement: domainplugin.PlacementAside,
	})
	if err != nil {
		t.Fatalf("OpenViewHandle: %v", err)
	}
	contextKey, label, ok := s.ViewDisplay(handle)
	if !ok || contextKey != "host-1" || label != "Old name" {
		t.Fatalf("display = %q, %q ok=%v", contextKey, label, ok)
	}
	asides := s.AsideViews()
	if len(asides) != 1 || asides[0].ContextKey != "host-1" ||
		asides[0].Title != "detail" {
		t.Fatalf("asides = %+v", asides)
	}

	labels["host-1"] = "New name"
	contextKey, label, ok = s.ViewDisplay(handle)
	if !ok || contextKey != "host-1" || label != "New name" {
		t.Fatalf("display after rename = %q, %q ok=%v", contextKey, label, ok)
	}
	if got := s.ViewHostLabel(hostView, "host-1"); got != "New name" {
		t.Fatalf("open context label = %q", got)
	}
	asides = s.AsideViews()
	if len(asides) != 1 || asides[0].ContextKey != "host-1" {
		t.Fatalf("asides after rename = %+v", asides)
	}

	// A global View has a global context and therefore no Host display data.
	globalHandle, err := s.OpenViewHandle(appview.OpenRequest{
		ViewID: globalView, Placement: domainplugin.PlacementPane,
	})
	if err != nil {
		t.Fatalf("global OpenViewHandle: %v", err)
	}
	contextKey, label, ok = s.ViewDisplay(globalHandle)
	if !ok || contextKey != "global" || label != "" {
		t.Fatalf("global display = %q, %q ok=%v", contextKey, label, ok)
	}
	if got := s.ViewHostLabel(globalView, "global"); got != "" {
		t.Fatalf("global open context label = %q", got)
	}
}
