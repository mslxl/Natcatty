package app

import (
	"context"
	"testing"

	"github.com/mslxl/natcatty/application/command"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

type openedHostView struct {
	viewID     string
	contextKey string
	placement  domainplugin.Placement
}

// TestPluginSurfaceRoutesHostContributionsPerHost proves the View target of a
// Host action opens with the Host the action ran for, a command target carries
// that Host in its reserved payload, and disabling or unloading removes the
// contribution.
func TestPluginSurfaceRoutesHostContributions(t *testing.T) {
	registry := command.NewRegistry()
	surface := newPluginSurface(registry)
	views := appview.NewRegistry()
	t.Cleanup(views.Close)
	ref := appplugin.PluginRef{ID: "acme.hosts", Name: "Hosts", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile}
	owner := appview.Owner{PluginID: ref.ID, PluginName: ref.Name,
		Source: ref.Source, Development: ref.Development}
	dispView, err := views.Register(owner, domainplugin.ViewContribution{
		ID: "details", Title: "Details",
		Placements: []domainplugin.Placement{domainplugin.PlacementPane,
			domainplugin.PlacementAside},
		Context: domainplugin.ViewContextHost,
	})
	if err != nil {
		t.Fatalf("Register view: %v", err)
	}
	surface.SetViewRegistry(views)
	var opened []openedHostView
	surface.SetHostViewOpener(func(viewID, contextKey string,
		placement domainplugin.Placement) error {
		opened = append(opened, openedHostView{viewID, contextKey, placement})
		return nil
	})
	var dispatched []struct {
		ref     appplugin.PluginRef
		payload string
	}
	surface.SetHostActionDispatcher(func(ref appplugin.PluginRef, payload string) error {
		dispatched = append(dispatched, struct {
			ref     appplugin.PluginRef
			payload string
		}{ref, payload})
		return nil
	})
	surface.SetLocalizer(func(_ appplugin.PluginRef, key, literal string) string {
		if key == "details_label" {
			return "Open details"
		}
		return literal
	})
	if _, err := surface.RegisterCommand(ref, domainplugin.Command{
		ID: "greet", Title: "Greet",
	}, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("RegisterCommand: %v", err)
	}

	disposeAction, err := surface.RegisterHostAction(ref, domainplugin.HostAction{
		ID: "details", Label: "Details", LabelKey: "details_label", Icon: "info",
		View: "details", Placement: domainplugin.PlacementAside,
	})
	if err != nil {
		t.Fatalf("RegisterHostAction: %v", err)
	}
	disposeItem, err := surface.RegisterHostItem(ref, domainplugin.HostItem{
		ID: "greet", Label: "Greet", Command: "greet",
	})
	if err != nil {
		t.Fatalf("RegisterHostItem: %v", err)
	}

	web := domainvault.Host{ID: "host-web", Label: "Web"}
	db := domainvault.Host{ID: "host-db", Label: "DB"}
	actions := surface.HostActions(web)
	wantActionID := domainplugin.QualifiedHostContributionID(ref.ID, "details")
	if len(actions) != 1 || actions[0].ID != wantActionID ||
		actions[0].Label != "Open details" ||
		actions[0].Icon != "info" || !actions[0].Enabled {
		t.Fatalf("web actions = %+v", actions)
	}
	actions[0].Run()
	if len(opened) != 1 {
		t.Fatalf("opened = %+v", opened)
	}
	wantView := domainplugin.QualifiedViewID(ref.ID, "details")
	if opened[0].viewID != wantView || opened[0].contextKey != "host-web" ||
		opened[0].placement != domainplugin.PlacementAside {
		t.Fatalf("opened = %+v, want %s on host-web aside", opened[0], wantView)
	}
	// A second Host routes independently.
	surface.HostActions(db)[0].Run()
	if len(opened) != 2 || opened[1].contextKey != "host-db" {
		t.Fatalf("second open = %+v", opened)
	}

	items := surface.HostItems(db)
	if len(items) != 1 || items[0].Label != "Greet" || !items[0].Enabled {
		t.Fatalf("items = %+v", items)
	}
	items[0].Run()
	if len(dispatched) != 1 || dispatched[0].ref.ID != ref.ID {
		t.Fatalf("dispatched = %+v", dispatched)
	}
	payload, ok := domainplugin.ParseHostActionCommand(dispatched[0].payload)
	if !ok {
		t.Fatalf("payload = %q", dispatched[0].payload)
	}
	if payload.Command != domainplugin.QualifiedCommandID(ref.ID, "greet") ||
		payload.HostID != "host-db" || payload.HostLabel != "DB" ||
		payload.ActionID != "greet" || !payload.Item {
		t.Fatalf("payload = %+v", payload)
	}

	// Explicitly disabling filters to a disabled record, not a hidden one.
	disabled := false
	if _, err := surface.RegisterHostAction(ref, domainplugin.HostAction{
		ID: "disabled", Label: "Disabled", Command: "greet", Enabled: &disabled,
	}); err != nil {
		t.Fatalf("RegisterHostAction disabled: %v", err)
	}
	if got := surface.HostActions(web); len(got) != 2 || got[1].Enabled {
		t.Fatalf("disabled action = %+v", got)
	}

	// A View target whose declaration vanished is skipped instead of drawn as
	// a dead action.
	dispView()
	if got := surface.HostActions(web); len(got) != 1 || got[0].ID == wantActionID {
		t.Fatalf("actions after view disposal = %+v", got)
	}

	if err := disposeAction(context.Background()); err != nil {
		t.Fatalf("dispose action: %v", err)
	}
	if err := disposeItem(context.Background()); err != nil {
		t.Fatalf("dispose item: %v", err)
	}
	if got := surface.HostActions(web); len(got) != 1 ||
		got[0].ID != domainplugin.QualifiedHostContributionID(ref.ID, "disabled") {
		t.Fatalf("actions after disposal = %+v", got)
	}
	if got := surface.HostItems(web); len(got) != 0 {
		t.Fatalf("items after disposal = %+v", got)
	}
}

// TestHostChildrenFromTwoPluginsKeepDistinctKeys proves a manifest-local id is
// qualified by its plugin, so two plugins may both declare a child named
// "summary" under one Host without sharing a rendered control key.
func TestHostChildrenFromTwoPluginsKeepDistinctKeys(t *testing.T) {
	surface := newPluginSurface(command.NewRegistry())
	for _, id := range []string{"acme.one", "acme.two"} {
		if _, err := surface.RegisterHostItem(appplugin.PluginRef{ID: id},
			domainplugin.HostItem{ID: "summary", Label: "Summary", Command: "greet"}); err != nil {
			t.Fatalf("RegisterHostItem(%s): %v", id, err)
		}
	}
	items := surface.HostItems(domainvault.Host{ID: "host", Label: "Host"})
	if len(items) != 2 || items[0].ID == items[1].ID {
		t.Fatalf("items = %+v", items)
	}
}
