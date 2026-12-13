package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	adapterplugininstall "github.com/mslxl/natcatty/adapters/plugininstall"
	"github.com/mslxl/natcatty/adapters/store"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// TestHostLifecycleEventsReachOnlyAuthorizedSubscribers drives the real Vault
// service and store, the same publishHostChange hook app.go installs, and a
// real Manager event bus. An exactly granted session observes the rename and
// delete events with the stable Host id; a session granted only the legacy
// event type cannot subscribe to the new one.
func TestHostLifecycleEventsReachOnlyAuthorizedSubscribers(t *testing.T) {
	ctx := context.Background()
	vaultService, database := openRoundTripVault(t, t.TempDir())
	manager := appplugin.NewManager(nil, nil, nil, nil,
		adapterplugininstall.Open(t.TempDir()))
	t.Cleanup(func() { _ = manager.Close(ctx) })
	database.SetHostChangeHook(func(change store.HostChange) {
		publishHostChange(manager, change)
	})

	authorized := appplugin.PluginRef{
		ID: "acme.observer", Name: "Observer", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	authorizedFiber := domainplugin.NewFiberID("installed", authorized.ID, 1)
	grant := func(ref appplugin.PluginRef, event domainplugin.EventType) {
		manager.Authority().Grant(appplugin.SubjectForRef(ref), domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionEventsSubscribe,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeEvents, Event: string(event),
			},
		})
	}
	open := func(ref appplugin.PluginRef, fiber domainplugin.FiberID) *appplugin.ServiceSession {
		session := manager.Services().Open(ref, fiber, nil)
		if session == nil {
			t.Fatal("HostServices.Open returned no session")
		}
		session.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
		return session
	}
	grant(authorized, domainplugin.EventHostsDeleted)
	grant(authorized, domainplugin.EventHostsChanged)
	observer := open(authorized, authorizedFiber)
	subscribe := func(session *appplugin.ServiceSession, event domainplugin.EventType) appplugin.Handle {
		t.Helper()
		handle, err := session.EventsSubscribe(string(event))
		if err != nil {
			t.Fatalf("EventsSubscribe(%s): %v", event, err)
		}
		return handle
	}
	deletedHandle := subscribe(observer, domainplugin.EventHostsDeleted)

	host, err := vaultService.Create(ctx, domainvault.Draft{
		Label: "Prod", Hostname: "prod.example.test", Port: 22,
		Username: "deploy", Protocol: domainvault.ProtocolSSH,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	changedHandle := subscribe(observer, domainplugin.EventHostsChanged)
	if _, err := vaultService.Update(ctx, host.ID, domainvault.Draft{
		Label: "Prod Renamed", Hostname: "prod.example.test", Port: 22,
		Username: "deploy", Protocol: domainvault.ProtocolSSH,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	changedEvents, err := observer.EventsPoll(changedHandle, 16)
	if err != nil {
		t.Fatalf("EventsPoll changed: %v", err)
	}
	if len(changedEvents) != 1 {
		t.Fatalf("hosts.changed events = %d, want 1", len(changedEvents))
	}
	var changed domainplugin.HostChangedEvent
	if err := json.Unmarshal(changedEvents[0].Data, &changed); err != nil {
		t.Fatalf("decode hosts.changed: %v", err)
	}
	if changed.ID != string(host.ID) || changed.Created {
		t.Fatalf("hosts.changed payload = %+v, want update of %q", changed, host.ID)
	}
	if !slices.Contains(changed.Changed, "label") {
		t.Fatalf("hosts.changed changed fields = %v, want label", changed.Changed)
	}

	if err := vaultService.Delete(ctx, host.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	deletedEvents, err := observer.EventsPoll(deletedHandle, 16)
	if err != nil {
		t.Fatalf("EventsPoll deleted: %v", err)
	}
	if len(deletedEvents) != 1 {
		t.Fatalf("hosts.deleted events = %d, want 1", len(deletedEvents))
	}
	var deleted domainplugin.HostDeletedEvent
	if err := json.Unmarshal(deletedEvents[0].Data, &deleted); err != nil {
		t.Fatalf("decode hosts.deleted: %v", err)
	}
	if deleted.ID != string(host.ID) || deleted.Label != "Prod Renamed" {
		t.Fatalf("hosts.deleted payload = %+v, want stable id %q", deleted, host.ID)
	}

	// A different plugin with only the legacy event grant is not authorized
	// for hosts.deleted: the event bus scopes the grant to the exact type.
	legacy := appplugin.PluginRef{
		ID: "acme.legacy", Name: "Legacy", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	grant(legacy, domainplugin.EventHostChanged)
	denied := open(legacy, domainplugin.NewFiberID("installed", legacy.ID, 1))
	if _, err := denied.EventsSubscribe(string(domainplugin.EventHostsDeleted)); err == nil {
		t.Fatal("a legacy event grant authorized hosts.deleted")
	} else {
		var service *appplugin.ServiceError
		if !errors.As(err, &service) || service.Code != appplugin.ServiceCodeDenied {
			t.Fatalf("unauthorized subscribe error = %v, want denied", err)
		}
	}
}
